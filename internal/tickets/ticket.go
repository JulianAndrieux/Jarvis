// Package tickets est l'outil de tickets de Jarvis (jalon 26) : on y
// décrit un changement voulu dans l'application, qu'un agent LLM local
// analyse (jalon 27), puis développe, teste (jalon 28) et déploie (jalon 30),
// avec deux validations humaines — le plan, puis le diff (décision de
// l'utilisateur).
package tickets

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Status est l'étape d'un ticket.
type Status string

const (
	Draft        Status = "brouillon"
	Analyzing    Status = "analyse"
	PlanReady    Status = "plan_a_valider"
	PlanApproved Status = "plan_valide"
	Developing   Status = "developpement"  // jalon 28
	Review       Status = "diff_a_valider" // jalon 28 : seconde validation
	Accepted     Status = "accepte"        // accepté sans déploiement automatique
	Deploying    Status = "deploiement"    // jalon 30
	Deployed     Status = "deploye"
	Failed       Status = "echec"
	Cancelled    Status = "annule"
	// Paused : travail de Claude interrompu par sa limite d'usage ; il
	// reprend seul à ResumeAt, à l'étape PausedStage. Pas un échec.
	Paused Status = "pause_claude"
	// Queued : lancement demandé pendant qu'un autre ticket occupe la file
	// (un ticket à la fois) ; la relève le lance, à l'étape PausedStage, dès
	// que la file est libre.
	Queued Status = "en_file"
)

// AllStatuses : tous les statuts, dans l'ordre du cycle de vie (filtres de
// la page Tickets).
var AllStatuses = []Status{Draft, Queued, Analyzing, PlanReady, PlanApproved, Developing, Paused, Review, Accepted, Deploying, Deployed, Failed, Cancelled}

// ParseStatus : le statut nommé s, s'il existe (comparaison exacte).
func ParseStatus(s string) (Status, bool) {
	for _, st := range AllStatuses {
		if string(st) == s {
			return st, true
		}
	}
	return "", false
}

// transitions : seules ces étapes s'enchaînent. Pas de plan validé sans
// analyse, un ticket annulé repart en brouillon (ressuscité) ; un échec
// se relance.
var transitions = map[Status][]Status{
	Draft:        {Analyzing, Queued, Cancelled},
	Analyzing:    {PlanReady, Failed, Paused},
	PlanReady:    {PlanApproved, Analyzing, Queued, Cancelled},
	PlanApproved: {Developing, Queued, Cancelled},
	Developing:   {Review, Failed, Paused},
	// Une pause reprend à l'étape interrompue, ou s'annule ; en échec si elle
	// ne peut plus reprendre (développement plus configuré).
	Paused:   {Analyzing, Developing, Queued, Cancelled, Failed},
	Queued:   {Analyzing, Developing, Cancelled, Failed},
	Review:   {Accepted, Deploying, Developing, Queued, Cancelled},
	Accepted: {Deploying, Cancelled},
	// Un déploiement se confirme (nouvelle version en service) ou revient
	// en revue (échec, retour arrière) — jamais annulé en plein vol.
	Deploying: {Deployed, Review, Failed},
	Failed:    {Analyzing, Developing, Queued, Cancelled},
	// Un ticket annulé se ressuscite : il repart en brouillon, d'où
	// l'analyse se relance explicitement.
	Cancelled: {Draft},
}

// CanTransition indique si un ticket peut passer de from à to.
func CanTransition(from, to Status) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Label est le libellé affiché d'un statut.
func (s Status) Label() string {
	switch s {
	case Draft:
		return "Brouillon"
	case Analyzing:
		return "Analyse en cours"
	case PlanReady:
		return "Plan à valider"
	case PlanApproved:
		return "Plan validé"
	case Developing:
		return "Développement en cours"
	case Review:
		return "Diff à valider"
	case Accepted:
		return "Accepté"
	case Deploying:
		return "Déploiement en cours"
	case Deployed:
		return "Déployé"
	case Failed:
		return "Échec"
	case Cancelled:
		return "Annulé"
	case Paused:
		return "En pause (limite Claude)"
	case Queued:
		return "En file d'attente"
	default:
		return string(s)
	}
}

// Active : l'agent travaille sur le ticket (l'interface se met à jour
// d'elle-même). Paused n'en est pas : un ticket en pause ne bloque pas un
// déploiement — mais il occupe la file (Holds).
func (s Status) Active() bool { return s == Analyzing || s == Developing || s == Deploying }

