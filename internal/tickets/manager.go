package tickets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/logging"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Manager orchestre le cycle des tickets : création, analyse par l'agent
// (en arrière-plan), validation ou révision du plan.
type Manager struct {
	Store   Store
	Analyst Analyst
	// Log est le journal structuré (audit QUA-09) ; nil : slog.Default().
	Log *slog.Logger
	// Gate, si non-nil, est la file partagée avec le traitement des
	// documents : l'agent et le pipeline n'appellent jamais les modèles
	// en même temps.
	Gate *gate.Gate
	// DetailChars borne la sortie d'outil conservée dans le fil (0 : 4000).
	DetailChars int

	// Developer, Workspace et Verifier activent le développement (jalon
	// 28) ; si l'un manque, valider le plan s'arrête là.
	Developer Developer
	Workspace Workspace
	Verifier  Verifier
	// MaxAttempts : tentatives de développement avant l'échec (0 : 2) —
	// chaque nouvelle tentative reçoit le rapport de vérification.
	MaxAttempts int
	// Reviewer relit le diff vérifié avant la revue humaine (jalon 36) ;
	// nil : pas de relecture. MaxReviewRounds : allers-retours avec le
	// développeur avant de laisser l'humain trancher (0 : 2).
	Reviewer        Reviewer
	MaxReviewRounds int

	// Deployer active le déploiement à l'acceptation du diff (jalon 30).
	Deployer Deployer
	// Busy dit pourquoi l'application ne peut pas redémarrer maintenant
	// ("" : elle peut) — documents en traitement, autre ticket actif.
	Busy func(ctx context.Context) string
	// DeployPoll : intervalle de ré-examen de Busy (0 : 15 s) ;
	// DeployMaxWait : attente maximale (0 : 2 h) avant d'abandonner.
	DeployPoll    time.Duration
	DeployMaxWait time.Duration
	// Pusher permet de pousser main vers GitHub depuis un ticket déployé.
	Pusher Pusher
	// AutoPush : main est poussé vers GitHub après chaque déploiement
	// confirmé. Un échec est noté dans le fil ; le déploiement suivant
	// pousse tout.
	AutoPush bool

	// Claude : les agents Claude Code (jalon 41), pour les tickets dont
	// Agent vaut AgentClaude ; nil : Claude n'est pas proposé. Les champs
	// Analyst, Developer et Reviewer ci-dessus sont ceux du modèle local.
	Claude *AgentSet
	// DefaultAgent : l'agent d'un ticket créé sans choix ("" : local).
	DefaultAgent AgentKind
	// Autopilot : plan validé et diff déployé sans l'utilisateur — le
	// déploiement seulement si la vérification de Jarvis et la relecture
	// ont réussi. Personne ne relit les tickets : tout ce qui attendrait
	// l'utilisateur (relecture refusée, déploiement impossible) passe en
	// échec, que la relance automatique reprend avec la raison. Sous
	// DeployHold, il s'arrête au diff, qui attend l'utilisateur.
	Autopilot bool
	// DeployHold : non vide (raison), rien n'est mis en service ni poussé
	// vers GitHub sans validation de l'utilisateur, même en pilote
	// automatique — audit SEC-05, posé quand l'authentification est
	// désactivée.
	DeployHold string

	// OnStatus, s'il est donné, est appelé quand un ticket arrive à un état
	// qui intéresse l'utilisateur : déployé, en échec, ou en attente de sa
	// validation (plan ou diff — jamais sous pilote automatique, où rien ne
	// l'attend, sauf le diff sous DeployHold). Appelé après
	// l'enregistrement de l'état ; une panique y est contenue.
	OnStatus func(t Ticket)

	// AutoRetry : relances automatiques, par la relève, d'un ticket en
	// échec sans progrès (budget rendu quand il franchit une étape) ;
	// 0 : désactivées.
	AutoRetry int
	// RetryDelay : délai avant la première relance, compté depuis l'échec,
	// doublé à chaque relance (0 : 10 min).
	RetryDelay time.Duration
	// Now : l'horloge des pauses (limite d'usage de Claude) et des relances ; nil :
	// time.Now. Limits, si non-nil, reflète la pause en cours (barre
	// latérale, page Assistant) — réalimenté au démarrage depuis les
	// tickets en pause.
	Now    func() time.Time
	Limits *usagelimit.Tracker

	// deployMu : un seul Deployer.Deploy à la fois, même sans Gate.
	deployMu sync.Mutex
	// workMu : « la file est libre » et le lancement se décident d'un seul
	// tenant — deux clics, ou un clic et la relève, ne lancent jamais deux
	// tickets, ni deux agents sur la même copie.
	workMu sync.Mutex
}

// unattended : personne ne validera le déploiement (pilote automatique
// sans DeployHold).
func (m *Manager) unattended() bool { return m.Autopilot && m.DeployHold == "" }

// agents : les agents du ticket t (ceux du modèle local, ou Claude).
func (m *Manager) agents(t Ticket) AgentSet {
	if t.Agent == AgentClaude {
		if m.Claude == nil {
			return AgentSet{}
		}
		return *m.Claude
	}
	return AgentSet{Analyst: m.Analyst, Developer: m.Developer, Reviewer: m.Reviewer}
}

// Push pousse main vers GitHub depuis un ticket déployé (action explicite
// de l'utilisateur). Un échec est consigné dans le fil, pas renvoyé : le
// ticket reste déployé et le push peut être retenté.
func (m *Manager) Push(ctx context.Context, id string) error {
	if m.Pusher == nil {
		return fmt.Errorf("tickets: le push vers GitHub n'est pas configuré")
	}
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if t.Status != Deployed {
		return fmt.Errorf("tickets: seul un ticket déployé se pousse vers GitHub (statut : %s)", t.Status.Label())
	}
	commit, err := m.Pusher.Push(ctx)
	if err != nil {
		m.event(ctx, id, Event{Kind: EventError, Author: AuthorUser, Text: pushFailedText, Detail: err.Error()})
		return nil
	}
	t.Pushed = commit
	if err := m.Store.Update(ctx, t); err != nil {
		return err
	}
	if len(commit) > 7 {
		commit = commit[:7]
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorUser, Text: "Poussé vers GitHub : origin/main à " + commit})
	return nil
}

// Create enregistre un nouveau ticket en brouillon, pour l'agent par
// défaut.
func (m *Manager) Create(ctx context.Context, title, need, acceptance string) (Ticket, error) {
	return m.CreateFor(ctx, title, need, acceptance, "")
}

// CreateFor enregistre un nouveau ticket en brouillon pour cet agent ("" :
// l'agent par défaut).
func (m *Manager) CreateFor(ctx context.Context, title, need, acceptance string, agent AgentKind) (Ticket, error) {
	return m.CreateWith(ctx, NewTicket{Title: title, Need: need, Acceptance: acceptance, Agent: agent})
}

// NewTicket : ce qu'on donne pour créer un ticket. Kind vide : non classé.
type NewTicket struct {
	Title, Need, Acceptance string
	Agent                   AgentKind
	Kind                    Kind
}

// CreateWith crée un brouillon ; un agent ou un type inconnu est refusé,
// sans rien créer.
func (m *Manager) CreateWith(ctx context.Context, n NewTicket) (Ticket, error) {
	agent, err := m.checkAgent(n.Agent)
	if err != nil {
		return Ticket{}, err
	}
	if err := checkKind(n.Kind); err != nil {
		return Ticket{}, err
	}
	title, need, acceptance := strings.TrimSpace(n.Title), n.Need, n.Acceptance
	if title == "" {
		return Ticket{}, fmt.Errorf("tickets: le titre est obligatoire")
	}
	id, err := newID()
	if err != nil {
		return Ticket{}, err
	}
	now := time.Now()
	t := Ticket{ID: id, Title: title, Need: strings.TrimSpace(need), Acceptance: strings.TrimSpace(acceptance), Status: Draft, Agent: agent, Kind: n.Kind, CreatedAt: now, UpdatedAt: now}
	if err := m.Store.Create(ctx, t); err != nil {
		return Ticket{}, err
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorUser, Text: "Ticket créé"})
	return t, nil
}

// checkAgent : l'agent demandé, s'il existe sur cette instance ("" :
// l'agent par défaut).
func (m *Manager) checkAgent(agent AgentKind) (AgentKind, error) {
	if agent == "" {
		agent = m.DefaultAgent
	}
	switch agent {
	case "", AgentLocal:
		return AgentLocal, nil
	case AgentClaude:
		if m.Claude == nil {
			return "", fmt.Errorf("tickets: Claude Code n'est pas configuré sur cette instance")
		}
		return AgentClaude, nil
	}
	return "", fmt.Errorf("tickets: agent inconnu %q", agent)
}

