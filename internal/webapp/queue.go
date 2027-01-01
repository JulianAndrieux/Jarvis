// File des traitements complets (conversion, pipeline, fin du job),
// extraite de jobs.go (audit QUA-02).

package webapp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/logging"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Submit enregistre un nouveau job pour content et lance son traitement en
// arrière-plan. Le type de document n'est pas demandé : il est déterminé
// automatiquement pendant le traitement (classification). Retourne
// immédiatement avec le job à l'état StatusPending.
func (m *JobManager) Submit(ctx context.Context, filename string, content []byte) (Job, error) {
	return m.SubmitWithTags(ctx, filename, content, nil)
}

// SubmitWithTags : Submit, avec des tags posés dès la création du job —
// jamais juste après (le traitement, déjà lancé, pourrait réécrire le job
// entre-temps ; vu en réel au jalon 39).
func (m *JobManager) SubmitWithTags(ctx context.Context, filename string, content []byte, tags []string) (Job, error) {
	job, err := m.newJob(filename, content, tags)
	if err != nil {
		return Job{}, err
	}
	return m.createAndProcess(ctx, job)
}

// newJob : le job d'un fichier déposé, format et hash détectés.
func (m *JobManager) newJob(filename string, content []byte, tags []string) (Job, error) {
	id, err := m.newID()
	if err != nil {
		return Job{}, fmt.Errorf("webapp: generate job id: %w", err)
	}
	head := content
	if len(head) > 512 {
		head = head[:512]
	}
	f := formats.Detect(filename, head)
	return Job{
		ID: id, Filename: filename, Content: content, Tags: tags,
		Status: StatusPending, CreatedAt: time.Now(),
		Format: string(f.Family), MIME: f.MIME, Size: int64(len(content)),
		SourceHash: sourceHash(content),
	}, nil
}

func sourceHash(content []byte) string { return fmt.Sprintf("%x", sha256.Sum256(content)) }

// rememberRequester retient qui a demandé le traitement du job id, si la
// demande vient d'un humain (portée avec session et user).
func (m *JobManager) rememberRequester(ctx context.Context, id string) {
	sc := m.scopeOf(ctx)
	if sc.Background() || sc.User == "" {
		return
	}
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	if m.requesters == nil {
		m.requesters = map[string]tenancy.Scope{}
	}
	m.requesters[id] = sc
}

// forgetRequester oublie le demandeur du job id (traitement de fond qui
// reprend un job demandé par un humain).
func (m *JobManager) forgetRequester(id string) { m.takeRequester(id) }

// takeRequester rend et oublie la portée du demandeur du job id.
func (m *JobManager) takeRequester(id string) (tenancy.Scope, bool) {
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	u, ok := m.requesters[id]
	delete(m.requesters, id)
	return u, ok
}

func (m *JobManager) pendingRequesters() int {
	m.reqMu.Lock()
	defer m.reqMu.Unlock()
	return len(m.requesters)
}

// createAndProcess enregistre job puis lance son traitement.
func (m *JobManager) createAndProcess(ctx context.Context, job Job) (Job, error) {
	created, err := m.db(ctx).Create(ctx, job)
	if err != nil {
		if errors.Is(err, ErrStorageFull) {
			m.markStorageFull()
		}
		return Job{}, fmt.Errorf("webapp: create job: %w", err)
	}
	// Déposer un document est bien une action d'un humain. Un fichier
	// ingéré par le dossier surveillé, lui, arrive sans session : le
	// Recorder l'ignore de lui-même.
	m.Changes.Record(ctx, jobOp(created, "", changes.Create))

	// Le contenu est déjà dans le store (fichier original) et le traitement
	// le relit à son tour : le garder ici retiendrait en mémoire chaque
	// fichier en file — des milliers lors d'un import en masse.
	created.Content = nil
	if created.IndexOnly {
		// Import en masse « stocker et indexer » : la file d'indexation,
		// jamais celle des modèles.
		if created.Env == "" {
			// Create rend le job tel que donné : l'environnement est celui de
			// la portée de la requête, dont l'indexation de fond a besoin.
			created.Env = m.scopeOf(ctx).Env
		}
		m.queueIndex(created)
		return created, nil
	}
	m.rememberRequester(ctx, created.ID)
	go m.process(created, m.runner.RunAuto, gate.PriorityNormal)

	return created, nil
}

