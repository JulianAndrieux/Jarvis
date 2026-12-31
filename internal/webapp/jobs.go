// Package webapp orchestre le pipeline jarvis pour une interface web :
// soumission d'un document, suivi asynchrone d'un job, récupération du
// résultat une fois prêt. Aucune dépendance HTTP ici — c'est cmd/jarvisapp
// qui expose ça sur le réseau.
package webapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/parsing"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Status est l'état d'avancement d'un job.
type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
	// StatusIndexed : stocké, converti en PDF, texte natif cherchable — mais
	// pas d'extraction (import en masse « stocker et indexer »). Aucun
	// modèle n'a été appelé ; le traitement IA reste à lancer
	// (JobManager.ProcessWithAI).
	StatusIndexed Status = "indexed"
)

// Job est le suivi d'une soumission de document. Content est le PDF
// source lui-même (persisté via Store, ex. MongoDB — voir CLAUDE.md pour
// la portée de l'exception à "aucune donnée ne sort de la machine").
// DocType n'est connu qu'une fois le job terminé (StatusDone) —
// déterminé par classification automatique (internal/classify), pas
// choisi par l'utilisateur à l'upload : "" tant que le job n'est pas
// terminé, et peut rester "" même terminé si aucun type ne correspond.
// Result n'est renseigné que si Status == StatusDone ; Err seulement si
// Status == StatusFailed.
type Job struct {
	ID string
	// Env est l'environnement propriétaire du document. Renseigné par le
	// Store à la lecture (jamais par l'appelant) : un job sait ainsi dans
	// quel environnement il vit, ce dont le traitement de fond a besoin
	// pour se scoper lui-même — il tourne dans sa propre goroutine, hors
	// de toute requête.
	Env       tenancy.EnvID
	DocType   string
	Filename  string
	Content   []byte
	Status    Status
	CreatedAt time.Time
	// StartedAt est l'instant où le traitement EN COURS a commencé —
	// distinct de CreatedAt (l'upload initial) : un job relancé
	// manuellement (Reprocess, jalon 17) garde son CreatedAt d'origine,
	// mais StartedAt est réinitialisé à chaque nouvelle tentative.
	// Répond à la demande "un timestamp de début" (jalon 20) — sans lui,
	// rien ne dit depuis quand le traitement affiché est réellement en
	// cours, en particulier après une ré-extraction.
	StartedAt  time.Time
	FinishedAt time.Time
	Result     *pipeline.Result
	Err        string
	// Tags est librement éditable par l'utilisateur (bibliothèque de
	// documents, jalon 17) — n'a aucune incidence sur le traitement.
	Tags []string
	// Comment est le commentaire libre de l'utilisateur sur le document
	// (ticket "Ajouter commentaire sur document"). Ses mots sont trouvés
	// par la barre de recherche, comme les tags.
	Comment string
	// FolderID est le dossier du document ("" : la racine — et tous les
	// documents d'avant les dossiers). Écrit par Create (import vers un
	// dossier) puis seulement par Store.SetFolder, jamais par Update. Le
	// chemin lisible se calcule par FolderTree.
	FolderID string
	// SearchText est le texte du document (natif ou Markdown VLM, cf.
	// pipeline.Result.SearchText) — recopié ici uniquement pour que
	// Store.List puisse chercher dedans sans désérialiser tout Result
	// (jalon 18, "chercher dans les documents").
	SearchText string
	// Thumbnail est la miniature PNG de la première page (jalon 22,
	// grille de la bibliothèque de documents), générée à la demande par
	// JobManager.Thumbnail puis persistée via Store.SetThumbnail. nil tant
	// qu'elle n'a jamais été demandée.
	Thumbnail []byte
	// Progress est l'avancement du dernier traitement (jalon 23) : étape,
	// compteurs de pages, texte déjà lu. Écrit au fil de l'eau via
	// Store.SetProgress, effacé au début de chaque nouvelle tentative, et
	// conservé ensuite — un job interrompu garde ainsi les pages déjà
	// lues. Sans objet une fois Result disponible (Result.Pages fait foi).
	Progress *pipeline.Progress

	// Format (famille : "pdf", "word", "sheet"... cf. internal/formats),
	// MIME et Size décrivent le fichier déposé, détectés à la soumission
	// (jalon 25). SourceHash est son SHA-256 (hexadécimal) — la
	// provenance exigée par le brief, calculée une fois pour toutes.
	Format     string
	MIME       string
	Size       int64
	SourceHash string

	// Version monte à chaque écriture. Contrairement aux notes et aux
	// tâches, les écritures d'un document ne sont pas conditionnées par
	// elle : celles de la machine (statut, avancement, résultat) et celles
	// de l'humain (tags, commentaire) portent sur des champs disjoints, par
	// écritures ciblées — c'est la leçon des jalons 23 et 39, et il n'y a
	// donc pas de perte à empêcher ici. La version sert d'ancrage au rebase
	// du changeset (jalon 49) : elle dit si le document a bougé depuis
	// qu'une modification a été mise en attente.
	Version int

	// IndexOnly : le dernier dépôt ou traitement de ce job est une
	// indexation seule (import en masse) — jamais les modèles. Remis à false
	// par le traitement IA à la demande.
	IndexOnly bool
	// OCRPages : nombre de pages sans texte natif (scans) que seul le
	// traitement IA (VLM) saurait lire. 0 après un traitement complet.
	OCRPages int
	// Generated : le fichier a été produit par Jarvis (créé par
	// l'assistant, CreateGenerated) — stocké seulement, ni classification
	// ni extraction. Fixé à la création, jamais écrit par Update.
	Generated bool
}

