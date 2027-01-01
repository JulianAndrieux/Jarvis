// Import « stocker et indexer » : file séparée, sans modèle, extraite
// de jobs.go (audit QUA-02).

package webapp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/logging"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// markQueued note qu'un job d'indexation est en file dans ce processus ;
// false s'il l'était déjà.
func (m *JobManager) markQueued(id string) bool {
	m.queuedMu.Lock()
	defer m.queuedMu.Unlock()
	if m.queued == nil {
		m.queued = map[string]bool{}
	}
	if m.queued[id] {
		return false
	}
	m.queued[id] = true
	return true
}

func (m *JobManager) unmarkQueued(id string) {
	m.queuedMu.Lock()
	delete(m.queued, id)
	m.queuedMu.Unlock()
}

// queueIndex met un job d'indexation en file (une goroutine qui attend sa
// place) ; rien si ce processus l'y a déjà mis.
func (m *JobManager) queueIndex(job Job) bool {
	if !m.markQueued(job.ID) {
		return false
	}
	m.launchIndex(job)
	return true
}

// launchIndex lance la goroutine d'un job déjà marqué en file. Des milliers
// de jobs peuvent attendre leur tour : aucun ne garde ses octets en mémoire
// (relus depuis le store le moment venu).
func (m *JobManager) launchIndex(job Job) {
	job.Content = nil
	if m.onIndexQueued != nil {
		m.onIndexQueued(job)
	}
	go m.index(job)
}

// requeueIndex reprend un job existant de même contenu, laissé sans
// goroutine (en échec — Atlas plein, par exemple —, ou en attente après un
// redémarrage qui ne l'a pas relancé) : remis en attente et en file, sans
// nouveau job. ok=false : il est déjà en file ici, ou terminé (vrai
// doublon).
func (m *JobManager) requeueIndex(ctx context.Context, existing Job) (Job, bool, error) {
	switch existing.Status {
	case StatusFailed, StatusPending, StatusRunning:
	default:
		return existing, false, nil
	}
	if existing.Status != StatusFailed && !existing.IndexOnly {
		// Un traitement complet en attente ou en cours : il est dans la file
		// des modèles, pas dans celle de l'indexation.
		return existing, false, nil
	}
	if !m.markQueued(existing.ID) {
		return existing, false, nil
	}
	job, ok, err := m.db(ctx).Get(ctx, existing.ID) // complet : il repasse par Update
	if err != nil || !ok {
		m.unmarkQueued(existing.ID)
		if err == nil {
			err = ErrNotFound
		}
		return existing, false, fmt.Errorf("webapp: reprise de %s : %w", existing.ID, err)
	}
	job.Status, job.IndexOnly, job.Err = StatusPending, true, ""
	job.StartedAt, job.FinishedAt = time.Time{}, time.Time{}
	if err := m.db(ctx).Update(ctx, job); err != nil {
		m.unmarkQueued(job.ID)
		if errors.Is(err, ErrStorageFull) {
			m.markStorageFull()
		}
		return existing, false, fmt.Errorf("webapp: reprise de %s : %w", job.ID, err)
	}
	if job.Env == "" {
		job.Env = m.scopeOf(ctx).Env
	}
	m.launchIndex(job)
	job.Content = nil
	return job, true, nil
}

// SubmitIndexOnly dépose un fichier en mode « stocker et indexer » (import
// en masse) : stocké, converti en PDF si besoin, miniature, texte natif
// cherchable — **sans aucun modèle** et sans prendre la file des modèles.
// Le traitement IA se lance ensuite à la demande (ProcessWithAI).
//
// Un fichier aux mêmes octets déjà présent dans l'environnement rend le job
// existant et ErrDuplicate. Atlas plein rend ErrStorageFull — et pendant
// StorageFullPause, les dépôts suivants sont refusés sans rien écrire.
//
// Raccourci de SubmitFile (Submission.IndexOnly) : folder est le chemin du
// dossier de destination (créé si besoin).
func (m *JobManager) SubmitIndexOnly(ctx context.Context, filename, folder string, content []byte) (Job, error) {
	res, err := m.SubmitFile(ctx, Submission{Filename: filename, Content: content, Folder: folder, IndexOnly: true})
	if err != nil {
		return Job{}, err
	}
	if res.Duplicate {
		return res.Job, ErrDuplicate
	}
	return res.Job, nil
}