func (m *JobManager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// markStorageFull arme la pause : Atlas est plein, les dépôts en masse
// sont refusés d'emblée pendant StorageFullPause.
func (m *JobManager) markStorageFull() {
	m.storageMu.Lock()
	defer m.storageMu.Unlock()
	m.storageFullUntil = m.clock().Add(StorageFullPause)
}

// storageFull dit si la pause de quota est en cours.
func (m *JobManager) storageFull() bool {
	m.storageMu.Lock()
	defer m.storageMu.Unlock()
	return m.clock().Before(m.storageFullUntil)
}

// waitStorage attend la fin de la pause de quota. Le job attend en
// « pending », sans erreur à son nom, puis reprend de lui-même — sans
// redémarrage. Si Atlas est toujours plein, le premier job qui échoue
// réarme la pause et les suivants attendent à nouveau : une erreur par
// pause, jamais une par fichier.
func (m *JobManager) waitStorage() {
	poll := m.storagePoll
	if poll <= 0 {
		poll = 30 * time.Second
	}
	for m.storageFull() {
		time.Sleep(poll)
	}
}

func (m *JobManager) envOf(job Job) tenancy.EnvID {
	if job.Env != "" {
		return job.Env
	}
	return m.DefaultScope.Env
}

// runFunc est l'appel au pipeline d'un traitement : RunAuto pour un
// dépôt, RunWithType pour une ré-extraction avec un type imposé.
type runFunc func(ctx context.Context, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error)

// process exécute un traitement complet de job, à son tour dans la file
// d'attente : conversion éventuelle en PDF (une seule fois, réutilisée
// ensuite), puis pipeline sur le PDF. Les fichiers seulement stockés
// (zip, dmg...) se terminent sans conversion ni pipeline.
func (m *JobManager) process(job Job, run runFunc, prio gate.Priority) {
	// Le traitement tourne hors de toute requête : il se scope lui-même
	// sur l'environnement du job, sans session — ses écritures sont celles
	// de la machine, elles ne passeront jamais par un changeset.
	ctx := logging.WithJob(tenancy.WithScope(context.Background(), tenancy.System(m.envOf(job))), job.ID)
	release, err := m.acquire(ctx, prio)
	if err != nil {
		// Bascule vers les modèles de documents impossible (jalon 37) :
		// la raison plutôt qu'une connexion refusée plus loin.
		job.StartedAt = time.Now()
		m.finish(ctx, job, pipeline.Result{}, fmt.Errorf("modèles de documents indisponibles : %w", err))
		return
	}
	defer release()

	job.Status = StatusRunning
	job.StartedAt = time.Now()
	if err := m.save(ctx, job); err != nil {
		m.logErr(ctx, job.ID, "webapp: passage du job en cours non enregistré", err)
	}

	fam := familyOf(job)
	if !fam.Pipeline() {
		m.finishStored(ctx, job)
		return
	}

	input, err := m.pipelineInput(ctx, job, fam, m.Converter)
	if err != nil {
		m.finish(ctx, job, pipeline.Result{}, err)
		return
	}
	path, cleanup, err := m.materialize(input, ".pdf")
	if err != nil {
		m.finish(ctx, job, pipeline.Result{}, fmt.Errorf("webapp: write temp file: %w", err))
		return
	}
	result, err := run(ctx, path, m.progressRecorder(ctx, job.ID))
	// Supprimer avant d'enregistrer la fin : qui voit le job terminé ne
	// doit plus trouver son fichier temporaire (trouvé par un test devenu
	// intermittent sous charge, jalon 30).
	cleanup()
	m.finish(ctx, job, result, err)
}

// acquire réserve une place dans la file globale (et y charge les
// modèles de documents, jalon 37) et retourne la fonction qui la libère.
// prio : PriorityLow pour le traitement IA demandé sur des documents
// indexés. Sans Gate (tests), la file propre au JobManager ignore la
// priorité — la production a toujours une Gate.
func (m *JobManager) acquire(ctx context.Context, prio gate.Priority) (func(), error) {
	if m.Gate != nil {
		// Au nom de son environnement : la porte répartit son tour entre
		// environnements plutôt que de servir dix documents du même avant
		// de regarder les autres (jalon 50).
		scope, _ := tenancy.FromContext(ctx)
		return m.Gate.AcquireFairPriority(ctx, gate.Documents, scope.Env, prio)
	}
	m.semOnce.Do(func() {
		n := m.Concurrency
		if n <= 0 {
			n = 1
		}
		m.sem = make(chan struct{}, n)
	})
	m.sem <- struct{}{}
	return func() { <-m.sem }, nil
}

// familyOf retourne la famille du fichier d'un job ; un job antérieur au
// jalon 25 (Format vide) était forcément un PDF.
func familyOf(job Job) formats.Family {
	if job.Format == "" {
		return formats.PDF
	}
	return formats.Family(job.Format)
}

// pipelineInput retourne le PDF à traiter : l'original pour un PDF, sinon
// la version PDF — produite et enregistrée au premier passage (avec
// l'aperçu natif éventuel), réutilisée ensuite (ré-extraction).
func (m *JobManager) pipelineInput(ctx context.Context, job Job, fam formats.Family, conv formats.Converter) ([]byte, error) {
	if !fam.NeedsRendition() {
		return m.readRequired(ctx, job.ID, FileOriginal)
	}
	if pdf, ok, err := m.db(ctx).ReadFile(ctx, job.ID, FileRendition); err == nil && ok {
		return pdf, nil
	}
	if conv == nil {
		return nil, fmt.Errorf("webapp: %s : aucun convertisseur configuré pour les fichiers %s (no converter)", job.Filename, fam)
	}

	original, err := m.readRequired(ctx, job.ID, FileOriginal)
	if err != nil {
		return nil, err
	}
	if err := m.db(ctx).SetProgress(ctx, job.ID, &pipeline.Progress{Stage: pipeline.StageConverting}); err != nil {
		m.logErr(ctx, job.ID, "webapp: avancement non enregistré", err)
	}
	src, cleanup, err := m.materialize(original, sourceExt(job, fam))
	if err != nil {
		return nil, fmt.Errorf("webapp: write temp file: %w", err)
	}
	defer cleanup()

	r, err := conv.Convert(ctx, formats.Format{Family: fam, MIME: job.MIME, Ext: strings.TrimPrefix(sourceExt(job, fam), ".")}, src)
	if err != nil {
		return nil, conversionError(job.Filename, err)
	}
	if err := m.db(ctx).WriteFile(ctx, job.ID, FileRendition, r.PDF); err != nil {
		return nil, fmt.Errorf("webapp: store rendition %s: %w", job.ID, err)
	}
	if r.Preview != nil {
		if err := m.db(ctx).WriteFile(ctx, job.ID, FilePreview, r.Preview); err != nil {
			m.logErr(ctx, job.ID, "webapp: aperçu non enregistré", err)
		}
	}
	return r.PDF, nil
}

// sourceExt est l'extension du fichier temporaire donné au convertisseur
// (LibreOffice choisit son filtre d'après elle) : celle du nom déposé,
// sinon une extension déduite de la famille (fichier sans extension
// reconnu par son contenu).
func sourceExt(job Job, fam formats.Family) string {
	if ext := strings.ToLower(filepath.Ext(job.Filename)); ext != "" {
		return ext
	}
	switch fam {
	case formats.Image:
		switch job.MIME {
		case "image/png":
			return ".png"
		case "image/gif":
			return ".gif"
		case "image/webp":
			return ".webp"
		}
		return ".jpg"
	case formats.Email:
		return ".eml"
	case formats.HTML:
		return ".html"
	case formats.CSV:
		return ".csv"
	}
	return ".txt"
}

func (m *JobManager) readRequired(ctx context.Context, id string, name FileName) ([]byte, error) {
	data, ok, err := m.db(ctx).ReadFile(ctx, id, name)
	if err != nil {
		return nil, fmt.Errorf("webapp: read %s of %s: %w", name, id, err)
	}
	if !ok {
		return nil, fmt.Errorf("webapp: %s of %s not found", name, id)
	}
	return data, nil
}

// ReadFile lit un fichier rattaché au job id (original, version PDF,
// aperçu) — pour les routes de téléchargement et d'aperçu.
func (m *JobManager) ReadFile(ctx context.Context, id string, name FileName) ([]byte, bool, error) {
	return m.db(ctx).ReadFile(ctx, id, name)
}

// finishStored termine un job de fichier seulement stocké : terminé, sans
// résultat ni erreur.
func (m *JobManager) finishStored(ctx context.Context, job Job) {
	job.FinishedAt = time.Now()
	job.Status = StatusDone
	job.Result = nil
	if err := m.save(ctx, job); err != nil {
		m.logErr(ctx, job.ID, "webapp: état du job non enregistré", err)
	}
	// Seulement stocké : rien d'un long travail à annoncer.
	m.forgetRequester(job.ID)
	if m.OnFinish != nil {
		m.OnFinish(job)
	}
}

// save écrit l'état du traitement (statut, dates, résultat, erreur).
// Update ne touche ni aux tags ni au commentaire : ce que l'utilisateur
// modifie pendant le traitement n'est jamais écrasé par la copie prise au
// démarrage — bug réel, trouvé par un test devenu intermittent au jalon 27.
func (m *JobManager) save(ctx context.Context, job Job) error {
	return m.db(ctx).Update(ctx, job)
}

// progressRecorder enregistre chaque étape d'avancement du job id. Un
// échec d'écriture est journalisé sans interrompre le traitement : le
// suivi est un confort, le résultat final reste enregistré par finish.
func (m *JobManager) progressRecorder(ctx context.Context, id string) pipeline.ProgressFunc {
	return func(p pipeline.Progress) {
		if err := m.db(ctx).SetProgress(ctx, id, &p); err != nil {
			m.logErr(ctx, id, "webapp: avancement non enregistré", err)
		}
	}
}

func (m *JobManager) finish(ctx context.Context, job Job, result pipeline.Result, runErr error) {
	job.FinishedAt = time.Now()
	if runErr != nil {
		job.Status = StatusFailed
		job.Err = runErr.Error()
		if errors.Is(runErr, ErrStorageFull) {
			// Atlas plein : un seul message clair, et la pause armée — les
			// jobs suivants de la file restent en attente.
			m.markStorageFull()
			job.Err = StorageFullMessage
		}
	} else {
		job.Status = StatusDone
		job.Result = &result
		job.DocType = result.DocType
		job.SearchText = result.SearchText
		job.OCRPages = 0
	}

	if err := m.save(ctx, job); err != nil {
		m.logErr(ctx, job.ID, "webapp: état du job non enregistré", err)
	}

	if m.OnFinish != nil {
		m.OnFinish(job)
	}
	if sc, ok := m.takeRequester(job.ID); ok && m.OnProcessed != nil {
		// L'environnement du demandeur : celui où le document a été déposé.
		job.Env = sc.Env
		m.OnProcessed(ctx, job, sc.User)
	}
}

// materialize écrit content dans un fichier temporaire sous m.WorkDir et
// retourne son chemin ainsi qu'une fonction pour le supprimer.
func (m *JobManager) materialize(content []byte, ext string) (path string, cleanup func(), err error) {
	f, err := os.CreateTemp(m.WorkDir, "jarvis-job-*"+ext)
	if err != nil {
		return "", func() {}, err
	}
	if _, err := f.Write(content); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", func() {}, err
	}
	path = f.Name()
	return path, func() { os.Remove(path) }, nil
}