// ErrNoThumbnail : le fichier n'a pas de miniature (fichier seulement
// stocké, sans version PDF) — l'interface affiche alors une icône.
var ErrNoThumbnail = errors.New("webapp: no thumbnail for this file type")

// ErrStorageFull : l'espace de stockage MongoDB Atlas est plein (quota
// atteint). L'import s'arrête une fois, avec StorageFullMessage, plutôt
// que d'échouer fichier par fichier.
var ErrStorageFull = errors.New("espace de stockage MongoDB Atlas plein")

// ErrDuplicate : un fichier aux mêmes octets (même SHA-256) existe déjà
// dans l'environnement — l'import en masse l'ignore.
var ErrDuplicate = errors.New("webapp: document déjà importé (même SHA-256)")

// ErrBusy : le document est déjà en attente ou en cours de traitement.
var ErrBusy = errors.New("webapp: document déjà en cours de traitement")

// ErrNotFound : aucun document de cet identifiant dans l'environnement.
var ErrNotFound = errors.New("webapp: document introuvable")

// ErrJobExists : Store.Create avec un identifiant déjà pris. Un
// identifiant de job est unique dans toute l'instance, tous environnements
// confondus (randomID tire 128 bits) ; l'isolation tient au filtre env_id,
// pas à un espace de noms par environnement (audit QUA-01).
var ErrJobExists = errors.New("webapp: un job de cet identifiant existe déjà")

// ErrNotIndexed : le traitement IA à la demande ne vise qu'un document
// indexé (ou un traitement en échec, à retenter) — un document déjà traité
// se ré-extrait en changeant son type.
var ErrNotIndexed = errors.New("webapp: document déjà traité par l'IA (change son type pour le ré-extraire)")

// StorageFullMessage est ce que voit l'utilisateur quand Atlas est plein.
// Il doit rester vrai : les fichiers déjà en file reprennent d'eux-mêmes à
// la fin de la pause (index), et relancer l'import reprend ceux restés en
// échec ou en attente (SubmitFile, Submission.IndexOnly) au lieu de les prendre pour des
// doublons.
const StorageFullMessage = "Espace MongoDB Atlas plein : import arrêté. Libère de l'espace (ou augmente le quota Atlas) puis relance l'import — les fichiers déjà importés sont ignorés, ceux restés en échec ou en attente sont repris. Les fichiers déjà en file reprennent d'eux-mêmes après 15 minutes."