// checkKind : "" (non classé) ou un type connu.
func checkKind(k Kind) error {
	if k == "" {
		return nil
	}
	if _, ok := ParseKind(string(k)); !ok {
		return fmt.Errorf("tickets: type inconnu %q", k)
	}
	return nil
}

// SetKind change le type d'un ticket, à toute étape : une simple
// étiquette, sans effet sur le cycle. Écriture ciblée (Store.SetKind) :
// une Update de l'agent en cours ne l'écrase pas.
func (m *Manager) SetKind(ctx context.Context, id string, k Kind) error {
	if err := checkKind(k); err != nil {
		return err
	}
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if t.Kind == k {
		return nil
	}
	if err := m.Store.SetKind(ctx, id, k); err != nil {
		return err
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorUser, Text: "Type : " + k.Label()})
	return nil
}

// SetAgent change l'agent d'un ticket sur lequel personne ne travaille.
func (m *Manager) SetAgent(ctx context.Context, id string, agent AgentKind) error {
	agent, err := m.checkAgent(agent)
	if err != nil {
		return err
	}
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if t.Status.Active() || t.Status == Deployed || t.Status == Cancelled {
		return fmt.Errorf("tickets: agent inchangeable à l'étape « %s »", t.Status.Label())
	}
	if t.Agent == agent {
		return nil
	}
	t.Agent = agent
	if err := m.Store.Update(ctx, t); err != nil {
		return err
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorUser, Text: "Agent : " + agent.Label()})
	return nil
}

// PickUp — la relève automatique — traite les tickets un par un. Rien si
// l'agent travaille. Sinon : reprend un ticket en pause (limite d'usage de
// Claude) arrivé à son heure ; puis, seulement si aucun ticket entamé
// n'occupe la file (Status.Holds) : le plus ancien ticket mis en file par
// l'utilisateur, le plus ancien échec dont la relance est due (AutoRetry),
// le plus ancien brouillon. Retourne l'identifiant du ticket lancé ("" :
// rien à faire).
func (m *Manager) PickUp(ctx context.Context) (string, error) {
	return m.pickUp(ctx, true)
}

func (m *Manager) pickUp(ctx context.Context, drafts bool) (string, error) {
	all, err := m.Store.List(ctx, "")
	if err != nil {
		return "", err
	}
	for i := range all {
		if all[i].Status.Active() {
			return "", nil
		}
	}
	if id, err := m.resumeDue(ctx, all); err != nil || id != "" {
		return id, err
	}
	if _, held := Current(all); held {
		return "", nil
	}
	if id, err := m.startQueued(ctx, all); err != nil || id != "" {
		return id, err
	}
	if !drafts {
		return "", nil
	}
	var oldest *Ticket
	var failed []Ticket
	for i := range all {
		if all[i].Status == Failed {
			failed = append(failed, all[i])
		}
		if all[i].Status != Draft {
			continue
		}
		if oldest == nil || all[i].CreatedAt.Before(oldest.CreatedAt) {
			oldest = &all[i]
		}
	}
	if m.AutoRetry > 0 && len(failed) > 0 {
		if id, err := m.retryFailed(ctx, failed); id != "" || err != nil {
			return id, err
		}
	}
	if oldest == nil {
		return "", nil
	}
	if err := m.startAnalysis(ctx, oldest.ID, "Pris par la relève automatique — analyse lancée"); err != nil {
		return "", err
	}
	return oldest.ID, nil
}

// RunPickUp relève les brouillons à chaque intervalle — plus tôt si une
// reprise après la limite d'usage tombe avant —, jusqu'à l'arrêt de ctx.
func (m *Manager) RunPickUp(ctx context.Context, interval time.Duration) {
	m.runLoop(ctx, interval, true)
}

// RunResumes : la même boucle sans relève des brouillons — seulement les
// reprises après la limite d'usage (relève désactivée).
func (m *Manager) RunResumes(ctx context.Context, interval time.Duration) {
	m.runLoop(ctx, interval, false)
}

func (m *Manager) runLoop(ctx context.Context, interval time.Duration, drafts bool) {
	for {
		if id, err := m.pickUp(ctx, drafts); err != nil {
			m.log().ErrorContext(ctx, "tickets: relève", "err", err)
		} else if id != "" {
			m.log().InfoContext(logging.WithTicket(ctx, id), "tickets: relève : ticket lancé (ou relancé)")
		}
		wait := interval
		if paused, err := m.Store.List(ctx, Paused); err == nil {
			wait = loopWait(interval, paused, m.now())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// pauseForLimit met en pause un travail interrompu par la limite d'usage
// de Claude : il reprendra à l'étape stage, avec feedback pour le
// développeur.
func (m *Manager) pauseForLimit(ctx context.Context, t Ticket, stage Status, feedback string, le *usagelimit.Error) {
	at := usagelimit.ResumeAt(le, m.now())
	t.Status, t.PausedStage, t.ResumeAt, t.PausedFeedback = Paused, stage, at, feedback
	if err := m.Store.Update(ctx, t); err != nil {
		m.logErr(ctx, t.ID, "tickets: mise en pause non enregistrée", err)
	}
	m.Limits.Pause(at)
	text := "Limite d'usage de Claude atteinte — reprise vers " + usagelimit.Clock(at)
	if le.ResetAt.IsZero() {
		text += " (heure de remise à zéro inconnue : nouvel essai toutes les 30 min)"
	}
	m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: text, Detail: le.Text})
}

// Resume reprend tout de suite un ticket en pause (bouton « Reprendre
// maintenant »).
func (m *Manager) Resume(ctx context.Context, id string) error {
	return m.resume(ctx, id, "Reprise demandée")
}

// errCannotResume : la pause ne peut plus reprendre (étape inconnue,
// développement plus configuré) — attendre n'y changera rien.
var errCannotResume = errors.New("tickets: reprise impossible")

func (m *Manager) resume(ctx context.Context, id, label string) error {
	m.workMu.Lock()
	defer m.workMu.Unlock()
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if t.Status != Paused && t.Status != Queued {
		return fmt.Errorf("tickets: seul un ticket en pause ou en file se reprend (statut : %s)", t.Status.Label())
	}
	stage, fb := t.PausedStage, t.PausedFeedback
	if stage != Analyzing && stage != Developing {
		return fmt.Errorf("%w : étape de reprise inconnue %q", errCannotResume, stage)
	}
	if stage == Developing && !m.canDevelop(t) {
		return fmt.Errorf("%w : le développement automatique n'est pas configuré", errCannotResume)
	}
	b, blocked, err := m.blocker(ctx, t)
	if err != nil {
		return err
	}
	if blocked {
		if t.Status == Queued {
			return nil // déjà en file, il attend son tour
		}
		return m.enqueue(ctx, t, stage, fb, b)
	}
	t.Status, t.PausedStage, t.ResumeAt, t.PausedFeedback = stage, "", time.Time{}, ""
	if err := m.Store.Update(ctx, t); err != nil {
		return err
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorAgent, Text: label})
	m.refreshLimits(ctx)
	if stage == Analyzing {
		go m.analyze(t, AnalysisRequest{Title: t.Title, Need: t.Need, Acceptance: t.Acceptance, PreviousPlan: t.Plan, Feedback: feedbackSinceLastPlan(t.Events)})
	} else {
		go m.develop(t, fb)
	}
	return nil
}

// blocker : le ticket qui empêche t de démarrer maintenant. Un ticket en
// pause est déjà celui de la file : seul un agent au travail le retient.
func (m *Manager) blocker(ctx context.Context, t Ticket) (b Ticket, blocked bool, err error) {
	all, err := m.Store.List(ctx, "")
	if err != nil {
		return Ticket{}, false, err
	}
	others := all[:0:0]
	for _, o := range all {
		if o.ID != t.ID && (t.Status != Paused || o.Status.Active()) {
			others = append(others, o)
		}
	}
	b, blocked = Current(others)
	return b, blocked, nil
}

// enqueue met t en file derrière b ; il démarrera à l'étape stage.
func (m *Manager) enqueue(ctx context.Context, t Ticket, stage Status, feedback string, b Ticket) error {
	t.Status, t.PausedStage, t.ResumeAt, t.PausedFeedback = Queued, stage, m.now(), feedback
	if err := m.Store.Update(ctx, t); err != nil {
		return err
	}
	m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: fmt.Sprintf("Mis en file — un ticket à la fois : « %s » passe d'abord (%s)", b.Title, b.Status.Label())})
	return nil
}

