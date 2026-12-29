package assistant

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Request : une réponse à préparer — les consignes, la conversation et les
// outils offerts au modèle.
type Request struct {
	System string
	Prompt string
	Tools  []mcp.Tool
}

// Reply : la réponse du modèle.
type Reply struct {
	Text    string
	CostUSD float64
	Turns   int
}

// Runner fait répondre le modèle (Claude Code en production, une fake dans
// les tests), en lui laissant appeler les outils autant qu'il le faut.
type Runner interface {
	Run(ctx context.Context, req Request) (Reply, error)
}

// DefaultTimeout : durée maximale d'une réponse.
const DefaultTimeout = 10 * time.Minute

// Service : les conversations avec l'assistant.
type Service struct {
	Store  Store
	Runner Runner
	Tools  *Toolbox
	// Instructions : les consignes en vigueur (nil : DefaultInstructions) —
	// relues à chaque réponse.
	Instructions func() string
	// Timeout : durée maximale d'une réponse (0 : DefaultTimeout).
	Timeout time.Duration
	Now     func() time.Time
	Log     func(format string, args ...any)
	// DefaultScope : la portée quand le contexte n'en porte pas (choix de
	// câblage, comme pour les autres services).
	DefaultScope tenancy.Scope
	// Settings : les réglages par user et par environnement (nil : toujours
	// ModeImmediate).
	Settings SettingsStore
	// Validation : un changeset est configuré, donc le mode validation est
	// possible. Sans lui, rien ne peut attendre : ModeImmediate seulement.
	Validation bool
	// Models : les modèles proposés à l'utilisateur (vide : Runner seul,
	// sans choix). DefaultModel : celui d'un user qui n'a rien choisi.
	Models       []ModelOption
	DefaultModel string
	// Projects, s'il est donné, permet d'ouvrir une conversation dans un
	// projet (consignes du projet, recherches limitées au projet).
	Projects *projects.Service

	wg sync.WaitGroup
}

// ModelOptions : les modèles proposés (vide : pas de choix).
func (s *Service) ModelOptions() []ModelOption { return s.Models }

// ModelChoice : le modèle en vigueur pour la portée du contexte.
func (s *Service) ModelChoice(ctx context.Context) (ModelOption, error) {
	return s.modelFor(ctx, s.scope(ctx))
}

// modelFor : le modèle choisi par le user, sinon celui par défaut. Un
// réglage illisible, ou un modèle qui n'est plus proposé, retombe sur le
// défaut — jamais bloquant : le modèle utilisé est gardé avec la réponse.
// Sans Models, l'ancien Runner seul, sans libellé.
func (s *Service) modelFor(ctx context.Context, scope tenancy.Scope) (ModelOption, error) {
	if len(s.Models) == 0 {
		if s.Runner == nil {
			return ModelOption{}, errors.New("assistant: aucun modèle configuré")
		}
		return ModelOption{Runner: s.Runner}, nil
	}
	wanted := ""
	if s.Settings != nil {
		v, ok, err := s.Settings.For(scope).Get(ctx)
		if err != nil {
			s.logf("assistant: réglage illisible (%v) : modèle par défaut", err)
		} else if ok {
			wanted = v.Model
		}
	}
	opt, _ := PickModel(s.Models, wanted, s.DefaultModel)
	if opt.Runner == nil {
		return ModelOption{}, fmt.Errorf("assistant: modèle %s sans moteur", opt.ID)
	}
	return opt, nil
}

// SetModel enregistre le modèle choisi pour la portée du contexte, sans
// toucher au mode.
func (s *Service) SetModel(ctx context.Context, id string) error {
	known := false
	for _, o := range s.Models {
		known = known || o.ID == id
	}
	if !known {
		return fmt.Errorf("%w : %q", ErrUnknownModel, id)
	}
	if s.Settings == nil {
		return errors.New("assistant: réglages indisponibles")
	}
	return s.updateSettings(ctx, func(v *Settings) { v.Model = id })
}

// updateSettings relit le réglage puis le réécrit : Set remplace tout le
// document, un réglage ne doit pas effacer l'autre.
func (s *Service) updateSettings(ctx context.Context, change func(*Settings)) error {
	store := s.Settings.For(s.scope(ctx))
	v, _, err := store.Get(ctx)
	if err != nil {
		return err
	}
	change(&v)
	v.UpdatedAt = s.now()
	return store.Set(ctx, v)
}