// StorageFullPause : après une erreur de quota, les dépôts en masse sont
// refusés d'emblée pendant cette durée (en mémoire : un redémarrage
// l'oublie).
const StorageFullPause = 15 * time.Minute

// Runner exécute le pipeline complet pour un document, à partir d'un
// chemin de fichier local (les outils sous-jacents — pdftotext, pdftoppm —
// opèrent sur des fichiers). RunAuto détermine lui-même le type de
// document par classification automatique ; RunWithType l'impose
// explicitement — utilisé quand l'utilisateur réattribue manuellement le
// type d'un document (bibliothèque de documents, jalon 17). Les deux sont
// satisfaites par pipeline.Pipeline par typage structurel — une fake
// suffit pour les tests, aucun modèle ni GPU requis.
type Runner interface {
	RunAuto(ctx context.Context, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error)
	RunWithType(ctx context.Context, docType, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error)
}

// JobManager orchestre la soumission et le traitement asynchrone des
// jobs. La persistance (Store) est injectée : FakeStore en test, une
// implémentation réelle (ex. MongoStore) en production — JobManager ne
// sait pas laquelle.
//
// Le pipeline étant basé sur des chemins de fichiers, JobManager
// matérialise Content dans un fichier temporaire (sous WorkDir) le temps
// du traitement, puis le supprime — que le traitement réussisse ou non.
type JobManager struct {
	store  Store
	runner Runner

	// WorkDir est le répertoire des fichiers temporaires de traitement ;
	// "" laisse os.CreateTemp choisir (répertoire temporaire du système).
	WorkDir string

	// Converter produit la version PDF des fichiers non-PDF (jalon 25) ;
	// nil : un tel fichier échoue avec une erreur explicite.
	Converter formats.Converter

	// Concurrency borne le nombre de documents traités simultanément
	// (file d'attente globale, jalon 25) ; 0 -> 1. Un dépôt de nombreux
	// fichiers d'un coup ne doit pas envoyer autant d'appels simultanés
	// aux modèles (cf. jalon 21 bis). Les jobs en attente restent
	// StatusPending jusqu'à leur tour.
	Concurrency int
	semOnce     sync.Once
	sem         chan struct{}
	// Gate, si non-nil, remplace la file propre au JobManager par une
	// file partagée avec l'agent des tickets (jalon 27) : documents et
	// tickets n'appellent jamais les modèles en même temps.
	Gate *gate.Gate

	// Renderer rend la première page en PNG pour les miniatures (jalon
	// 22) — le même port que l'étage Parsing (PdftoppmRenderer en
	// production). nil : Thumbnail retourne une erreur explicite.
	Renderer parsing.Renderer

	// OnFinish, si non-nil, est appelé (depuis la goroutine du job) une
	// fois le job terminé (Done ou Failed), avec l'état final du job.
	OnFinish func(job Job)

	// OnProcessed, si non-nil, est appelé à la fin d'un traitement demandé
	// par un humain (dépôt, ré-extraction, traitement IA d'un document),
	// avec le user qui l'a demandé — pour le prévenir (notifications).
	// Jamais pour le travail de fond (dossier surveillé, import en masse,
	// traitement IA d'un dossier entier, fichier seulement stocké, reprise
	// au démarrage) : un import de milliers de fichiers ne doit pas
	// produire autant de notifications. Le demandeur est gardé en mémoire
	// seulement : perdu au redémarrage.
	OnProcessed func(ctx context.Context, job Job, requester tenancy.UserID)
	reqMu       sync.Mutex
	requesters  map[string]tenancy.Scope

	// Changes, s'il est donné, journalise ce qu'un humain modifie (jalon
	// 46). Jamais ce que la machine écrit : le statut, l'avancement, le
	// résultat d'extraction et la miniature n'ont rien à faire dans « qui a
	// changé quoi » — le Recorder ignore d'ailleurs une portée de fond.
	Changes *changes.Recorder
	// Staged et Stager, s'ils sont donnés, mettent en attente ce qu'un
	// humain modifie sur un document (tags, commentaire, suppression) —
	// jalon 49. Le traitement, lui, écrit toujours directement : il n'a pas
	// de session.
	Staged changes.ChangesetStore
	Stager *changes.Stager

	// DefaultScope est la portée utilisée quand le contexte n'en porte
	// pas. C'est un choix de câblage explicite, pas un repli caché :
	// NewJobManager la fixe sur l'unique environnement d'aujourd'hui, et
	// le jalon 45 (authentification) la remplacera par la portée de la
	// session, résolue par le middleware.
	DefaultScope tenancy.Scope

	// Folders, s'il est donné, porte les dossiers de la bibliothèque ; nil :
	// pas de dossiers (tout est à la racine, ErrFoldersDisabled).
	Folders FolderStore
	// submitMu sérialise « chercher le doublon puis créer » (SubmitFile) :
	// deux imports simultanés du même fichier ne passent pas tous les deux.
	submitMu sync.Mutex
	// folderMu sérialise la création des dossiers d'un chemin
	// (EnsureFolderPath).
	folderMu sync.Mutex

	// Indexer extrait le texte natif d'un PDF sans aucun modèle (import en
	// masse, pipeline.Pipeline.Index). nil : l'indexation échoue avec une
	// erreur explicite.
	Indexer Indexer
	// IndexConverter convertit les fichiers de l'import en masse (sa propre
	// instance LibreOffice : le convertisseur sérialise ses conversions, un
	// document importé à la main n'attend donc pas derrière des milliers de
	// fichiers). nil : Converter.
	IndexConverter formats.Converter
	// IndexConcurrency borne les indexations simultanées (conversion +
	// texte natif, CPU seulement) : 0 -> 1, plafonné à 2. File séparée de
	// celle des modèles.
	IndexConcurrency int
	indexOnce        sync.Once
	indexSem         chan struct{}

	// Pause après une erreur de quota Atlas (cf. StorageFullPause).
	storageMu        sync.Mutex
	storageFullUntil time.Time
	storagePoll      time.Duration // attente entre deux contrôles de la pause ; 0 : 30 s

	// Jobs d'indexation déjà en file dans ce processus : un dépôt du même
	// fichier est alors un vrai doublon ; sinon (job orphelin), il le reprend.
	queuedMu sync.Mutex
	queued   map[string]bool

	now           func() time.Time // injectable pour les tests ; nil : time.Now
	onIndexQueued func(Job)        // crochet de test, avant la mise en file

	newID func() (string, error) // injectable pour les tests
}