// begin fait passer le ticket à l'étape to (analyse ou développement) si la
// file est libre ; sinon il est mis en file et started vaut false.
func (m *Manager) begin(ctx context.Context, id string, to Status, label, feedback string) (t Ticket, started bool, err error) {
	m.workMu.Lock()
	defer m.workMu.Unlock()
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return Ticket{}, false, err
	}
	if ok && t.Status != Queued && CanTransition(t.Status, to) {
		b, blocked, err := m.blocker(ctx, t)
		if err != nil {
			return Ticket{}, false, err
		}
		if blocked {
			return t, false, m.enqueue(ctx, t, to, feedback, b)
		}
	}
	t, err = m.transition(ctx, id, to, label) // refuse lui-même l'impossible
	return t, err == nil, err
}

// startQueued lance le ticket en file depuis le plus longtemps ; "" : aucun.
func (m *Manager) startQueued(ctx context.Context, all []Ticket) (string, error) {
	var next *Ticket
	for i := range all {
		if all[i].Status == Queued && (next == nil || all[i].ResumeAt.Before(next.ResumeAt)) {
			next = &all[i]
		}
	}
	if next == nil {
		return "", nil
	}
	if err := m.resume(ctx, next.ID, "File libre — c'est son tour"); err != nil {
		m.resumeFailed(ctx, next.ID, err)
		return "", err
	}
	return next.ID, nil
}

// resumeDue reprend le ticket en pause dont l'heure est passée (le plus
// en retard d'abord) ; "" : aucun.
func (m *Manager) resumeDue(ctx context.Context, all []Ticket) (string, error) {
	now := m.now()
	var due *Ticket
	for i := range all {
		t := &all[i]
		if t.Status != Paused || t.ResumeAt.After(now) {
			continue
		}
		if due == nil || t.ResumeAt.Before(due.ResumeAt) {
			due = t
		}
	}
	if due == nil {
		return "", nil
	}
	if err := m.resume(ctx, due.ID, "Reprise automatique après la limite d'usage de Claude"); err != nil {
		m.resumeFailed(ctx, due.ID, err)
		return "", err
	}
	return due.ID, nil
}

// resumeFailed sort de la boucle un ticket dont la reprise a échoué :
// impossible pour de bon, il passe en échec avec la raison ; passagère
// (base injoignable), sa reprise est repoussée de RetryUnknown. Sans quoi la
// relève le retenterait — et le journaliserait — à chaque tour.
func (m *Manager) resumeFailed(ctx context.Context, id string, cause error) {
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil || !ok || (t.Status != Paused && t.Status != Queued) {
		return
	}
	if errors.Is(cause, errCannotResume) {
		t.PausedStage, t.ResumeAt, t.PausedFeedback = "", time.Time{}, ""
		m.fail(ctx, t, "Reprise impossible", cause.Error())
		m.refreshLimits(ctx)
		return
	}
	t.ResumeAt = m.now().Add(usagelimit.RetryUnknown)
	if err := m.Store.Update(ctx, t); err != nil {
		m.logErr(ctx, t.ID, "tickets: report de la reprise non enregistré", err)
		return
	}
	m.event(ctx, id, Event{Kind: EventError, Author: AuthorAgent, Text: "Reprise impossible — nouvel essai vers " + usagelimit.Clock(t.ResumeAt), Detail: cause.Error()})
}

// refreshLimits recalcule la pause affichée depuis les tickets encore en
// pause (la plus tardive) — reprendre un ticket ne lève pas celle des autres.
func (m *Manager) refreshLimits(ctx context.Context) {
	if m.Limits == nil {
		return
	}
	paused, err := m.Store.List(ctx, Paused)
	if err != nil {
		return
	}
	m.Limits.Clear()
	for _, t := range paused {
		m.Limits.Pause(t.ResumeAt)
	}
}

// loopWait : l'attente de la boucle de relève — l'intervalle, raccourci
// jusqu'à la prochaine reprise future (au moins une seconde). Une reprise
// déjà passée n'est pas attendue : si elle n'a pas pu avoir lieu (un autre
// ticket est actif), le tour suivant à l'intervalle normal suffit.
func loopWait(interval time.Duration, paused []Ticket, now time.Time) time.Duration {
	wait := interval
	for _, t := range paused {
		if t.Status != Paused || !t.ResumeAt.After(now) {
			continue
		}
		d := t.ResumeAt.Sub(now)
		if d < time.Second {
			d = time.Second
		}
		if d < wait {
			wait = d
		}
	}
	return wait
}

func (m *Manager) Get(ctx context.Context, id string) (Ticket, bool, error) {
	return m.Store.Get(ctx, id)
}

func (m *Manager) List(ctx context.Context, status Status) ([]Ticket, error) {
	return m.Store.List(ctx, status)
}

func (m *Manager) Delete(ctx context.Context, id string) error { return m.Store.Delete(ctx, id) }

// Comment ajoute un message de l'utilisateur au fil — pris en compte par
// l'agent à la prochaine révision.
func (m *Manager) Comment(ctx context.Context, id, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	return m.Store.AppendEvent(ctx, id, Event{At: time.Now(), Kind: EventComment, Author: AuthorUser, Text: text})
}

// StartAnalysis lance l'analyse d'un brouillon ou d'un ticket en échec.
func (m *Manager) StartAnalysis(ctx context.Context, id string) error {
	return m.startAnalysis(ctx, id, "Analyse demandée")
}

func (m *Manager) startAnalysis(ctx context.Context, id, label string) error {
	return m.startAnalysisWith(ctx, id, label, func(t Ticket) AnalysisRequest {
		return AnalysisRequest{Title: t.Title, Need: t.Need, Acceptance: t.Acceptance}
	})
}

// startAnalysisWith : la transition vers l'analyse, puis l'analyse en
// arrière-plan avec la requête construite à partir du ticket.
func (m *Manager) startAnalysisWith(ctx context.Context, id, label string, req func(Ticket) AnalysisRequest) error {
	t, started, err := m.begin(ctx, id, Analyzing, label, "")
	if err != nil || !started {
		return err
	}
	go m.analyze(t, req(t))
	return nil
}

// RequestRevision renvoie le plan à l'agent avec les commentaires de
// l'utilisateur (feedback, plus ceux écrits depuis le plan).
func (m *Manager) RequestRevision(ctx context.Context, id, feedback string) error {
	if err := m.Comment(ctx, id, feedback); err != nil {
		return err
	}
	t, started, err := m.begin(ctx, id, Analyzing, "Révision du plan demandée", "")
	if err != nil || !started {
		return err
	}
	req := AnalysisRequest{Title: t.Title, Need: t.Need, Acceptance: t.Acceptance, PreviousPlan: t.Plan, Feedback: feedbackSinceLastPlan(t.Events)}
	go m.analyze(t, req)
	return nil
}

// ApprovePlan valide le plan proposé (première validation humaine) et,
// si le développement est configuré, le lance aussitôt.
func (m *Manager) ApprovePlan(ctx context.Context, id string) error {
	return m.approvePlan(ctx, id, "Plan validé")
}

func (m *Manager) approvePlan(ctx context.Context, id, label string) error {
	t, err := m.transition(ctx, id, PlanApproved, label)
	if err != nil {
		return err
	}
	if !m.canDevelop(t) {
		return nil
	}
	return m.StartDevelopment(ctx, id, "")
}

func (m *Manager) canDevelop(t Ticket) bool {
	return m.agents(t).Developer != nil && m.Workspace != nil && m.Verifier != nil
}

// StartDevelopment lance (ou relance) le développement d'un ticket au
// plan validé ; feedback (facultatif) est transmis à l'agent.
func (m *Manager) StartDevelopment(ctx context.Context, id, feedback string) error {
	return m.startDevelopment(ctx, id, feedback, "Développement lancé")
}

func (m *Manager) startDevelopment(ctx context.Context, id, feedback, label string) error {
	current, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if !m.canDevelop(current) {
		return fmt.Errorf("tickets: le développement automatique n'est pas configuré")
	}
	t, started, err := m.begin(ctx, id, Developing, label, feedback)
	if err != nil || !started {
		return err
	}
	go m.develop(t, feedback)
	return nil
}

// RequestChanges renvoie le diff à l'agent avec le retour de
// l'utilisateur (seconde validation refusée).
func (m *Manager) RequestChanges(ctx context.Context, id, feedback string) error {
	if err := m.Comment(ctx, id, feedback); err != nil {
		return err
	}
	return m.StartDevelopment(ctx, id, "Changements demandés par l'utilisateur :\n"+strings.TrimSpace(feedback))
}

// ErrNoDiff : un ticket en revue sans diff enregistré n'a rien à montrer,
// donc rien à mettre en service (garde côté serveur, pas seulement la page).
var ErrNoDiff = errors.New("tickets: aucun diff enregistré : rien à mettre en service — annule le ticket ou relance-le")