// Mode : le réglage de l'assistant pour la portée du contexte
// (ModeImmediate si rien n'est réglé, ou si la validation est
// indisponible).
func (s *Service) Mode(ctx context.Context) (Mode, error) {
	return s.modeFor(ctx, s.scope(ctx))
}

func (s *Service) modeFor(ctx context.Context, scope tenancy.Scope) (Mode, error) {
	if !s.Validation || s.Settings == nil {
		return ModeImmediate, nil
	}
	v, ok, err := s.Settings.For(scope).Get(ctx)
	if err != nil {
		return ModeImmediate, err
	}
	if !ok || !v.Mode.Valid() {
		return ModeImmediate, nil
	}
	return v.Mode, nil
}

// SetMode enregistre le réglage pour la portée du contexte.
func (s *Service) SetMode(ctx context.Context, m Mode) error {
	if !m.Valid() {
		return fmt.Errorf("assistant: mode inconnu %q", m)
	}
	if m == ModeValidate && !s.Validation {
		return ErrValidationUnavailable
	}
	if s.Settings == nil {
		if m == ModeImmediate {
			return nil
		}
		return ErrValidationUnavailable
	}
	return s.updateSettings(ctx, func(v *Settings) { v.Mode = m })
}

// holds : les actions de cette réponse attendent-elles une validation ? Un
// réglage illisible retient, par prudence : ne pas appliquer en silence ce
// que l'utilisateur a peut-être demandé de valider.
func (s *Service) holds(ctx context.Context, scope tenancy.Scope) bool {
	m, err := s.modeFor(ctx, scope)
	if err != nil {
		s.logf("assistant: réglage illisible (%v) : les actions attendront une validation", err)
		return s.Validation
	}
	return m == ModeValidate
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return DefaultTimeout
}

// BusyLimit : au-delà, une réponse « en cours » est tenue pour abandonnée
// (cf. Conversation.Active).
func (s *Service) BusyLimit() time.Duration { return s.timeout() + time.Minute }

func (s *Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

func (s *Service) scope(ctx context.Context) tenancy.Scope {
	if scope, ok := tenancy.FromContext(ctx); ok {
		return scope
	}
	return s.DefaultScope
}

func (s *Service) db(ctx context.Context) Store { return s.Store.For(s.scope(ctx)) }

func (s *Service) Get(ctx context.Context, id string) (Conversation, bool, error) {
	return s.db(ctx).Get(ctx, id)
}

func (s *Service) List(ctx context.Context) ([]Conversation, error) { return s.db(ctx).List(ctx) }

func (s *Service) Delete(ctx context.Context, id string) error { return s.db(ctx).Delete(ctx, id) }

// MaxQuestion : longueur maximale d'une question.
const MaxQuestion = 20000

func cleanQuestion(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("la question est vide")
	}
	if len([]rune(text)) > MaxQuestion {
		return "", fmt.Errorf("la question dépasse %d caractères", MaxQuestion)
	}
	return text, nil
}

