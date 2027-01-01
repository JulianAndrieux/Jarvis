// Package webapp orchestre le pipeline jarvis pour une interface web :
// soumission d'un document, suivi asynchrone d'un job, récupération du
// résultat une fois prêt. Aucune dépendance HTTP ici — c'est cmd/jarvisapp
// qui expose ça sur le réseau.
package webapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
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

	// Log est le journal structuré (audit QUA-09) ; nil : slog.Default().
	Log *slog.Logger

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