// acquireIndex réserve une place dans la file d'indexation, séparée de
// celle des modèles.
func (m *JobManager) acquireIndex() func() {
	m.indexOnce.Do(func() {
		n := m.IndexConcurrency
		if n <= 0 {
			n = 1
		}
		if n > 2 {
			n = 2
		}
		m.indexSem = make(chan struct{}, n)
	})
	m.indexSem <- struct{}{}
	return func() { <-m.indexSem }
}

func (m *JobManager) indexConverter() formats.Converter {
	if m.IndexConverter != nil {
		return m.IndexConverter
	}
	return m.Converter
}

// index traite un job de l'import en masse, à son tour dans la file
// d'indexation : conversion en PDF, miniature, texte natif. Jamais de
// modèle.
func (m *JobManager) index(job Job) {
	ctx := logging.WithJob(tenancy.WithScope(context.Background(), tenancy.System(m.envOf(job))), job.ID)
	defer m.unmarkQueued(job.ID)
	release := m.acquireIndex()
	defer release()

	// Atlas plein : le job attend en « pending », sans erreur à son nom, la
	// fin de la pause — puis reprend de lui-même.
	m.waitStorage()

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
	result, err := m.indexText(ctx, job, fam)
	if err != nil {
		m.finish(ctx, job, pipeline.Result{}, err)
		return
	}
	if m.Renderer != nil {
		if _, _, err := m.Thumbnail(ctx, job.ID); err != nil && !errors.Is(err, ErrNoThumbnail) {
			if errors.Is(err, ErrStorageFull) {
				m.finish(ctx, job, pipeline.Result{}, err)
				return
			}
			m.logErr(ctx, job.ID, "webapp: miniature non produite", err)
		}
	}
	m.finishIndexed(ctx, job, result)
}

func (m *JobManager) indexText(ctx context.Context, job Job, fam formats.Family) (pipeline.Result, error) {
	if m.Indexer == nil {
		return pipeline.Result{}, fmt.Errorf("webapp: %s : indexation non configurée", job.Filename)
	}
	input, err := m.pipelineInput(ctx, job, fam, m.indexConverter())
	if err != nil {
		return pipeline.Result{}, err
	}
	path, cleanup, err := m.materialize(input, ".pdf")
	if err != nil {
		return pipeline.Result{}, fmt.Errorf("webapp: write temp file: %w", err)
	}
	defer cleanup()
	return m.Indexer.Index(ctx, path)
}

// finishIndexed termine une indexation : statut « indexé », texte natif
// cherchable, pages à lire par OCR comptées.
func (m *JobManager) finishIndexed(ctx context.Context, job Job, result pipeline.Result) {
	job.FinishedAt = time.Now()
	job.Status = StatusIndexed
	job.IndexOnly = true
	job.Err = ""
	job.DocType = ""
	job.Result = &result
	job.SearchText = result.SearchText
	job.OCRPages = len(pipeline.PagesNeedingOCR(result))
	if err := m.save(ctx, job); err != nil {
		if errors.Is(err, ErrStorageFull) {
			m.markStorageFull()
		}
		m.logErr(ctx, job.ID, "webapp: état du job non enregistré", err)
	}
	m.forgetRequester(job.ID)
	if m.OnFinish != nil {
		m.OnFinish(job)
	}
}

// indexAll indexe des jobs déjà marqués en file, avec autant de goroutines
// que de places dans la file d'indexation — pas une par job : une reprise
// après redémarrage peut en compter des milliers.
func (m *JobManager) indexAll(jobs []Job) {
	if len(jobs) == 0 {
		return
	}
	workers := m.IndexConcurrency
	if workers <= 0 {
		workers = 1
	}
	if workers > 2 {
		workers = 2
	}
	ch := make(chan Job)
	for i := 0; i < workers; i++ {
		go func() {
			for job := range ch {
				m.index(job)
			}
		}()
	}
	go func() {
		for _, job := range jobs {
			ch <- job
		}
		close(ch)
	}()
}