// Holds : le ticket est entamé et pas terminé, il occupe la file — aucun
// autre ne démarre avant lui (décision de l'utilisateur, 29/12/2026 : un
// ticket à la fois). Un ticket qui attend une validation compte : en lancer
// un autre sur un main sans son travail finissait en conflit de fusion. Un
// échec, lui, libère la file.
func (s Status) Holds() bool {
	return s.Active() || s == Paused || s == PlanReady || s == Review
}

// Current : le ticket qui occupe la file (celui sur lequel l'agent
// travaille d'abord) ; ok=false : la file est libre.
func Current(all []Ticket) (cur Ticket, ok bool) {
	for _, t := range all {
		if t.Status.Active() {
			return t, true
		}
		if t.Status.Holds() && !ok {
			cur, ok = t, true
		}
	}
	return cur, ok
}

// AgentKind : qui travaille sur le ticket (jalon 41) — Claude Code, ou
// le modèle local (Devstral). Vide (tickets d'avant) : le modèle local.
type AgentKind string

const (
	AgentLocal  AgentKind = "local"
	AgentClaude AgentKind = "claude"
)

// Label est le libellé affiché d'un agent.
func (a AgentKind) Label() string {
	if a == AgentClaude {
		return "Claude Code"
	}
	return "Modèle local"
}

// Kind : le type d'un ticket (ergonomie, fonctionnalité…), une simple
// étiquette pour filtrer la liste, sans effet sur le cycle. Vide : non
// classé. Liste fermée, extensible ici.
type Kind string

const (
	KindErgonomics Kind = "ergonomie"
	KindFeature    Kind = "fonctionnalite"
	KindBug        Kind = "bug"
	KindAudit      Kind = "audit"
	KindSecurity   Kind = "securite"
	KindOther      Kind = "autre"
)

// AllKinds : tous les types, dans l'ordre d'affichage (sélecteurs et
// filtres de la page Tickets).
var AllKinds = []Kind{KindFeature, KindErgonomics, KindBug, KindAudit, KindSecurity, KindOther}

// ParseKind : le type nommé s, s'il existe (comparaison exacte).
func ParseKind(s string) (Kind, bool) {
	for _, k := range AllKinds {
		if string(k) == s {
			return k, true
		}
	}
	return "", false
}

// Label est le libellé affiché d'un type.
func (k Kind) Label() string {
	switch k {
	case KindErgonomics:
		return "Ergonomie"
	case KindFeature:
		return "Fonctionnalité"
	case KindBug:
		return "Bug"
	case KindAudit:
		return "Audit"
	case KindSecurity:
		return "Sécurité"
	case KindOther:
		return "Autre"
	case "":
		return "Non classé"
	default:
		return string(k)
	}
}

// AgentSet : les agents d'un même moteur. Reviewer nil : pas de relecture.
type AgentSet struct {
	Analyst   Analyst
	Developer Developer
	Reviewer  Reviewer
}

// EventKind est la nature d'une entrée du fil d'un ticket.
type EventKind string

const (
	EventComment EventKind = "comment" // message de l'utilisateur
	EventStatus  EventKind = "status"  // changement d'étape
	EventStep    EventKind = "step"    // action de l'agent (outil appelé)
	EventPlan    EventKind = "plan"    // plan proposé par l'agent
	EventError   EventKind = "error"
)

// Author distingue l'utilisateur de l'agent dans le fil.
type Author string

const (
	AuthorUser  Author = "utilisateur"
	AuthorAgent Author = "agent"
)

// Event est une entrée du fil d'un ticket — historique en ajout seul :
// tout ce que l'agent a lu, cherché ou conclu reste consultable.
type Event struct {
	At     time.Time `bson:"at"`
	Kind   EventKind `bson:"kind"`
	Author Author    `bson:"author"`
	Text   string    `bson:"text"`
	// Detail : sortie d'un outil, tronquée (affichée repliée).
	Detail string `bson:"detail,omitempty"`
}