// ErrClippedDiffNotConfirmed : le diff gardé est tronqué, des fichiers
// n'ont pas été montrés ; la mise en service demande une confirmation
// explicite (ticket « Sécu fichiers-sensibles-masques-par-diff-tronque »).
var ErrClippedDiffNotConfirmed = errors.New("tickets: diff tronqué : des fichiers n'ont pas été affichés — confirme la mise en service après avoir relu la branche")

// AcceptChanges valide le diff (seconde validation humaine) et, si le
// déploiement est configuré, le lance. Un diff tronqué est refusé : voir
// AcceptReviewed.
func (m *Manager) AcceptChanges(ctx context.Context, id string) error {
	return m.AcceptReviewed(ctx, id, false)
}

// AcceptReviewed : AcceptChanges, clippedConfirmed indiquant que
// l'utilisateur a confirmé valider un diff tronqué (branche entière). Un
// ticket en revue sans diff est toujours refusé.
func (m *Manager) AcceptReviewed(ctx context.Context, id string, clippedConfirmed bool) error {
	if t, ok, err := m.Store.Get(ctx, id); err != nil {
		return err
	} else if ok && t.Status == Review {
		switch {
		case strings.TrimSpace(t.Diff) == "":
			return ErrNoDiff
		case t.DiffClipped() && !clippedConfirmed:
			return ErrClippedDiffNotConfirmed
		}
	}
	if m.Deployer == nil {
		_, err := m.transition(ctx, id, Accepted, "Diff accepté")
		return err
	}
	// Clic de l'utilisateur : il valide aussi une modification de go.mod
	// (audit SEC-04).
	return m.startDeployment(ctx, id, "Diff accepté — déploiement lancé", true)
}

// StartDeployment déploie un ticket déjà accepté (sans déploiement à
// l'époque).
func (m *Manager) StartDeployment(ctx context.Context, id string) error {
	if m.Deployer == nil {
		return fmt.Errorf("tickets: le déploiement n'est pas configuré")
	}
	return m.startDeployment(ctx, id, "Déploiement lancé", true) // clic de l'utilisateur
}

// startDeployment : approved — l'utilisateur a cliqué ; seul ce clic
// autorise la mise en service d'une modification des fichiers de module.
func (m *Manager) startDeployment(ctx context.Context, id, label string, approved bool) error {
	t, err := m.transition(ctx, id, Deploying, label)
	if err != nil {
		return err
	}
	// Nouveau déploiement : il n'a pas encore commencé. Une marque restée
	// d'une tentative précédente ramènerait seulement au comportement
	// prudent (retour en revue au redémarrage) : pas une raison d'échouer.
	if err := m.Store.SetDeployStarted(ctx, id, time.Time{}); err != nil {
		m.logErr(ctx, id, "tickets: marque de déploiement non effacée", err)
	}
	go m.deploy(t, approved)
	return nil
}

// deploy attend que l'application puisse redémarrer, prend la file des
// modèles (plus aucun document ni agent ne démarre), puis déploie.
func (m *Manager) deploy(t Ticket, approved bool) {
	ctx := logging.WithTicket(context.Background(), t.ID)
	if approved {
		ctx = WithModuleChangesApproved(ctx)
	}
	poll, maxWait := m.DeployPoll, m.DeployMaxWait
	if poll <= 0 {
		poll = 15 * time.Second
	}
	if maxWait <= 0 {
		maxWait = 2 * time.Hour
	}
	var release func()
	deadline := time.Now().Add(maxWait)
	lastReason := ""
	for {
		reason := m.busy(ctx)
		if reason == "" && m.Gate != nil {
			release = m.Gate.Acquire()
			if reason = m.busy(ctx); reason != "" {
				release()
				release = nil
			}
		}
		if reason == "" {
			break
		}
		if reason != lastReason {
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Déploiement en attente : " + reason})
			lastReason = reason
		}
		// En pilote automatique, personne ne relancerait : on attend.
		if !m.unattended() && time.Now().After(deadline) {
			m.backToReview(ctx, t.ID, "Déploiement abandonné : l'application n'a pas été disponible pour redémarrer ("+reason+").", "")
			return
		}
		time.Sleep(poll)
	}
	if release != nil {
		defer release()
	}
	// Pris seulement après l'attente : un ticket qui attend le calme ne
	// doit pas bloquer les autres sans le dire.
	m.deployMu.Lock()
	defer m.deployMu.Unlock()
	// Au redémarrage, cette marque distingue un déploiement réellement
	// commencé (à vérifier) d'une simple attente (à reprendre). Sans elle,
	// pas de déploiement : on ne saurait pas le retrouver.
	if err := m.Store.SetDeployStarted(ctx, t.ID, time.Now()); err != nil {
		m.backToReview(ctx, t.ID, "Déploiement non lancé : son début n'a pas pu être enregistré — l'application et main restent comme avant.", err.Error())
		return
	}
	err := m.Deployer.Deploy(ctx, t.ID, func(text, detail string) {
		m.event(ctx, t.ID, Event{Kind: EventStep, Author: AuthorAgent, Text: text, Detail: clip(detail, m.detailChars())})
	})
	switch {
	case errors.Is(err, ErrModuleChangeNeedsApproval), errors.Is(err, ErrAgentConfigNeedsApproval), errors.Is(err, ErrGitAttributesNeedsApproval):
		m.holdForApproval(ctx, t.ID, "Non mis en service : "+err.Error()+" — valide le diff pour le déployer.")
	case err != nil:
		m.backToReview(ctx, t.ID, "Déploiement impossible — l'application et main restent comme avant.", err.Error())
	}
}

func (m *Manager) busy(ctx context.Context) string {
	if m.Busy == nil {
		return ""
	}
	return m.Busy(ctx)
}

// backToReview : le déploiement n'a pas eu lieu (ou a été défait) ; le
// diff reste à la revue — relancer, demander des changements ou abandonner.
// En pilote automatique, c'est un échec : la relance automatique le
// reprend.
func (m *Manager) backToReview(ctx context.Context, id, msg, detail string) {
	m.toReview(ctx, id, msg, detail, true)
}

// holdForApproval : le diff attend la validation de l'utilisateur (audit
// SEC-04, fichiers de module) — toujours en revue, jamais en échec : la
// relance automatique referait le même diff.
func (m *Manager) holdForApproval(ctx context.Context, id, msg string) {
	m.toReview(ctx, id, msg, "", false)
}

func (m *Manager) toReview(ctx context.Context, id, msg, detail string, failUnattended bool) {
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil || !ok {
		m.logErr(ctx, id, "tickets: ticket introuvable après déploiement", err)
		return
	}
	t.Status = Review
	if failUnattended && m.unattended() {
		t.Status = Failed
	}
	if err := m.Store.Update(ctx, t); err != nil {
		m.logErr(ctx, id, "tickets: retour en revue non enregistré", err)
		m.event(ctx, id, Event{Kind: EventError, Author: AuthorAgent, Text: msg, Detail: clip(detail, m.detailChars())})
		return
	}
	m.event(ctx, id, Event{Kind: EventError, Author: AuthorAgent, Text: msg, Detail: clip(detail, m.detailChars())})
	m.notify(t)
}

// ConfirmDeployment : appelé par la nouvelle version une fois en service.
// La branche est dans main : la copie de travail est supprimée.
func (m *Manager) ConfirmDeployment(ctx context.Context, id, commit string) error {
	if len(commit) > 7 {
		commit = commit[:7]
	}
	t, err := m.transition(ctx, id, Deployed, "Déployé : main à "+commit+", application redémarrée sur la nouvelle version")
	if err != nil {
		return err
	}
	m.notify(t)
	if m.Workspace != nil && t.Branch != "" {
		if err := m.Workspace.Discard(ctx, id); err != nil {
			m.event(ctx, id, Event{Kind: EventError, Author: AuthorAgent, Text: "Copie de travail non supprimée : " + err.Error()})
		}
	}
	switch {
	case !m.AutoPush || m.Pusher == nil:
	case m.DeployHold != "":
		m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Pas d'envoi automatique vers GitHub : " + m.DeployHold})
	default:
		// En arrière-plan : le réseau ne retarde pas le démarrage.
		go func() {
			pctx := logging.WithTicket(context.Background(), id)
			if err := m.Push(pctx, id); err != nil {
				m.log().ErrorContext(pctx, "tickets: push après déploiement", "err", err)
			}
		}()
	}
	return nil
}

// DeploymentRolledBack : la nouvelle version s'est arrêtée avant d'être
// confirmée ; l'ancienne a été rétablie (binaire et code).
func (m *Manager) DeploymentRolledBack(ctx context.Context, id, reason string) error {
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if !CanTransition(t.Status, Review) {
		return fmt.Errorf("tickets: impossible de passer de « %s » à « %s »", t.Status.Label(), Review.Label())
	}
	m.backToReview(ctx, id, "Déploiement annulé : la nouvelle version s'est arrêtée au démarrage — ancienne version rétablie, main ramené à son état d'avant.", reason)
	return nil
}