// Indexer : l'indexation sans modèle, satisfaite par pipeline.Pipeline.
type Indexer interface {
	Index(ctx context.Context, path string) (pipeline.Result, error)
}

// maxRecover borne les listes parcourues par RecoverOrphaned et le
// traitement d'un dossier : bien au-delà des ~17 000 documents de l'import
// en masse (DefaultListLimit, 200, n'y suffirait pas).
const maxRecover = 100000

// db rend la persistance vue depuis la portée de cette opération.
// Toute lecture et toute écriture du JobManager passent par ici : c'est
// le seul point où l'environnement entre en jeu.
func (m *JobManager) db(ctx context.Context) Store {
	scope := m.scopeOf(ctx)
	if m.Staged != nil && m.Stager != nil && !scope.Background() {
		return NewOverlay(m.store, m.Staged, m.Stager, scope)
	}
	return m.store.For(scope)
}

func NewJobManager(store Store, runner Runner) *JobManager {
	return &JobManager{
		store:        store,
		runner:       runner,
		newID:        randomID,
		DefaultScope: tenancy.Scope{Env: tenancy.Local, Role: tenancy.RoleOwner},
	}
}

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
	ctx := tenancy.WithScope(context.Background(), tenancy.System(m.envOf(job)))
	defer m.unmarkQueued(job.ID)
	release := m.acquireIndex()
	defer release()

	// Atlas plein : le job attend en « pending », sans erreur à son nom, la
	// fin de la pause — puis reprend de lui-même.
	m.waitStorage()

	job.Status = StatusRunning
	job.StartedAt = time.Now()
	if err := m.save(ctx, job); err != nil {
		fmt.Fprintf(os.Stderr, "webapp: update job %s to running: %v\n", job.ID, err)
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
			fmt.Fprintf(os.Stderr, "webapp: thumbnail %s: %v\n", job.ID, err)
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
		fmt.Fprintf(os.Stderr, "webapp: update job %s: %v\n", job.ID, err)
	}
	m.forgetRequester(job.ID)
	if m.OnFinish != nil {
		m.OnFinish(job)
	}
}