func newID() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("assistant: identifiant : %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// titleOf : la première ligne d'un texte, raccourcie.
func titleOf(text string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return clip(strings.TrimSpace(first), 70)
}

// Start ouvre une conversation sur une première question.
func (s *Service) Start(ctx context.Context, text string) (Conversation, error) {
	return s.StartInProject(ctx, "", text)
}

// StartInProject ouvre une conversation dans le projet projectID ("" :
// aucun). Un projet introuvable dans la portée du contexte est refusé
// (projects.ErrNotFound), sans conversation créée.
func (s *Service) StartInProject(ctx context.Context, projectID, text string) (Conversation, error) {
	text, err := cleanQuestion(text)
	if err != nil {
		return Conversation{}, err
	}
	if projectID != "" {
		if s.Projects == nil {
			return Conversation{}, errors.New("assistant: les projets ne sont pas disponibles")
		}
		pctx := tenancy.WithScope(ctx, s.scope(ctx))
		if _, ok, err := s.Projects.DB(pctx).GetProject(pctx, projectID); err != nil {
			return Conversation{}, err
		} else if !ok {
			return Conversation{}, fmt.Errorf("%w : projet %s", projects.ErrNotFound, projectID)
		}
	}
	id, err := newID()
	if err != nil {
		return Conversation{}, err
	}
	now := s.now()
	c := Conversation{ID: id, Title: titleOf(text), ProjectID: projectID, CreatedAt: now, UpdatedAt: now}
	if err := s.db(ctx).Create(ctx, c); err != nil {
		return Conversation{}, err
	}
	if err := s.Ask(ctx, c.ID, text); err != nil {
		return Conversation{}, err
	}
	return c, nil
}

// Ask enregistre une question et prépare la réponse en arrière-plan.
// ErrBusy si une réponse est déjà en préparation dans cette conversation.
func (s *Service) Ask(ctx context.Context, id, text string) error {
	text, err := cleanQuestion(text)
	if err != nil {
		return err
	}
	if s.Runner == nil && len(s.Models) == 0 {
		return errors.New("assistant: aucun modèle configuré")
	}
	scope := s.scope(ctx)
	now := s.now()
	if err := s.Store.For(scope).Begin(ctx, id, Message{Role: RoleUser, Text: text, At: now}, now.Add(-s.BusyLimit())); err != nil {
		return err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.answer(scope, id)
	}()
	return nil
}

// StartFor ouvre une conversation vide dans la portée donnée, liée à une
// consigne planifiée (scheduleID).
func (s *Service) StartFor(ctx context.Context, scope tenancy.Scope, title, scheduleID string) (Conversation, error) {
	id, err := newID()
	if err != nil {
		return Conversation{}, err
	}
	now := s.now()
	c := Conversation{ID: id, Title: titleOf(title), ScheduleID: scheduleID, CreatedAt: now, UpdatedAt: now}
	if err := s.Store.For(scope).Create(ctx, c); err != nil {
		return Conversation{}, err
	}
	return c, nil
}

// AskAndWait pose une question dans la portée donnée et attend la réponse
// (le planificateur des consignes). La réponse est enregistrée dans la
// conversation comme pour Ask ; l'erreur du modèle est aussi rendue —
// *DeferredError si l'exécution est à reporter. ErrBusy si une réponse est
// déjà en préparation.
func (s *Service) AskAndWait(ctx context.Context, scope tenancy.Scope, id, text string) (Message, error) {
	text, err := cleanQuestion(text)
	if err != nil {
		return Message{}, err
	}
	if s.Runner == nil && len(s.Models) == 0 {
		return Message{}, errors.New("assistant: aucun modèle configuré")
	}
	now := s.now()
	if err := s.Store.For(scope).Begin(ctx, id, Message{Role: RoleUser, Text: text, At: now}, now.Add(-s.BusyLimit())); err != nil {
		return Message{}, err
	}
	return s.answer(scope, id)
}

// Wait attend la fin des réponses en préparation (tests, arrêt).
func (s *Service) Wait() { s.wg.Wait() }

// answer prépare la réponse : les outils agissent avec la portée de celui
// qui a posé la question — sa session comprise, donc ses actions sont
// journalisées et passent par son changeset comme s'il les avait faites.
// Elle rend le message enregistré, et l'erreur s'il n'y a pas de réponse.
func (s *Service) answer(scope tenancy.Scope, id string) (Message, error) {
	base := tenancy.WithScope(context.Background(), scope)
	store := s.Store.For(scope)
	system := DefaultInstructions
	if s.Instructions != nil {
		system = s.Instructions()
	}
	system = Instructions(system, s.now())

	// L'origine des modifications de cette réponse : l'assistant, cette
	// réponse, et — en mode validation — à valider explicitement.
	replyID, idErr := newID()
	if idErr != nil {
		s.logf("assistant: %v", idErr)
	}
	sctx, scancel := context.WithTimeout(base, 15*time.Second)
	hold := s.holds(sctx, scope)
	scancel()
	origin := changes.Origin{By: changes.ByAssistant, Ref: id + "/" + replyID, Hold: hold}
	mctx, mcancel := context.WithTimeout(base, 15*time.Second)
	opt, optErr := s.modelFor(mctx, scope)
	mcancel()

	// Le projet de la conversation : ses consignes, et la limite des
	// recherches.
	pctx, pcancel := context.WithTimeout(base, 15*time.Second)
	notice, ps := s.projectContext(pctx, store, id, opt.Local)
	pcancel()
	if notice != "" {
		system += "\n\n" + notice
	}
	if hold {
		system += "\n\n" + ValidationNotice
	}

	var mu sync.Mutex
	var steps []Step
	record := func(st Step) {
		mu.Lock()
		steps = append(steps, st)
		mu.Unlock()
		ctx, cancel := context.WithTimeout(base, 15*time.Second)
		defer cancel()
		if err := store.AddStep(ctx, id, st); err != nil {
			s.logf("assistant: étape de %s non enregistrée : %v", id, err)
		}
	}

	var reply Reply
	err := optErr
	if err == nil {
		reply, err = s.run(base, scope, origin, ps, store, opt.Runner, id, system, record)
	}

	mu.Lock()
	msg := Message{Role: RoleAssistant, Steps: append([]Step(nil), steps...), At: s.now(), System: system, ReplyID: replyID, Model: opt.Label}
	mu.Unlock()
	switch {
	case err != nil:
		msg.Error = err.Error()
	case strings.TrimSpace(reply.Text) == "":
		err = errors.New("le modèle n'a rien répondu")
		msg.Error = err.Error()
	default:
		msg.Text, msg.CostUSD, msg.Turns = strings.TrimSpace(reply.Text), reply.CostUSD, reply.Turns
	}
	ctx, cancel := context.WithTimeout(base, 30*time.Second)
	defer cancel()
	if ferr := store.Finish(ctx, id, msg); ferr != nil {
		s.logf("assistant: réponse de %s non enregistrée : %v", id, ferr)
	}
	return msg, err
}

// projectContext : la section « Projet » des consignes et ce que le projet
// regroupe (nil : pas de limite). Un projet supprimé depuis lève la
// limite, et le modèle en est prévenu ; une erreur de lecture aussi — elle
// ne doit pas empêcher de répondre.
func (s *Service) projectContext(ctx context.Context, store Store, id string, local bool) (string, *ProjectScope) {
	if s.Projects == nil {
		return "", nil
	}
	conv, ok, err := store.Get(ctx, id)
	if err != nil || !ok || conv.ProjectID == "" {
		return "", nil
	}
	p, ps, paths, ok, err := s.loadProject(ctx, conv.ProjectID)
	if err != nil {
		s.logf("assistant: projet %s illisible (%v) : recherches sur toute la base", conv.ProjectID, err)
		return "Le projet de cette conversation est illisible pour l'instant : tes recherches portent sur toute la base.", nil
	}
	if !ok {
		return ProjectGone, nil
	}
	max := 0
	if local {
		max = localProjectInstructions
	}
	return ProjectNotice(p, ps, paths, max), &ps
}

// run fait répondre le modèle ; une panique devient une erreur de la
// réponse, elle n'emporte pas le processus.
func (s *Service) run(base context.Context, scope tenancy.Scope, origin changes.Origin, ps *ProjectScope, store Store, runner Runner, id, system string, record func(Step)) (reply Reply, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("assistant: arrêt inattendu : %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(base, s.timeout())
	defer cancel()
	conv, ok, err := store.Get(ctx, id)
	if err != nil {
		return Reply{}, err
	}
	if !ok || len(conv.Messages) == 0 {
		return Reply{}, fmt.Errorf("%w : %s", ErrNotFound, id)
	}
	var tools []mcp.Tool
	if s.Tools != nil {
		tools = s.Tools.Tools(record)
	}
	// En production, le serveur MCP appelle les outils avec le contexte de
	// la requête HTTP du CLI, qui ne porte aucune portée : sans cette
	// enveloppe, les services retomberaient sur leur portée par défaut, pas
	// sur celle du demandeur. Elle impose aussi l'origine (l'assistant,
	// cette réponse, à valider ou non).
	for i := range tools {
		call := tools[i].Call
		tools[i].Call = func(ctx context.Context, raw json.RawMessage) (string, error) {
			ctx = changes.WithOrigin(tenancy.WithScope(ctx, scope), origin)
			if ps != nil {
				ctx = WithProject(ctx, *ps)
			}
			return call(ctx, raw)
		}
	}
	reply, err = runner.Run(ctx, Request{System: system, Prompt: Prompt(conv.Messages), Tools: tools})
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		return Reply{}, fmt.Errorf("réponse arrêtée après %s", s.timeout())
	}
	return reply, err
}