// Cancel clôt le ticket ; sa copie de travail éventuelle est supprimée.
func (m *Manager) Cancel(ctx context.Context, id string) error {
	t, err := m.transition(ctx, id, Cancelled, "Ticket annulé")
	if err != nil {
		return err
	}
	if t.Branch != "" && m.Workspace != nil {
		if err := m.Workspace.Discard(ctx, id); err != nil {
			m.event(ctx, id, Event{Kind: EventError, Author: AuthorAgent, Text: "Copie de travail non supprimée : " + err.Error()})
		}
	}
	return nil
}

// Resurrect ramène un ticket annulé en brouillon : il peut repartir de
// zéro (analyse, agent, relève automatique) sans être retapé. La copie de
// travail ayant été supprimée à l'annulation, branche, diff, rapport et
// relecture sont oubliés — ils désigneraient un travail qui n'existe
// plus ; le plan reste, mémoire de l'analyse précédente.
func (m *Manager) Resurrect(ctx context.Context, id string) error {
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("tickets: %s introuvable", id)
	}
	if !CanTransition(t.Status, Draft) {
		return fmt.Errorf("tickets: impossible de passer de « %s » à « %s »", t.Status.Label(), Draft.Label())
	}
	t.Status = Draft
	t.Branch, t.Diff, t.Report, t.Review, t.ChangedFiles = "", "", "", nil, nil
	if err := m.Store.Update(ctx, t); err != nil {
		return err
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorUser, Text: "Ticket ressuscité — remis en brouillon (branche, diff et rapport de l'ancienne tentative oubliés)"})
	return nil
}

// RecoverOrphaned marque en échec les analyses et développements
// interrompus par un redémarrage (la goroutine qui les menait a disparu
// avec le process). Un déploiement interrompu après l'appel à
// Deployer.Deploy (DeployStartedAt posé) revient en revue ; un déploiement
// qui n'avait fait qu'attendre le calme est repris — avec ou sans pilote
// automatique, quelqu'un l'avait demandé —, un ticket à la fois, du plus
// ancien au plus récent. À appeler après la confirmation d'un déploiement
// (marqueur) : le ticket qui vient d'être déployé n'est alors plus listé.
func (m *Manager) RecoverOrphaned(ctx context.Context) (int, error) {
	n, err := m.recoverAgentWork(ctx)
	if err != nil {
		return 0, err
	}
	// Les tickets en pause (limite d'usage de Claude) ne sont pas des
	// orphelins : ils gardent leur heure de reprise, que le suivi retrouve.
	paused, err := m.Store.List(ctx, Paused)
	if err != nil {
		return 0, err
	}
	for _, t := range paused {
		m.Limits.Pause(t.ResumeAt)
	}
	deploying, err := m.Store.List(ctx, Deploying)
	if err != nil {
		return 0, err
	}
	var resume []Ticket
	for _, t := range deploying {
		t, ok, err := m.Store.Get(ctx, t.ID)
		if err != nil || !ok {
			continue
		}
		switch {
		case !t.DeployStartedAt.IsZero():
			m.backToReview(ctx, t.ID, "Déploiement interrompu par un redémarrage de l'application — vérifie main (git log) avant de relancer.", "")
		case m.Deployer == nil:
			m.backToReview(ctx, t.ID, "Déploiement interrompu par un redémarrage avant d'avoir commencé, et le déploiement n'est plus configuré sur cette instance — relance-le quand il le sera.", "")
		default:
			resume = append(resume, t)
		}
	}
	sort.SliceStable(resume, func(i, j int) bool { return resume[i].CreatedAt.Before(resume[j].CreatedAt) })
	if len(resume) > 0 {
		go m.resumeDeployments(resume)
	}
	return n + len(deploying), nil
}

// resumeDeployments reprend, l'un après l'autre, des déploiements qui
// n'avaient fait qu'attendre le calme. En production, un Deploy réussi
// remplace le processus : les suivants seront repris au démarrage suivant,
// sur le main qui aura avancé.
func (m *Manager) resumeDeployments(ts []Ticket) {
	ctx := context.Background()
	for _, t := range ts {
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Déploiement repris après redémarrage de l'application : il n'avait fait qu'attendre le calme, rien n'avait été touché — main sera réintégré, vérification et essai à blanc refaits."})
		// Sans pilote automatique (ou sous DeployHold), tout déploiement a
		// été lancé par un clic : la validation tient. Sans surveillance, elle
		// est perdue ; le déployeur refuse alors un diff de module, qui
		// revient en revue.
		m.deploy(t, !m.unattended())
	}
}

// recoverAgentWork : analyses et développements interrompus → échec.
// Traités avant les déploiements, que Busy ne doit plus voir occupés.
func (m *Manager) recoverAgentWork(ctx context.Context) (int, error) {
	var list []Ticket
	interrupted := []Status{Analyzing, Developing}
	if m.Autopilot {
		// Étapes de passage en pilote automatique : un ticket qui s'y trouve
		// au démarrage y a été coupé, et personne ne viendra le valider.
		interrupted = append(interrupted, PlanReady, PlanApproved)
		// Sous DeployHold, un diff en revue attend légitimement
		// l'utilisateur.
		if m.unattended() {
			interrupted = append(interrupted, Review)
		}
	}
	for _, st := range interrupted {
		l, err := m.Store.List(ctx, st)
		if err != nil {
			return 0, err
		}
		list = append(list, l...)
	}
	n := 0
	for _, t := range list {
		t, ok, err := m.Store.Get(ctx, t.ID) // la liste n'a pas diff ni rapport
		if err != nil || !ok {
			continue
		}
		// Un diff de module attend légitimement l'utilisateur (audit SEC-04).
		// De même pour les réglages de Claude Code et les attributs git.
		if t.Status == Review && len(HeldPaths(t.Files())) > 0 {
			continue
		}
		n++
		t.Status = Failed
		if err := m.Store.Update(ctx, t); err != nil {
			return 0, err
		}
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Travail de l'agent interrompu par un redémarrage de l'application — relance-le."})
		m.notify(t)
	}
	return n, nil
}

func (m *Manager) transition(ctx context.Context, id string, to Status, label string) (Ticket, error) {
	t, ok, err := m.Store.Get(ctx, id)
	if err != nil {
		return Ticket{}, err
	}
	if !ok {
		return Ticket{}, fmt.Errorf("tickets: %s introuvable", id)
	}
	if !CanTransition(t.Status, to) {
		return Ticket{}, fmt.Errorf("tickets: impossible de passer de « %s » à « %s »", t.Status.Label(), to.Label())
	}
	t.Status = to
	t.PausedStage, t.ResumeAt, t.PausedFeedback = "", time.Time{}, ""
	if err := m.Store.Update(ctx, t); err != nil {
		return Ticket{}, err
	}
	m.event(ctx, id, Event{Kind: EventStatus, Author: AuthorUser, Text: label})
	return t, nil
}

// analyze mène l'analyse à son tour dans la file partagée, et consigne
// chaque étape de l'agent dans le fil.
func (m *Manager) analyze(t Ticket, req AnalysisRequest) {
	ctx := logging.WithTicket(context.Background(), t.ID)
	analyst := m.agents(t).Analyst
	if analyst == nil {
		m.fail(ctx, t, "Aucun agent d'analyse pour « "+t.Agent.Label()+" » sur cette instance.", "")
		return
	}
	// Claude Code ne passe pas par les modèles locaux : pas de bascule
	// vers le profil code (Devstral) pour ses tickets.
	if m.Gate != nil && t.Agent != AgentClaude {
		release, err := m.Gate.AcquireFair(ctx, gate.Code, tenancy.Local)
		if err != nil {
			m.fail(ctx, t, "Modèle de code indisponible : "+err.Error(), "")
			return
		}
		defer release()
	}
	plan, err := analyst.Analyze(ctx, req, func(s AgentStep) {
		m.event(ctx, t.ID, Event{Kind: EventStep, Author: AuthorAgent, Text: s.Summary, Detail: clip(s.Detail, m.detailChars())})
	})
	if le, ok := usagelimit.As(err); ok {
		m.pauseForLimit(ctx, t, Analyzing, "", le)
		return
	}
	if err != nil {
		t.Status = Failed
		uerr := m.Store.Update(ctx, t)
		if uerr != nil {
			m.logErr(ctx, t.ID, "tickets: échec de l'analyse non enregistré", uerr)
		}
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "L'analyse a échoué : " + err.Error()})
		if uerr == nil {
			m.notify(t)
		}
		return
	}
	t.Status, t.Plan = PlanReady, plan
	if err := m.Store.Update(ctx, t); err != nil {
		m.logErr(ctx, t.ID, "tickets: plan non enregistré", err)
		return
	}
	if !m.Autopilot {
		m.event(ctx, t.ID, Event{Kind: EventPlan, Author: AuthorAgent, Text: "Plan proposé — à valider"})
		m.notify(t)
		return
	}
	m.event(ctx, t.ID, Event{Kind: EventPlan, Author: AuthorAgent, Text: "Plan proposé"})
	if err := m.approvePlan(ctx, t.ID, "Plan validé automatiquement (pilote automatique)"); err != nil {
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Pilote automatique : développement non lancé — " + err.Error()})
	}
}