// Ticket est une demande de changement de l'application.
type Ticket struct {
	ID    string `bson:"_id"`
	Title string `bson:"title"`
	// Need : ce que l'utilisateur veut, en langage libre.
	Need string `bson:"need"`
	// Acceptance : critères d'acceptation, un par ligne — ce qui dira que
	// c'est fait (et que les tests de l'agent devront vérifier).
	Acceptance string `bson:"acceptance"`
	Status     Status `bson:"status"`
	// Agent : qui analyse, développe et relit ce ticket.
	Agent AgentKind `bson:"agent,omitempty"`
	// Kind : le type du ticket. Écrit à la création et par Store.SetKind,
	// jamais par Update (l'agent réécrit le ticket pendant qu'il travaille ;
	// un type changé entre-temps serait écrasé).
	Kind Kind   `bson:"kind,omitempty"`
	Plan string `bson:"plan,omitempty"`
	// Branch, Diff et Report : la branche git du développement (jalon
	// 28), le diff par rapport à main soumis à la revue, et le dernier
	// rapport de vérification (gofmt, vet, tests).
	Branch string `bson:"branch,omitempty"`
	Diff   string `bson:"diff,omitempty"`
	Report string `bson:"report,omitempty"`
	// ChangedFiles : la liste complète des fichiers touchés
	// (Workspace.ChangedPaths), prise avant la coupure du diff (Diff peut
	// être tronqué, MaxStoredDiff) ; elle fait foi pour la page et la
	// reprise. Vide (tickets d'avant) : tirée de Diff.
	ChangedFiles []string `bson:"changed_files,omitempty"`
	// Pushed : commit de main poussé vers GitHub depuis ce ticket.
	Pushed string `bson:"pushed,omitempty"`
	// Review : verdict du relecteur sur le diff soumis à la revue (jalon
	// 36) ; nil sans relecteur.
	Review *ReviewResult `bson:"review,omitempty"`
	// DeployStartedAt : instant où Deployer.Deploy a été appelé pour le
	// déploiement en cours ; nul : le déploiement n'a fait qu'attendre le
	// calme (rien à vérifier au redémarrage, il peut être repris). Écrit
	// seulement par Store.SetDeployStarted, jamais par Update.
	DeployStartedAt time.Time `bson:"deploy_started_at,omitempty"`
	// PausedStage, ResumeAt, PausedFeedback : pour un ticket en file
	// (ResumeAt : sa mise en file, qui fait l'ordre) ou en pause
	// (limite d'usage de Claude), l'étape interrompue, l'heure de reprise
	// automatique et la consigne à redonner au développeur. Persistés : un
	// redémarrage ne perd pas la reprise.
	PausedStage    Status    `bson:"paused_stage,omitempty"`
	ResumeAt       time.Time `bson:"resume_at,omitempty"`
	PausedFeedback string    `bson:"paused_feedback,omitempty"`
	CreatedAt      time.Time `bson:"created_at"`
	UpdatedAt      time.Time `bson:"updated_at"`
	Events         []Event   `bson:"events,omitempty"`
}

// MaxList borne ce que List ramène : un appelant qui reçoit autant de
// tickets sait que la liste est tronquée, et qu'un compte tiré de sa
// longueur est un minimum, pas un total.
const MaxList = 500

// summaryPrefix ouvre l'événement qui porte le résumé du développeur.
const summaryPrefix = "Diff prêt à relire — "