// ProcessWithAI lance le traitement complet (VLM, classification,
// extraction) d'un document déjà stocké — typiquement indexé par l'import
// en masse — dans la file des modèles, **en priorité basse** : un import
// normal, le tri des emails et les tickets passent devant. Asynchrone.
// Seulement un document indexé ou en échec : déjà traité, ErrNotIndexed ;
// en attente ou en cours, ErrBusy.
func (m *JobManager) ProcessWithAI(ctx context.Context, id string) error {
	return m.processWithAI(ctx, id, true)
}

// processWithAI : ProcessWithAI ; notify dit si le demandeur sera prévenu
// à la fin (pas pour le traitement d'un dossier entier).
func (m *JobManager) processWithAI(ctx context.Context, id string, notify bool) error {
	job, ok, err := m.db(ctx).Get(ctx, id)
	if err != nil {
		return fmt.Errorf("webapp: traitement IA %s : %w", id, err)
	}
	if !ok {
		return fmt.Errorf("webapp: traitement IA %s : %w", id, ErrNotFound)
	}
	switch job.Status {
	case StatusPending, StatusRunning:
		return ErrBusy
	case StatusIndexed, StatusFailed:
		// Indexé : le cas prévu. En échec : un traitement à retenter.
	default:
		// Déjà traité : la ré-extraction (changer le type) existe pour ça ;
		// relancer ici referait tout le pipeline en priorité basse, sans
		// rien de plus.
		return ErrNotIndexed
	}
	wasIndexOnly := job.IndexOnly
	job.IndexOnly = false
	job.Status = StatusPending
	job.StartedAt = time.Time{}
	job.Err = ""
	if err := m.db(ctx).Update(ctx, job); err != nil {
		return fmt.Errorf("webapp: traitement IA %s : %w", id, err)
	}
	if err := m.db(ctx).SetProgress(ctx, job.ID, nil); err != nil {
		fmt.Fprintf(os.Stderr, "webapp: clear progress %s: %v\n", job.ID, err)
	}
	// Demander le traitement IA est une décision de l'humain.
	m.recordSet(ctx, job, "traitement_ia", wasIndexOnly, false)

	if notify {
		m.rememberRequester(ctx, job.ID)
	} else {
		m.forgetRequester(job.ID)
	}
	go m.process(job, m.runner.RunAuto, gate.PriorityLow)
	return nil
}

// CountFolderForAI compte les documents indexés (pas encore traités par
// l'IA) du dossier folderID et de ses sous-dossiers.
func (m *JobManager) CountFolderForAI(ctx context.Context, folderID string) (int, error) {
	q, err := m.folderAIQuery(ctx, folderID)
	if err != nil {
		return 0, err
	}
	return m.db(ctx).Count(ctx, q)
}