// develop mène le développement à son tour dans la file partagée : copie
// de travail, agent, puis vérification finale refaite par Jarvis (le
// modèle ne se juge pas lui-même). Une vérification en échec relance
// l'agent avec le rapport, dans la limite de MaxAttempts.
func (m *Manager) develop(t Ticket, feedback string) {
	ctx := logging.WithTicket(context.Background(), t.ID)
	set := m.agents(t)
	if m.Gate != nil && t.Agent != AgentClaude {
		release, err := m.Gate.AcquireFair(ctx, gate.Code, tenancy.Local)
		if err != nil {
			m.fail(ctx, t, "Modèle de code indisponible : "+err.Error(), "")
			return
		}
		defer release()
	}
	dir, err := m.Workspace.Prepare(ctx, t.ID)
	if err != nil {
		m.fail(ctx, t, "Copie de travail impossible : "+err.Error(), "")
		return
	}
	t.Branch = "ticket/" + t.ID
	if err := m.Store.Update(ctx, t); err != nil {
		m.logErr(ctx, t.ID, "tickets: branche non enregistrée", err)
	}
	// Rien ne reste non commité : un travail interrompu (arrêt brutal
	// compris) est enregistré sur la branche du ticket, puis main est
	// intégré tout de suite — au déploiement, ce serait un conflit sans
	// personne pour le résoudre.
	m.saveWork(ctx, t, dir)
	stop := func(msg, report string) {
		m.saveWork(ctx, t, dir)
		m.fail(ctx, t, msg, report)
	}
	pause := func(feedback string, le *usagelimit.Error) {
		m.saveWork(ctx, t, dir)
		m.pauseForLimit(ctx, t, Developing, feedback, le)
	}
	conflicts, err := m.Workspace.MergeBase(ctx, dir)
	if err != nil {
		m.fail(ctx, t, "Intégration de main impossible : "+err.Error(), "")
		return
	}
	if len(conflicts) > 0 {
		files := strings.Join(conflicts, ", ")
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "main intégré, conflits à résoudre : " + files})
		feedback = strings.TrimSpace("main a avancé depuis ton travail précédent et vient d'être intégré dans cette copie, avec des conflits dans : " + files + ". Commence par les résoudre : garde les deux apports, supprime tous les marqueurs (<<<<<<<, =======, >>>>>>>) ; les fichiers _templ.go se régénèrent depuis les .templ.\n\n" + feedback)
	}

	attempts := m.MaxAttempts
	if attempts <= 0 {
		attempts = 2
	}
	maxReviews := m.MaxReviewRounds
	if maxReviews <= 0 {
		maxReviews = 2
	}
	var report string
	failure := fmt.Sprintf("La vérification finale échoue encore après %d tentatives.", attempts)
	previous := previousAttempts(t.Events)
	// Les allers-retours avec le relecteur ne consomment pas les
	// tentatives de vérification : chacun en ajoute une.
	reviews := 0
	for attempt := 1; attempt <= attempts+reviews; attempt++ {
		n := previous + attempt
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: fmt.Sprintf("Tentative %d", n)})
		summary, err := set.Developer.Develop(ctx, DevRequest{
			Title: t.Title, Need: t.Need, Acceptance: t.Acceptance, Plan: t.Plan, Feedback: feedback, Dir: dir, Attempt: n,
		}, func(s AgentStep) {
			m.event(ctx, t.ID, Event{Kind: EventStep, Author: AuthorAgent, Text: s.Summary, Detail: clip(s.Detail, m.detailChars())})
		})
		if le, ok := usagelimit.As(err); ok {
			pause(feedback, le)
			return
		}
		if err != nil {
			stop("Le développement a échoué : "+err.Error(), "")
			return
		}

		// Aucun fichier modifié : inutile de lancer la vérification complète
		// (vu en réel : une minute perdue avant de le constater). L'agent est
		// relancé avec une consigne — vu en réel, l'échec immédiat laissait
		// la seconde tentative inutilisée.
		if changes, err := m.Workspace.Diff(ctx, dir); err == nil && strings.TrimSpace(changes) == "" {
			failure = fmt.Sprintf("L'agent n'a modifié aucun fichier en %d tentatives : aucune modification à vérifier.", attempts)
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Aucun fichier modifié"})
			feedback = "Ta tentative précédente n'a modifié aucun fichier. Lis le fichier concerné avec read_file, puis modifie-le avec edit_file (old : quelques lignes copiées depuis read_file, sans les numéros de ligne ; new : leur nouvelle version). N'appelle finish qu'après une modification réussie (« Modifié : ... »)."
			continue
		}

		var ok bool
		report, ok = m.verify(ctx, dir)
		if !ok {
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Vérification finale en échec", Detail: clip(report, m.detailChars())})
			feedback = "La vérification finale (gofmt, go vet, go build, go test ./...) a échoué :\n" + report
			failure = fmt.Sprintf("La vérification finale échoue encore après %d tentatives.", attempts)
			continue
		}
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Vérification finale réussie", Detail: clip(report, m.detailChars())})

		diff, err := m.Workspace.Diff(ctx, dir)
		if err != nil {
			stop("Diff impossible : "+err.Error(), report)
			return
		}
		if strings.TrimSpace(diff) == "" {
			m.fail(ctx, t, "L'agent n'a apporté aucune modification.", report)
			return
		}
		// Audit SEC-04 : la liste des fichiers, au format stable, et non
		// les en-têtes du diff (préfixes changés par diff.noprefix,
		// diff.mnemonicPrefix…). Sans elle, refus par défaut.
		paths, err := m.Workspace.ChangedPaths(ctx, dir)
		if err != nil {
			stop("Liste des fichiers modifiés impossible : "+err.Error(), report)
			return
		}
		// Ticket « Sécu deploy-export-lien-symbolique-hors-commi » : un lien
		// versionné ferait compiler du code hors du commit relu — jamais
		// déployé. Le diff de la boucle n'est pas coupé : tous y sont.
		if links := SymlinkFiles(diff); len(links) > 0 {
			names := strings.Join(links, ", ")
			failure = fmt.Sprintf("Un lien symbolique reste versionné après %d tentatives (%s) : Jarvis n'en déploie jamais.", attempts, names)
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Lien symbolique versionné : " + names})
			feedback = "Ton diff ajoute ou modifie au moins un lien symbolique (" + names + "). Jarvis n'en déploie jamais : un lien peut faire compiler du code hors du commit relu. Remplace chaque lien par un vrai fichier, ou supprime-le, relance les tests, puis appelle finish."
			continue
		}
		// Ticket « Sécu deploy-cgo-include-hors-commit » : un préambule cgo
		// peut faire compiler du C hors du commit relu.
		if files := CgoFiles(diff); len(files) > 0 {
			names := strings.Join(files, ", ")
			failure = fmt.Sprintf("Du code cgo ou un source non Go reste dans le diff après %d tentatives (%s) : Jarvis n'en déploie jamais.", attempts, names)
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "cgo ou source non Go : " + names})
			feedback = "Ton diff ajoute du cgo (import \"C\", directive #cgo) ou un source non Go (" + names + "). Le projet n'utilise pas cgo et Jarvis compile avec CGO_ENABLED=0 : écris ce code en Go pur, relance les tests, puis appelle finish."
			continue
		}
		if hasConflictMarkers(diff) {
			failure = fmt.Sprintf("Des marqueurs de conflit restent dans les fichiers après %d tentatives.", attempts)
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Marqueurs de conflit non résolus"})
			feedback = "Des marqueurs de conflit git (<<<<<<<, =======, >>>>>>>) restent dans des fichiers modifiés. Cherche-les, garde les deux apports et supprime les marqueurs."
			continue
		}
		if untestedGoChange(diff) {
			failure = fmt.Sprintf("Le code Go modifié n'a toujours aucun test après %d tentatives (TDD strict).", attempts)
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Code Go modifié sans aucun test"})
			feedback = "Tu as modifié du code Go sans ajouter ni modifier aucun fichier _test.go. Le projet est en TDD strict : écris les tests qui couvrent ta modification."
			continue
		}
		if set.Reviewer != nil {
			res, sendBack, limit := m.review(ctx, set.Reviewer, t, dir, diff, paths, reviews, maxReviews)
			if limit != nil {
				pause("Ta tentative précédente a été interrompue pendant la relecture par la limite d'usage de Claude : ton travail est intact dans cette copie de travail. Vérifie-le, termine si besoin, relance les tests.", limit)
				return
			}
			if sendBack {
				reviews++
				feedback = "La relecture de ton diff demande des changements :\n" + FormatReview(res) + "\nCorrige ces points (read_file puis edit_file), relance les tests, puis appelle finish."
				continue
			}
			t.Review = &res
		}
		if err := m.Workspace.Commit(ctx, dir, fmt.Sprintf("Ticket %s : %s\n\n%s", t.ID, t.Title, summary)); err != nil {
			m.fail(ctx, t, "Commit impossible : "+err.Error(), report)
			return
		}
		// Sensibles en tête, générés à la fin, puis coupure ; la liste
		// complète des fichiers est gardée à part (ticket « Sécu
		// fichiers-sensibles-masques-par-diff-tronque »).
		t.Diff, t.ChangedFiles, t.Report = clip(OrderForReview(diff), MaxStoredDiff), paths, report
		if m.Autopilot {
			if why, detail := m.cannotDeploy(t); why != "" {
				m.fail(ctx, t, why, detail)
				return
			}
		}
		t.Status = Review
		if err := m.Store.Update(ctx, t); err != nil {
			m.logErr(ctx, t.ID, "tickets: passage en revue non enregistré", err)
			return
		}
		m.event(ctx, t.ID, Event{Kind: EventPlan, Author: AuthorAgent, Text: summaryPrefix + summary})
		mods, cfg, attrs := ModulePaths(paths), AgentConfigPaths(paths), GitAttributesPaths(paths)
		switch {
		case len(mods) > 0 && m.Autopilot:
			// Audit SEC-04 : une dépendance n'entre jamais dans main sans
			// regard humain, même en pilote automatique.
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Diff prêt, vérifié et relu, mais il modifie " + strings.Join(mods, ", ") + " (dépendances) — il attend ta validation pour être mis en service (audit SEC-04). " + vulnReminder(t.Branch)})
			m.notify(t)
		case len(mods) > 0:
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Ce diff modifie " + strings.Join(mods, ", ") + " (dépendances). " + vulnReminder(t.Branch)})
			m.notify(t)
		case len(cfg) > 0:
			// Ticket « Sécu sandbox-claude-project-settings-copie » : des
			// réglages que chaque session de Claude chargerait — jamais
			// déployés seuls, pilote automatique ou non.
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Ce diff modifie " + strings.Join(cfg, ", ") + " (réglages de Claude Code, chargés par ses sessions) — il attend ta validation pour être mis en service."})
			m.notify(t)
		case len(attrs) > 0:
			// Ticket « Sécu relecture-diff-masque-par-gitattributes » : des
			// attributs git changent ce que montrent les diffs et ce que git
			// extrait — jamais déployés seuls, pilote automatique ou non.
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Ce diff modifie " + strings.Join(attrs, ", ") + " (attributs git : ils changent ce que montrent les diffs et ce que git extrait) — il attend ta validation pour être mis en service."})
			m.notify(t)
		case m.Autopilot && t.Review != nil && t.Review.Incomplete():
			// Ticket « Sécu relecture-auto-diff-tronque-fichiers-sen » : le
			// relecteur n'a pas tout vu — jamais déployé seul.
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: incompleteReviewText(*t.Review)})
			m.notify(t)
		case m.unattended():
			m.autoDeploy(ctx, t)
		case m.Autopilot:
			m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Diff prêt, vérifié et relu — il attend ta validation pour être mis en service : " + m.DeployHold})
			m.notify(t)
		default:
			m.notify(t)
		}
		return
	}
	stop(failure, report)
}