// Summary : ce qui a été fait, dans les mots du développeur ("" : rien
// encore). Le dernier résumé du fil fait foi.
func (t Ticket) Summary() string {
	for i := len(t.Events) - 1; i >= 0; i-- {
		if s, ok := strings.CutPrefix(t.Events[i].Text, summaryPrefix); ok && t.Events[i].Kind == EventPlan {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// Files : les fichiers touchés par le travail du ticket — la liste
// complète enregistrée, sinon (tickets d'avant) celle du diff gardé.
func (t Ticket) Files() []string {
	if len(t.ChangedFiles) > 0 {
		return t.ChangedFiles
	}
	return ChangedFiles(t.Diff)
}

// IsSensitive : p est un fichier sensible (IsSensitivePath), ou un lien
// symbolique que le diff gardé ajoute ou modifie (ticket « Sécu
// deploy-export-lien-symbolique-hors-commi »). Limite : un lien absent
// d'un diff coupé n'est pas marqué ici — il est de toute façon refusé à la
// fin du développement et au déploiement (workspace.Manager.Export).
func (t Ticket) IsSensitive(p string) bool {
	return IsSensitivePath(p) || slices.Contains(SymlinkFiles(t.Diff), p)
}

// DiffClipped : le diff gardé a été coupé (clip), des fichiers peuvent
// manquer à l'affichage.
func (t Ticket) DiffClipped() bool {
	return strings.HasSuffix(t.Diff, "\n…")
}

// HiddenFiles : les fichiers touchés qui n'apparaissent pas dans le diff
// gardé (passés après la coupure).
func (t Ticket) HiddenFiles() []string {
	shown := map[string]bool{}
	for _, p := range ChangedFiles(t.Diff) {
		shown[p] = true
	}
	var out []string
	for _, p := range t.Files() {
		if !shown[p] {
			out = append(out, p)
		}
	}
	return out
}

// EffectiveKind : le type du ticket ; sans type explicite, déduit du
// titre pour les tickets créés avant l'existence des types — « Audit »
// suivi d'un espace (seedAuditTickets) : audit ; « Sécu » suivi d'un
// espace (agent sécurité) : sécurité ; sinon non classé. Règle de préfixe
// explicite, pas d'extraction.
func (t Ticket) EffectiveKind() Kind {
	switch {
	case t.Kind != "":
		return t.Kind
	case strings.HasPrefix(t.Title, "Audit "):
		return KindAudit
	case strings.HasPrefix(t.Title, "Sécu "):
		return KindSecurity
	}
	return ""
}

// PushFailed : le dernier envoi de main vers GitHub depuis ce ticket a
// échoué.
func (t Ticket) PushFailed() bool {
	if t.Pushed != "" {
		return false
	}
	for _, e := range t.Events {
		if e.Kind == EventError && e.Text == pushFailedText {
			return true
		}
	}
	return false
}

const pushFailedText = "Push vers GitHub impossible"

// Store est le port de persistance des tickets.
type Store interface {
	Create(ctx context.Context, t Ticket) error
	Get(ctx context.Context, id string) (Ticket, bool, error)
	// Update réécrit titre, besoin, critères, statut, plan, branche, diff,
	// rapport, relecture, agent et champs de pause. Jamais le fil
	// (AppendEvent), pour qu'une mise à jour ne perde pas un événement
	// ajouté entre-temps par l'agent, ni deploy_started_at
	// (SetDeployStarted), ni kind (SetKind).
	Update(ctx context.Context, t Ticket) error
	// SetKind : écriture ciblée du type ; k vide l'efface. Erreur si le
	// ticket n'existe pas.
	SetKind(ctx context.Context, id string, k Kind) error
	// List retourne les tickets (du plus récent au plus ancien), filtrés
	// par statut si status n'est pas vide.
	List(ctx context.Context, status Status) ([]Ticket, error)
	AppendEvent(ctx context.Context, id string, e Event) error
	// SetDeployStarted : écriture ciblée de DeployStartedAt ; at nul
	// l'efface. Erreur si le ticket n'existe pas.
	SetDeployStarted(ctx context.Context, id string, at time.Time) error
	// HasTitlePrefix : vrai si un ticket, quel que soit son statut, a un
	// titre qui commence par prefix (pris littéralement). Sans borne,
	// contrairement à List.
	HasTitlePrefix(ctx context.Context, prefix string) (bool, error)
	Delete(ctx context.Context, id string) error
}

// AnalysisRequest est ce que l'agent reçoit pour analyser un ticket. Pour
// une révision, PreviousPlan et Feedback (commentaires de l'utilisateur
// depuis ce plan) lui disent quoi changer.
type AnalysisRequest struct {
	Title        string
	Need         string
	Acceptance   string
	PreviousPlan string
	Feedback     string
}

// AgentStep est une action de l'agent, ajoutée au fil du ticket.
type AgentStep struct {
	Summary string // ex. "read_file internal/webapp/store.go"
	Detail  string // sortie de l'outil (tronquée)
}

// Analyst analyse un ticket en lecture seule et propose un plan —
// agent.Analyzer en production, une fake dans les tests.
type Analyst interface {
	Analyze(ctx context.Context, req AnalysisRequest, onStep func(AgentStep)) (plan string, err error)
}

// DevRequest est ce que l'agent reçoit pour développer un ticket (jalon
// 28) : le besoin, le plan validé, et — pour une nouvelle tentative — le
// retour (rapport de vérification en échec, demande de changements).
type DevRequest struct {
	Title      string
	Need       string
	Acceptance string
	Plan       string
	Feedback   string
	// Dir est la copie de travail isolée du ticket.
	Dir string
	// Attempt : numéro de la tentative sur toute la vie du ticket
	// (relances comprises) — l'agent varie son approche au-delà de 1.
	Attempt int
}

// Developer développe un ticket dans sa copie de travail et retourne un
// résumé — agent.Developer en production.
type Developer interface {
	Develop(ctx context.Context, req DevRequest, onStep func(AgentStep)) (summary string, err error)
}

// Workspace gère la copie de travail isolée d'un ticket —
// workspace.Manager en production (branche git ticket/<id>).
type Workspace interface {
	Prepare(ctx context.Context, id string) (dir string, err error)
	Diff(ctx context.Context, dir string) (string, error)
	// ChangedPaths : les fichiers modifiés depuis la base commune avec
	// main, dans un format indépendant de la configuration git — la liste
	// que lit le contrôle SEC-04.
	ChangedPaths(ctx context.Context, dir string) ([]string, error)
	Commit(ctx context.Context, dir, message string) error
	// MergeBase intègre main dans la copie. En cas de conflit, la fusion est
	// commitée avec ses marqueurs et conflicts nomme les fichiers : c'est au
	// développeur de les résoudre.
	MergeBase(ctx context.Context, dir string) (conflicts []string, err error)
	Discard(ctx context.Context, id string) error
}

// Deployer déploie la branche d'un ticket accepté (jalon 30) —
// deploy.Deployer en production. En cas de succès, le processus est
// remplacé par la nouvelle version : c'est elle qui confirme
// (ConfirmDeployment). Une erreur signifie que main et l'application sont
// restés (ou revenus) comme avant.
type Deployer interface {
	Deploy(ctx context.Context, id string, onStep func(text, detail string)) error
}

// Pusher pousse main vers GitHub — workspace.Manager en production.
// Jamais de push forcé.
type Pusher interface {
	Push(ctx context.Context) (string, error)
}

// Verifier refait la vérification finale, indépendamment de ce que
// l'agent affirme — workspace.Checker en production.
type Verifier interface {
	Checks(ctx context.Context, dir string) (string, bool)
	Tests(ctx context.Context, dir, pkg string) (string, bool)
}

// ReviewRequest est ce que le relecteur reçoit (jalon 36) : le ticket, le
// plan validé, le diff vérifié et la copie de travail (pour lire autour).
type ReviewRequest struct {
	Title, Need, Acceptance, Plan string
	Diff                          string
	Dir                           string
	// ChangedFiles : tous les fichiers touchés (Workspace.ChangedPaths),
	// même hors du diff (ticket « Sécu relecture-auto-diff-tronque-
	// fichiers-sen »).
	ChangedFiles []string
	// SensitiveFiles : les fichiers sensibles touchés (IsSensitivePath).
	SensitiveFiles []string
	// DiffClipped : Diff a été coupé par le Manager (MaxReviewDiff).
	DiffClipped bool
	// GeneratedFiles : fichiers retirés du diff, prouvés identiques à la
	// sortie de templ generate (TemplFreshness) ; jamais un dossier ni un
	// sensible (ticket « Sécu relecture-auto-exclusion-templ-go-par-so »).
	GeneratedFiles []string
}

// ReviewIssue : une remarque du relecteur. Severity : "bloquant",
// "important" ou "mineur".
type ReviewIssue struct {
	File     string `bson:"file"`
	Line     int    `bson:"line"`
	Severity string `bson:"severity"`
	Message  string `bson:"message"`
}

// ReviewResult : le verdict du relecteur. Rounds : relectures menées
// avant ce verdict.
type ReviewResult struct {
	Approved bool          `bson:"approved"`
	Summary  string        `bson:"summary"`
	Issues   []ReviewIssue `bson:"issues,omitempty"`
	Rounds   int           `bson:"rounds"`
	// Captures : pages capturées par la relecture visuelle (jalon 38),
	// avant et après, montrées aussi à l'humain.
	Captures []ReviewCapture `bson:"captures,omitempty"`
	// DiffClipped : le relecteur n'a vu qu'une partie du diff ; Unseen :
	// les fichiers sensibles qu'il n'a pas vus en entier, et les .templ
	// sources de fichiers générés retirés qu'il n'a pas vus (ticket « Sécu
	// relecture-templ-source-ignoree-hors-diff »). Remplis par le
	// Manager ou le relecteur, jamais par le modèle (ticket « Sécu
	// relecture-auto-diff-tronque-fichiers-sen »).
	DiffClipped bool     `bson:"diff_clipped,omitempty"`
	Unseen      []string `bson:"unseen,omitempty"`
}

// Incomplete : la relecture n'a pas vu tout le diff — son verdict ne
// suffit pas à une mise en service sans humain.
func (r ReviewResult) Incomplete() bool { return r.DiffClipped || len(r.Unseen) > 0 }

// ReviewCapture : une page, avant (version en service) et après (version
// du ticket), en PNG.
type ReviewCapture struct {
	Page   string `bson:"page"`
	Before []byte `bson:"before"`
	After  []byte `bson:"after"`
}

// Reviewer relit un diff vérifié selon les standards du projet (jalon
// 36) : ce que les tests ne voient pas.
type Reviewer interface {
	Review(ctx context.Context, req ReviewRequest, onStep func(AgentStep)) (ReviewResult, error)
}