// Reprocess relance le traitement du job id avec un type de document
// choisi explicitement (docType), sans repasser par la classification —
// répond à "changer le type sur la base des types existants". Le PDF
// source (déjà en base, dans job.Content) est rematérialisé ; jamais
// redemandé à l'utilisateur. Asynchrone, comme Submit : retourne dès que
// le job passe à StatusRunning, le résultat s'obtient via Get comme pour
// un job normal.
func (m *JobManager) Reprocess(ctx context.Context, id, docType string) error {
	job, ok, err := m.db(ctx).Get(ctx, id)
	if err != nil {
		return fmt.Errorf("webapp: reprocess %s: get: %w", id, err)
	}
	if !ok {
		return fmt.Errorf("webapp: reprocess %s: not found", id)
	}

	// En attente de son tour dans la file (jalon 25) ; StartedAt est
	// renseigné quand le traitement démarre réellement.
	job.Status = StatusPending
	job.StartedAt = time.Time{}
	job.Err = ""
	if err := m.db(ctx).Update(ctx, job); err != nil {
		m.logErr(ctx, job.ID, "webapp: remise en attente du job non enregistrée", err)
	}
	if err := m.db(ctx).SetProgress(ctx, job.ID, nil); err != nil {
		m.logErr(ctx, job.ID, "webapp: avancement non effacé", err)
	}

	// Réattribuer le type est une décision de l'humain, pas une
	// classification de la machine : elle mérite une trace.
	m.recordSet(ctx, job, "doc_type", job.DocType, docType)

	m.rememberRequester(ctx, job.ID)
	go m.process(job, func(ctx context.Context, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
		return m.runner.RunWithType(ctx, docType, path, onProgress)
	}, gate.PriorityNormal)

	return nil
}