// folderAIQuery : les documents indexés du dossier folderID et de ses
// sous-dossiers. La racine ("") est refusée : jamais toute la
// bibliothèque par accident.
func (m *JobManager) folderAIQuery(ctx context.Context, folderID string) (ListQuery, error) {
	if folderID == "" {
		return ListQuery{}, fmt.Errorf("webapp: traitement IA d'un dossier : racine refusée (choisis un dossier)")
	}
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return ListQuery{}, err
	}
	if _, ok := tree.Get(folderID); !ok {
		return ListQuery{}, fmt.Errorf("webapp: dossier %s : %w", folderID, ErrFolderNotFound)
	}
	return ListQuery{FolderFilter: true, Folders: tree.Descendants(folderID), Status: StatusIndexed}, nil
}

// ProcessFolderWithAI lance le traitement IA (priorité basse) de tous les
// documents indexés du dossier folderID et de ses sous-dossiers ; rend le
// nombre de documents mis en file. La racine est refusée : jamais toute la
// bibliothèque par accident.
func (m *JobManager) ProcessFolderWithAI(ctx context.Context, folderID string) (int, error) {
	q, err := m.folderAIQuery(ctx, folderID)
	if err != nil {
		return 0, err
	}
	q.SummaryOnly, q.Limit = true, maxRecover
	jobs, err := m.db(ctx).List(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("webapp: traitement IA du dossier %s : %w", folderID, err)
	}
	n := 0
	var first error
	for _, j := range jobs {
		// Par identifiant : ProcessWithAI relit le job complet (un job
		// chargé en SummaryOnly ne doit jamais repasser par Update).
		if err := m.processWithAI(ctx, j.ID, false); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		n++
	}
	return n, first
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
	ctx := tenancy.WithScope(context.Background(), tenancy.System(m.envOf(job)))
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
		fmt.Fprintf(os.Stderr, "webapp: update job %s to running: %v\n", job.ID, err)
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
		fmt.Fprintf(os.Stderr, "webapp: store progress %s: %v\n", job.ID, err)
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
			fmt.Fprintf(os.Stderr, "webapp: store preview %s: %v\n", job.ID, err)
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
		fmt.Fprintf(os.Stderr, "webapp: update job %s: %v\n", job.ID, err)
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
			fmt.Fprintf(os.Stderr, "webapp: store progress %s: %v\n", id, err)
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
		fmt.Fprintf(os.Stderr, "webapp: update job %s: %v\n", job.ID, err)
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

// ThumbnailDPI est la résolution de rendu des miniatures : ~330x470 px
// pour une page A4, assez net pour une carte de la grille (affichée
// ~160 px de large, x2 pour les écrans Retina) et quelques dizaines de Ko.
const ThumbnailDPI = 40

// Thumbnail retourne la miniature PNG de la première page du job id,
// en la générant (puis la persistant) au premier appel — les documents
// existants avant le jalon 22 n'en ont pas, et la générer à la demande
// évite toute migration. ok=false (err=nil) si le job n'existe pas.
// Un échec de rendu n'est jamais mémorisé : l'appel suivant réessaie.
func (m *JobManager) Thumbnail(ctx context.Context, id string) ([]byte, bool, error) {
	job, ok, err := m.db(ctx).Get(ctx, id)
	if err != nil || !ok {
		return nil, ok, err
	}
	if len(job.Thumbnail) > 0 {
		return job.Thumbnail, true, nil
	}
	if m.Renderer == nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: no renderer configured", id)
	}

	// Page 1 du PDF : l'original, ou la version PDF d'un fichier converti
	// (pas encore produite tant que le job n'a pas été traité).
	fam := familyOf(job)
	if !fam.Pipeline() {
		return nil, true, ErrNoThumbnail
	}
	source := FileOriginal
	if fam.NeedsRendition() {
		source = FileRendition
	}
	pdf, found, err := m.db(ctx).ReadFile(ctx, id, source)
	if err != nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: %w", id, err)
	}
	if !found {
		return nil, true, ErrNoThumbnail
	}

	path, cleanup, err := m.materialize(pdf, ".pdf")
	if err != nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: write temp file: %w", id, err)
	}
	defer cleanup()

	png, err := m.Renderer.RenderPage(ctx, path, 1, ThumbnailDPI)
	if err != nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: %w", id, err)
	}
	if err := m.db(ctx).SetThumbnail(ctx, id, png); err != nil {
		// La miniature est valide, seule sa mise en cache a échoué : on
		// la sert quand même, elle sera regénérée au prochain appel.
		fmt.Fprintf(os.Stderr, "webapp: store thumbnail %s: %v\n", id, err)
	}
	return png, true, nil
}