// vulnReminder : la vérification des dépendances à faire avant de valider
// un diff qui modifie go.mod (audit SEC-15). Elle n'est pas lancée par
// Jarvis : la copie d'un ticket se vérifie sans réseau (GOPROXY=off).
func vulnReminder(branch string) string {
	where := ""
	if branch != "" {
		where = " sur la branche " + branch
	}
	return "Avant de valider, lance `make vuln`" + where + " (vulnérabilités connues, audit SEC-15)."
}

// saveWork commite le travail en cours d'un ticket sur sa branche, sans le
// déclarer vérifié (sans effet s'il n'y a rien de nouveau).
func (m *Manager) saveWork(ctx context.Context, t Ticket, dir string) {
	if err := m.Workspace.Commit(ctx, dir, fmt.Sprintf("WIP ticket %s : %s\n\nTravail interrompu, non vérifié.", t.ID, t.Title)); err != nil {
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Travail en cours non commité : " + err.Error()})
	}
}

// hasConflictMarkers : le diff ajoute des marqueurs de conflit git.
func hasConflictMarkers(diff string) bool {
	return strings.Contains("\n"+diff, "\n+<<<<<<< ") || strings.Contains("\n"+diff, "\n+>>>>>>> ")
}

// cannotDeploy : pourquoi le pilote automatique ne peut pas mettre ce diff
// en service ("" : il peut), et le détail à redonner au développeur.
func (m *Manager) cannotDeploy(t Ticket) (why, detail string) {
	switch {
	case t.Review == nil:
		return "Non déployé : aucune relecture n'a eu lieu", ""
	case !t.Review.Approved:
		return "Non déployé : la relecture n'a pas accepté le travail", FormatReview(*t.Review)
	case m.Deployer == nil:
		return "Non déployé : le déploiement n'est pas configuré", ""
	}
	return "", ""
}

// autoDeploy : pilote automatique, le diff vérifié et relu part en service.
func (m *Manager) autoDeploy(ctx context.Context, t Ticket) {
	// Défense en profondeur (ticket « Sécu relecture-auto-diff-tronque-
	// fichiers-sen ») : une relecture qui n'a pas tout vu ne suffit pas.
	if t.Review == nil || t.Review.Incomplete() {
		m.holdForApproval(ctx, t.ID, "Non mis en service automatiquement : la relecture n'a pas vu tout le diff — valide-le pour le déployer.")
		return
	}
	if err := m.startDeployment(ctx, t.ID, "Déploiement automatique : vérification et relecture réussies (pilote automatique)", false); err != nil {
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Pilote automatique : déploiement non lancé — " + err.Error()})
	}
}

// incompleteReviewText : pourquoi un diff approuvé attend l'utilisateur
// alors que la relecture n'a pas tout vu.
func incompleteReviewText(r ReviewResult) string {
	var b strings.Builder
	b.WriteString("Diff prêt, vérifié et relu, mais le relecteur n'en a vu qu'une partie")
	if r.DiffClipped {
		fmt.Fprintf(&b, " (coupé à %d caractères)", MaxReviewDiff)
	}
	if len(r.Unseen) > 0 {
		b.WriteString(" ; fichiers non relus en entier : " + strings.Join(r.Unseen, ", "))
	}
	b.WriteString(" — il attend ta validation pour être mis en service.")
	return b.String()
}

// review fait relire le diff vérifié (jalon 36). sendBack : le relecteur
// demande des changements et il reste des allers-retours. Une relecture
// impossible ne bloque jamais : le diff va à la revue humaine avec la
// raison — sauf la limite d'usage de Claude (limit), qui met le ticket en
// pause.
//
// Le relecteur reçoit le diff de ReviewDiff (sensibles en tête, coupé) et
// la liste complète des fichiers ; le verdict note ce qu'il n'a pas vu en
// entier (ticket « Sécu relecture-auto-diff-tronque-fichiers-sen »).
func (m *Manager) review(ctx context.Context, reviewer Reviewer, t Ticket, dir, diff string, paths []string, done, max int) (res ReviewResult, sendBack bool, limit *usagelimit.Error) {
	m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Relecture du diff"})
	// Ticket « Sécu relecture-auto-exclusion-templ-go-par-so » : seuls les
	// _templ.go prouvés identiques à templ generate quittent le diff, et le
	// relecteur en reçoit la liste.
	generated := m.generatedFiles(ctx, dir, paths)
	given, clipped, unseen := ReviewDiff(diff, paths, generated)
	if len(generated) > 0 {
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Relecture sans les fichiers générés par templ (identiques à templ generate) : " + strings.Join(generated, ", ")})
	}
	if clipped {
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: fmt.Sprintf("Relecture d'un diff tronqué (%d caractères) : il ne pourra pas partir en service sans ta validation", MaxReviewDiff)})
	}
	res, err := reviewer.Review(ctx, ReviewRequest{
		Title: t.Title, Need: t.Need, Acceptance: t.Acceptance, Plan: t.Plan, Diff: given, Dir: dir,
		ChangedFiles: paths, SensitiveFiles: sensitiveOf(OrderForReview(diff), paths), DiffClipped: clipped,
		GeneratedFiles: generated,
	}, func(s AgentStep) {
		m.event(ctx, t.ID, Event{Kind: EventStep, Author: AuthorAgent, Text: "Relecture : " + s.Summary, Detail: clip(s.Detail, m.detailChars())})
	})
	if le, ok := usagelimit.As(err); ok {
		return ReviewResult{}, false, le
	}
	if err != nil {
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Relecture impossible : " + err.Error()})
		return ReviewResult{Summary: "Relecture impossible : " + err.Error(), Rounds: done + 1}, false, nil
	}
	res.Rounds = done + 1
	res.DiffClipped = res.DiffClipped || clipped
	res.Unseen = unseen
	switch {
	case res.Approved:
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Relecture : acceptable", Detail: FormatReview(res)})
	case done < max:
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Relecture : à reprendre", Detail: FormatReview(res)})
		return res, true, nil
	default:
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: fmt.Sprintf("Relecture : points restants après %d allers-retours — à ta décision", max), Detail: FormatReview(res)})
	}
	return res, false, nil
}

// withoutGenerated : le diff sans les fichiers générés — vu en réel, ils
// noyaient le vrai changement dans ce que lisait le relecteur. Seules les
// sections « diff --git a/P b/P » dont P est dans generated (prouvé par
// TemplFreshness) et reste un candidat (IsTemplGeneratedPath : ni dossier,
// ni sensible) sont retirées — ticket « Sécu relecture-auto-exclusion-
// templ-go-par-so » : avant, la simple présence de « _templ.go » dans
// l'en-tête suffisait.
func withoutGenerated(diff string, generated []string) string {
	if len(generated) == 0 {
		return diff
	}
	proven := func(p string) bool { return slices.Contains(generated, p) && IsTemplGeneratedPath(p) }
	var b strings.Builder
	skip := false
	for _, line := range strings.SplitAfter(diff, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			skip = isGeneratedHeader(strings.TrimSuffix(line, "\n"), proven)
		}
		if !skip {
			b.WriteString(line)
		}
	}
	return b.String()
}

// FormatReview : le verdict en texte (fil du ticket, consigne du
// développeur).
func FormatReview(r ReviewResult) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(r.Summary))
	for _, i := range r.Issues {
		fmt.Fprintf(&b, "\n- [%s] %s", i.Severity, i.File)
		if i.Line > 0 {
			fmt.Fprintf(&b, ":%d", i.Line)
		}
		b.WriteString(" : " + i.Message)
	}
	return strings.TrimSpace(b.String())
}

// untestedGoChange : le diff ajoute ou modifie du code Go sans toucher
// aucun fichier de test. Vu en réel : l'agent a annoncé des tests qu'il
// n'avait pas écrits.
func untestedGoChange(diff string) bool {
	code := false
	for _, line := range strings.Split(diff, "\n") {
		path, ok := strings.CutPrefix(line, "+++ b/")
		if !ok {
			continue
		}
		if strings.HasSuffix(path, "_test.go") {
			return false
		}
		// Les _templ.go sont régénérés depuis les .templ : pas du code écrit.
		code = code || (strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_templ.go"))
	}
	return code
}

// verify : vérifications (templ, gofmt, vet, build) puis toute la suite
// de tests unitaires.
// previousAttempts compte les tentatives de développement déjà menées
// sur ce ticket (relances comprises).
func previousAttempts(events []Event) int {
	n := 0
	for _, e := range events {
		if e.Kind == EventStatus && strings.HasPrefix(e.Text, "Tentative ") {
			n++
		}
	}
	return n
}

func (m *Manager) verify(ctx context.Context, dir string) (string, bool) {
	checks, ok := m.Verifier.Checks(ctx, dir)
	if !ok {
		return checks, false
	}
	tests, ok := m.Verifier.Tests(ctx, dir, "./...")
	return checks + "\n" + tests, ok
}

func (m *Manager) fail(ctx context.Context, t Ticket, msg, report string) {
	t.Status = Failed
	if report != "" {
		t.Report = report
	}
	if err := m.Store.Update(ctx, t); err != nil {
		m.logErr(ctx, t.ID, "tickets: échec non enregistré", err)
		m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: msg, Detail: clip(report, m.detailChars())})
		return
	}
	m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: msg, Detail: clip(report, m.detailChars())})
	m.notify(t)
}

// notify appelle OnStatus (sans effet s'il est nil ; une panique est
// contenue : une notification ne casse jamais le cycle d'un ticket).
func (m *Manager) notify(t Ticket) {
	if m.OnStatus == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			m.log().ErrorContext(logging.WithTicket(context.Background(), t.ID), "tickets: notification en panique", "panic", fmt.Sprint(r))
		}
	}()
	m.OnStatus(t)
}

func (m *Manager) event(ctx context.Context, id string, e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if err := m.Store.AppendEvent(ctx, id, e); err != nil {
		m.logErr(ctx, id, "tickets: événement non enregistré", err)
	}
}

func (m *Manager) detailChars() int {
	if m.DetailChars > 0 {
		return m.DetailChars
	}
	return 4000
}

// feedbackSinceLastPlan : les commentaires de l'utilisateur écrits depuis
// le dernier plan proposé.
func feedbackSinceLastPlan(events []Event) string {
	start := 0
	for i, e := range events {
		if e.Kind == EventPlan {
			start = i + 1
		}
	}
	var parts []string
	for _, e := range events[start:] {
		if e.Kind == EventComment {
			parts = append(parts, "- "+e.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "\n…"
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("tickets: generate id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// MultiReviewer enchaîne des relectures (code, puis visuelle — jalon 38)
// en un seul verdict : accepté si toutes acceptent ; remarques, captures et
// résumés réunis.
//
// La première relecture (celle du code, toujours en tête — wire_tickets)
// est obligatoire : si elle échoue, l'erreur remonte, et Manager.review
// donne « Relecture impossible » (non accepté : revue humaine, jamais de
// déploiement automatique — Sécu relecture-multireviewer-echec-vaut-accep).
// Ne jamais placer un relecteur complémentaire en tête. Une relecture
// complémentaire impossible (la visuelle : Chrome absent…) est notée dans
// le résumé sans peser sur le verdict. Un MultiReviewer vide n'accepte rien.
//
// Dès qu'une relecture refuse ou échoue, les suivantes ne tournent pas :
// la relecture visuelle lance le binaire du ticket, et du code que la
// relecture du code n'a pas validé n'est jamais exécuté (Sécu
// relecture-visuelle-env-hote-code-non-rel).
type MultiReviewer []Reviewer

func (mr MultiReviewer) Review(ctx context.Context, req ReviewRequest, onStep func(AgentStep)) (ReviewResult, error) {
	if len(mr) == 0 {
		return ReviewResult{}, errors.New("tickets: aucun relecteur configuré")
	}
	out := ReviewResult{Approved: true}
	var summaries []string
	for i, r := range mr {
		res, err := r.Review(ctx, req, onStep)
		if _, ok := usagelimit.As(err); ok {
			// La limite d'usage met le ticket en pause : ne pas l'avaler.
			return ReviewResult{}, err
		}
		if err != nil && i == 0 {
			// Sans relecture du code, rien n'est accepté.
			return ReviewResult{}, err
		}
		if err == nil {
			out.merge(res, &summaries)
		} else {
			summaries = append(summaries, "Relecture impossible : "+err.Error())
		}
		if (err != nil || !res.Approved) && i < len(mr)-1 {
			summaries = append(summaries, "Relectures suivantes non lancées (la relecture précédente n'a pas validé le diff).")
			break
		}
	}
	out.Summary = strings.Join(summaries, " ")
	return out, nil
}

// merge ajoute res au verdict réuni de MultiReviewer.
func (out *ReviewResult) merge(res ReviewResult, summaries *[]string) {
	out.Approved = out.Approved && res.Approved
	out.Issues = append(out.Issues, res.Issues...)
	out.Captures = append(out.Captures, res.Captures...)
	out.DiffClipped = out.DiffClipped || res.DiffClipped
	for _, u := range res.Unseen {
		if !slices.Contains(out.Unseen, u) {
			out.Unseen = append(out.Unseen, u)
		}
	}
	if s := strings.TrimSpace(res.Summary); s != "" {
		*summaries = append(*summaries, s)
	}
}