// Get retourne le job id, s'il existe.
func (m *JobManager) Get(ctx context.Context, id string) (Job, bool, error) {
	return m.db(ctx).Get(ctx, id)
}

// Delete supprime définitivement le job id (bibliothèque de documents,
// jalon 18) — délègue directement à Store.Delete. Ne touche pas à la
// copie locale additionnelle éventuelle (--out-dir) : celle-ci reste un
// filet de secours indépendant, jamais purgé automatiquement.
func (m *JobManager) Delete(ctx context.Context, id string) error {
	job, _, err := m.db(ctx).Get(ctx, id)
	if err != nil {
		return err
	}
	if err := m.db(ctx).Delete(ctx, id); err != nil {
		return err
	}
	m.Changes.Record(ctx, jobOp(job, "", changes.Delete))
	return nil
}

// RecoverOrphaned marque en échec tout job resté StatusPending ou
// StatusRunning — trouvé au redémarrage (jalon 20), après un incident
// réel où un job restait bloqué "running" pour toujours : la goroutine
// qui l'aurait terminé appartenait à un process précédent, disparue
// avec lui. Aucun état de reprise n'est persisté, donc ces jobs ne
// peuvent par construction jamais aboutir — les laisser tels quels
// affiche un fragment qui sonde indéfiniment dans le vide plutôt qu'un
// message actionnable. Retourne le nombre de jobs récupérés, pour le
// journaliser au démarrage.
func (m *JobManager) RecoverOrphaned(ctx context.Context) (int, error) {
	n, requeued := 0, 0
	defer func() {
		if requeued > 0 {
			fmt.Fprintf(os.Stderr, "webapp: %d indexation(s) de l'import en masse relancée(s) après redémarrage\n", requeued)
		}
	}()
	// Les deux listes d'abord : un job relancé repasse en attente et serait
	// sinon retrouvé une seconde fois dans la liste suivante.
	var orphans []Job
	for _, status := range []Status{StatusRunning, StatusPending} {
		jobs, err := m.db(ctx).List(ctx, ListQuery{Status: status, Limit: maxRecover})
		if err != nil {
			return n, fmt.Errorf("webapp: recover orphaned (%s): %w", status, err)
		}
		orphans = append(orphans, jobs...)
	}
	var toIndex []Job
	defer func() { m.indexAll(toIndex) }()
	for _, job := range orphans {
		if job.IndexOnly {
			// L'indexation n'appelle aucun modèle et ne coûte que du CPU :
			// relancée plutôt que marquée en échec (des milliers de fichiers
			// de l'import en masse attendent peut-être encore).
			//
			// Seul un job qui était en cours est réécrit : un job déjà en
			// attente a le bon statut, et RecoverOrphaned tourne avant que le
			// serveur écoute — une écriture Atlas par job, pour des milliers
			// de jobs, retarderait chaque redémarrage de plusieurs minutes
			// (au-delà du délai d'attente du lanceur).
			if job.Status != StatusPending {
				job.Status = StatusPending
				job.StartedAt = time.Time{}
				if err := m.db(ctx).Update(ctx, job); err != nil {
					fmt.Fprintf(os.Stderr, "webapp: requeue index job %s: %v\n", job.ID, err)
					continue
				}
			}
			if job.Env == "" {
				job.Env = m.scopeOf(ctx).Env
			}
			if m.markQueued(job.ID) {
				job.Content = nil
				toIndex = append(toIndex, job)
			}
			requeued++
			n++
			continue
		}
		job.Status = StatusFailed
		job.Err = "traitement interrompu par un redémarrage du serveur — relance-le (changer le type relance l'extraction)"
		job.FinishedAt = time.Now()
		if err := m.db(ctx).Update(ctx, job); err != nil {
			fmt.Fprintf(os.Stderr, "webapp: recover orphaned job %s: %v\n", job.ID, err)
			continue
		}
		n++
	}
	return n, nil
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

// List retourne les jobs correspondant à q (bibliothèque de documents,
// jalon 17) — délègue directement à Store.List.
func (m *JobManager) List(ctx context.Context, q ListQuery) ([]Job, error) {
	return m.db(ctx).List(ctx, q)
}

// Count retourne le nombre de jobs correspondant à q (tableau de bord) —
// délègue directement à Store.Count.
func (m *JobManager) Count(ctx context.Context, q ListQuery) (int, error) {
	return m.db(ctx).Count(ctx, q)
}

// SetTags remplace les tags du job id — n'a aucune incidence sur le
// traitement, purement de l'organisation côté utilisateur. Écriture
// ciblée (Store.SetTags) : jamais une relecture/réécriture du job entier,
// qui pourrait annuler une fin de traitement concurrente.
func (m *JobManager) SetTags(ctx context.Context, id string, tags []string) error {
	before, _, err := m.db(ctx).Get(ctx, id)
	if err != nil {
		return err
	}
	if err := m.db(ctx).SetTags(ctx, id, tags); err != nil {
		return fmt.Errorf("webapp: set tags %s: %w", id, err)
	}
	m.recordSet(ctx, before, "tags", before.Tags, tags)
	return nil
}

// SetComment remplace le commentaire du job id (espaces de début et de
// fin retirés). Comme les tags, sans incidence sur le traitement, et par
// écriture ciblée.
func (m *JobManager) SetComment(ctx context.Context, id, comment string) error {
	before, _, err := m.db(ctx).Get(ctx, id)
	if err != nil {
		return err
	}
	comment = strings.TrimSpace(comment)
	if err := m.db(ctx).SetComment(ctx, id, comment); err != nil {
		return fmt.Errorf("webapp: set comment %s: %w", id, err)
	}
	m.recordSet(ctx, before, "comment", before.Comment, comment)
	return nil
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
		fmt.Fprintf(os.Stderr, "webapp: update job %s to pending: %v\n", job.ID, err)
	}
	if err := m.db(ctx).SetProgress(ctx, job.ID, nil); err != nil {
		fmt.Fprintf(os.Stderr, "webapp: clear progress %s: %v\n", job.ID, err)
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

func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("webapp: random id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// conversionErrPrefix : début du message d'un échec de conversion en PDF.
// Défini ici seulement : ConversionFailed s'y fie.
const conversionErrPrefix = "webapp: conversion de "

func conversionError(name string, err error) error {
	return fmt.Errorf(conversionErrPrefix+"%s : %w", name, err)
}

// ConversionFailed : le job a échoué à la conversion en PDF — il n'a donc
// pas de version PDF à montrer (l'aperçu de sa fiche le dit, au lieu d'une
// iframe vers un fichier absent).
func ConversionFailed(j Job) bool {
	return j.Status == StatusFailed && strings.HasPrefix(j.Err, conversionErrPrefix)
}

// jobOp : une opération du journal visant ce document. Le nom du fichier
// sert d'étiquette : un identifiant ne dit rien, et le document peut avoir
// été supprimé quand on relit le journal.
func jobOp(job Job, field string, action changes.Action) changes.Op {
	return changes.Op{Kind: changes.KindDocument, Target: job.ID, Label: job.Filename, Field: field, Action: action}
}

// recordSet journalise « ce champ passe de before à after », et rien si la
// valeur n'a pas bougé.
func (m *JobManager) recordSet(ctx context.Context, job Job, field string, before, after any) {
	b, a := changes.JSON(before), changes.JSON(after)
	if b == a {
		return
	}
	op := jobOp(job, field, changes.Set)
	op.Before, op.After = b, a
	m.Changes.Record(ctx, op)
}
