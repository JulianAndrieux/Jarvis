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
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Request : une réponse à préparer — les consignes, la conversation et les
// outils offerts au modèle.
type Request struct {
	System string
	Prompt string
	Tools  []mcp.Tool
	// Web : les outils web intégrés du moteur (WebSearch, WebFetch de
	// Claude Code) sont offerts pour cette réponse — seulement quand
	// l'utilisateur l'a autorisé pour la question.
	Web bool
	// OnStep : le moteur y note ce que ses outils intégrés ont fait (les
	// outils de Jarvis notent eux-mêmes leurs étapes) ; nil accepté.
	OnStep func(Step)
}

// ErrWebUnavailable : le web est demandé mais le modèle en vigueur ne peut
// pas le lire (modèle local, --assistant-web=false).
var ErrWebUnavailable = errors.New("assistant: le web n'est pas disponible pour ce modèle")

// Question : une question de l'utilisateur, ses fichiers joints, et s'il
// autorise le web pour elle seule.
type Question struct {
	Text        string
	Attachments []Attachment
	Web         bool
	// ProjectID : le projet de la conversation, à son ouverture seulement
	// ("" : aucun ; ignoré pour une question suivante).
	ProjectID string
	// Model : le modèle de la conversation, à son ouverture seulement
	// ("" : le réglage du user à chaque réponse ; ignoré pour une question
	// suivante). Inconnu : ErrUnknownModel, rien n'est créé.
	Model string
}

// WebAvailable : le modèle en vigueur pour la portée du contexte peut lire
// le web (la case « autoriser le web » est proposée).
func (s *Service) WebAvailable(ctx context.Context) bool {
	opt, err := s.ModelChoice(ctx)
	return err == nil && opt.Web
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
	// Limits, si non-nil, note la pause quand Claude atteint sa limite
	// d'usage (bandeau de la page Assistant, barre latérale).
	Limits *usagelimit.Tracker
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
	// Documents : de quoi relire un document joint (nil : pas de relance
	// automatique à la fin d'un traitement). ResumeRetry : l'attente entre
	// deux essais de relance pendant qu'une réponse est en préparation (0 :
	// 30 s).
	Documents   DocumentLookup
	ResumeRetry time.Duration
	// Preferences : les préférences proposées par l'assistant puis
	// retenues par l'utilisateur (nil : aucune).
	Preferences PreferenceStore
	// OnReply, s'il est donné, est appelé quand une réponse préparée en
	// arrière-plan (question, relance automatique) est enregistrée — pour
	// prévenir l'utilisateur. Jamais pour AskAndWait (consignes planifiées :
	// le planificateur a son propre crochet).
	OnReply func(scope tenancy.Scope, convID string, msg Message)

	wg inflight
	// prefMu sérialise les « Retenir » d'un même processus (limite de
	// MaxPreferences ; deux processus ne sont pas sérialisés entre eux).
	prefMu sync.Mutex
	// waiting : les conversations à relancer quand un document joint aura
	// fini son traitement, par identifiant de document — en mémoire (un
	// redémarrage les perd ; les traitements interrompus sont de toute
	// façon marqués en échec).
	waitMu  sync.Mutex
	waiting map[string][]waiter
}

// DocumentLookup : relire un document (*webapp.JobManager).
type DocumentLookup interface {
	Get(ctx context.Context, id string) (webapp.Job, bool, error)
}

// waiter : une conversation qui attend la fin du traitement d'un document.
type waiter struct {
	scope            tenancy.Scope
	convID, filename string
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

// findModel : l'option proposée d'identifiant id.
func (s *Service) findModel(id string) (ModelOption, bool) {
	for _, o := range s.Models {
		if o.ID == id {
			return o, true
		}
	}
	return ModelOption{}, false
}

// ConversationModel : le modèle qui répond dans la conversation — celui
// fixé à son ouverture s'il est encore proposé, sinon le réglage du user.
// Une discussion ouverte en local dont le modèle a disparu ne retombe que
// sur un autre modèle local : jamais un envoi chez Anthropic qu'elle
// n'avait pas choisi (erreur s'il n'y en a aucun).
func (s *Service) ConversationModel(ctx context.Context, c Conversation) (ModelOption, error) {
	return s.conversationModel(ctx, s.scope(ctx), c)
}

func (s *Service) conversationModel(ctx context.Context, scope tenancy.Scope, c Conversation) (ModelOption, error) {
	if c.Model == "" {
		return s.modelFor(ctx, scope)
	}
	if opt, ok := s.findModel(c.Model); ok && opt.Runner != nil {
		return opt, nil
	}
	if isLocalModelID(c.Model) {
		def, err := s.modelFor(ctx, scope)
		if err == nil && def.Local {
			s.logf("assistant: modèle %s plus proposé : %s", c.Model, def.ID)
			return def, nil
		}
		for _, o := range s.Models {
			if o.Local && o.Runner != nil {
				s.logf("assistant: modèle %s plus proposé : %s", c.Model, o.ID)
				return o, nil
			}
		}
		return ModelOption{}, errors.New("assistant: modèle local indisponible (discussion ouverte en local)")
	}
	s.logf("assistant: modèle %s plus proposé : modèle du réglage", c.Model)
	return s.modelFor(ctx, scope)
}

// isLocalModelID : l'identifiant désigne un modèle local (les options
// locales portent le préfixe « local- », cf. ModelLocalDocuments).
func isLocalModelID(id string) bool { return strings.HasPrefix(id, "local-") }

// WebAvailableFor : le modèle de la conversation peut lire le web.
func (s *Service) WebAvailableFor(ctx context.Context, c Conversation) bool {
	opt, err := s.ConversationModel(ctx, c)
	return err == nil && opt.Web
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

// Delete supprime une conversation, puis — au mieux — les préférences
// qu'elle a proposées et qui n'ont pas été retenues.
func (s *Service) Delete(ctx context.Context, id string) error {
	if err := s.db(ctx).Delete(ctx, id); err != nil {
		return err
	}
	if s.Preferences == nil {
		return nil
	}
	store := s.Preferences.For(s.scope(ctx))
	props, err := store.List(ctx, PreferenceQuery{Status: PreferenceProposed, ConversationID: id})
	if err != nil {
		s.logf("assistant: propositions de %s non supprimées : %v", id, err)
		return nil
	}
	for _, p := range props {
		if err := store.Delete(ctx, p.ID); err != nil && !errors.Is(err, ErrPreferenceNotFound) {
			s.logf("assistant: proposition %s non supprimée : %v", p.ID, err)
		}
	}
	return nil
}

// MaxQuestion : longueur maximale d'une question.
const MaxQuestion = 20000

// cleanQuestion : une question vide n'est acceptée qu'avec des fichiers
// joints (attachments), elle devient DefaultAttachmentQuestion.
func cleanQuestion(text string, attachments int) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" && attachments > 0 {
		text = DefaultAttachmentQuestion
	}
	if text == "" {
		return "", errors.New("la question est vide")
	}
	if attachments > MaxAttachments {
		return "", fmt.Errorf("%d fichiers au plus par question", MaxAttachments)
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
	return s.StartWith(ctx, text, nil)
}

// StartWith ouvre une conversation sur une première question accompagnée
// de fichiers joints (déjà importés dans Documents). Sans texte, le titre
// est le nom du premier fichier.
func (s *Service) StartWith(ctx context.Context, text string, att []Attachment) (Conversation, error) {
	return s.StartQuestion(ctx, Question{Text: text, Attachments: att})
}

// StartInProject ouvre une conversation dans le projet projectID ("" :
// aucun). Un projet introuvable dans la portée du contexte est refusé
// (projects.ErrNotFound), sans conversation créée.
func (s *Service) StartInProject(ctx context.Context, projectID, text string) (Conversation, error) {
	return s.StartQuestion(ctx, Question{Text: text, ProjectID: projectID})
}

// StartQuestion ouvre une conversation sur une question. Le web demandé
// alors que le modèle ne peut pas le lire : ErrWebUnavailable, rien n'est
// créé. Un projet (Question.ProjectID) introuvable dans la portée du
// contexte : projects.ErrNotFound, rien n'est créé.
func (s *Service) StartQuestion(ctx context.Context, q Question) (Conversation, error) {
	text, att := q.Text, q.Attachments
	webOK := false
	if q.Model != "" {
		opt, ok := s.findModel(q.Model)
		if !ok {
			return Conversation{}, fmt.Errorf("%w : %q", ErrUnknownModel, q.Model)
		}
		webOK = opt.Web
	} else if q.Web {
		webOK = s.WebAvailable(ctx)
	}
	if q.Web && !webOK {
		return Conversation{}, ErrWebUnavailable
	}
	title := text
	text, err := cleanQuestion(text, len(att))
	if err != nil {
		return Conversation{}, err
	}
	if strings.TrimSpace(title) == "" && len(att) > 0 {
		title = att[0].Filename
	}
	if q.ProjectID != "" {
		if s.Projects == nil {
			return Conversation{}, errors.New("assistant: les projets ne sont pas disponibles")
		}
		pctx := tenancy.WithScope(ctx, s.scope(ctx))
		if _, ok, err := s.Projects.DB(pctx).GetProject(pctx, q.ProjectID); err != nil {
			return Conversation{}, err
		} else if !ok {
			return Conversation{}, fmt.Errorf("%w : projet %s", projects.ErrNotFound, q.ProjectID)
		}
	}
	id, err := newID()
	if err != nil {
		return Conversation{}, err
	}
	now := s.now()
	c := Conversation{ID: id, Title: titleOf(title), ProjectID: q.ProjectID, Model: q.Model, CreatedAt: now, UpdatedAt: now}
	if err := s.db(ctx).Create(ctx, c); err != nil {
		return Conversation{}, err
	}
	if err := s.AskQuestion(ctx, c.ID, Question{Text: text, Attachments: att, Web: q.Web}); err != nil {
		return Conversation{}, err
	}
	return c, nil
}

// Ask enregistre une question et prépare la réponse en arrière-plan.
// ErrBusy si une réponse est déjà en préparation dans cette conversation.
func (s *Service) Ask(ctx context.Context, id, text string) error {
	return s.AskWith(ctx, id, text, nil)
}

// AskWith : Ask, avec des fichiers joints. Un document encore en
// traitement est surveillé : la conversation sera relancée une fois quand
// il sera prêt (DocumentFinished).
func (s *Service) AskWith(ctx context.Context, id, text string, att []Attachment) error {
	return s.AskQuestion(ctx, id, Question{Text: text, Attachments: att})
}

// AskQuestion : AskWith, avec l'autorisation du web pour cette question
// seulement (ErrWebUnavailable si le modèle ne peut pas le lire : rien
// n'est ajouté).
func (s *Service) AskQuestion(ctx context.Context, id string, q Question) error {
	text, att := q.Text, q.Attachments
	text, err := cleanQuestion(text, len(att))
	if err != nil {
		return err
	}
	if s.Runner == nil && len(s.Models) == 0 {
		return errors.New("assistant: aucun modèle configuré")
	}
	if q.Web {
		// Le web suit le modèle de la conversation, pas le réglage.
		conv, ok, err := s.db(ctx).Get(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if !s.WebAvailableFor(ctx, conv) {
			return ErrWebUnavailable
		}
	}
	scope := s.scope(ctx)
	now := s.now()
	msg := Message{Role: RoleUser, Text: text, At: now, Attachments: att, Web: q.Web}
	if err := s.Store.For(scope).Begin(ctx, id, msg, now.Add(-s.BusyLimit())); err != nil {
		return err
	}
	s.watch(scope, id, att)
	s.wg.Add()
	go func() {
		defer s.wg.Done()
		s.answerAndNotify(scope, id)
	}()
	return nil
}

// answerAndNotify : answer, puis OnReply avec le message enregistré.
func (s *Service) answerAndNotify(scope tenancy.Scope, id string) {
	msg, _ := s.answer(scope, id)
	if s.OnReply == nil || (msg.Text == "" && msg.Error == "") {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.logf("assistant: notification de %s : %v", id, r)
		}
	}()
	s.OnReply(scope, id, msg)
}

func (s *Service) resumeRetry() time.Duration {
	if s.ResumeRetry > 0 {
		return s.ResumeRetry
	}
	return 30 * time.Second
}

// watch inscrit l'attente des documents joints encore en traitement, puis
// relit chacun : celui qui a fini entre-temps (avant que l'attente soit
// inscrite, donc sans DocumentFinished à venir) relance aussitôt.
func (s *Service) watch(scope tenancy.Scope, convID string, att []Attachment) {
	if s.Documents == nil {
		return
	}
	for _, a := range att {
		if !processing(a.Status) {
			continue
		}
		w := waiter{scope: scope, convID: convID, filename: a.Filename}
		if !s.addWaiter(a.DocID, w) {
			continue
		}
		ctx, cancel := context.WithTimeout(tenancy.WithScope(context.Background(), scope), 15*time.Second)
		j, ok, err := s.Documents.Get(ctx, a.DocID)
		cancel()
		switch {
		case err != nil:
			s.logf("assistant: document joint %s illisible : %v", a.DocID, err)
		case !ok:
			s.takeWaiter(a.DocID, w)
		case !processing(string(j.Status)) && s.takeWaiter(a.DocID, w):
			s.wg.Add()
			go func() {
				defer s.wg.Done()
				s.resume(w, j)
			}()
		}
	}
}

// addWaiter inscrit w, sauf si la même conversation attend déjà ce document.
func (s *Service) addWaiter(docID string, w waiter) bool {
	s.waitMu.Lock()
	defer s.waitMu.Unlock()
	for _, o := range s.waiting[docID] {
		if o.convID == w.convID && o.scope.Env == w.scope.Env {
			return false
		}
	}
	if s.waiting == nil {
		s.waiting = map[string][]waiter{}
	}
	s.waiting[docID] = append(s.waiting[docID], w)
	return true
}

// takeWaiter retire w ; false : il n'attendait plus (déjà relancé).
func (s *Service) takeWaiter(docID string, w waiter) bool {
	s.waitMu.Lock()
	defer s.waitMu.Unlock()
	list := s.waiting[docID]
	for i, o := range list {
		if o.convID == w.convID && o.scope.Env == w.scope.Env {
			s.waiting[docID] = append(list[:i:i], list[i+1:]...)
			if len(s.waiting[docID]) == 0 {
				delete(s.waiting, docID)
			}
			return true
		}
	}
	return false
}

// DocumentFinished : un document a fini son traitement (JobManager.OnFinish).
// Chaque conversation qui l'attendait — dans son environnement — est
// relancée une fois.
func (s *Service) DocumentFinished(job webapp.Job) {
	s.waitMu.Lock()
	var ready, keep []waiter
	for _, w := range s.waiting[job.ID] {
		if job.Env == "" || w.scope.Env == job.Env {
			ready = append(ready, w)
		} else {
			keep = append(keep, w)
		}
	}
	if len(keep) > 0 {
		s.waiting[job.ID] = keep
	} else {
		delete(s.waiting, job.ID)
	}
	s.waitMu.Unlock()
	for _, w := range ready {
		s.wg.Add()
		go func() {
			defer s.wg.Done()
			s.resume(w, job)
		}()
	}
}

// resume relance la conversation de w : un message de Jarvis (Auto) dit que
// le document est prêt, et l'assistant complète sa réponse. Une réponse en
// préparation est attendue ; une question posée après la fin du traitement
// rend la relance inutile.
func (s *Service) resume(w waiter, job webapp.Job) {
	store := s.Store.For(w.scope)
	base := tenancy.WithScope(context.Background(), w.scope)
	deadline := time.Now().Add(s.BusyLimit())
	for {
		ctx, cancel := context.WithTimeout(base, 15*time.Second)
		conv, ok, err := store.Get(ctx, w.convID)
		cancel()
		if err != nil {
			s.logf("assistant: relance de %s : %v", w.convID, err)
			return
		}
		if !ok {
			s.logf("assistant: relance de %s : conversation supprimée", w.convID)
			return
		}
		if last, found := lastQuestion(conv); found && !job.FinishedAt.IsZero() && !last.At.Before(job.FinishedAt) {
			return
		}
		name := job.Filename
		if name == "" {
			name = w.filename
		}
		now := s.now()
		msg := Message{Role: RoleUser, Auto: true, At: now,
			Text:        fmt.Sprintf("(relance automatique) Le traitement de « %s » est terminé (%s). Relis-le avec read_document et complète ta réponse précédente.", name, StatusLabel(string(job.Status))),
			Attachments: []Attachment{{DocID: job.ID, Filename: name, Format: job.Format, Status: string(job.Status)}}}
		ctx, cancel = context.WithTimeout(base, 15*time.Second)
		err = store.Begin(ctx, w.convID, msg, now.Add(-s.BusyLimit()))
		cancel()
		switch {
		case err == nil:
			s.answerAndNotify(w.scope, w.convID)
			return
		case errors.Is(err, ErrBusy) && time.Now().Before(deadline):
			time.Sleep(s.resumeRetry())
		default:
			s.logf("assistant: relance de %s : %v", w.convID, err)
			return
		}
	}
}

// lastQuestion : la dernière question de l'utilisateur.
func lastQuestion(c Conversation) (Message, bool) {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == RoleUser {
			return c.Messages[i], true
		}
	}
	return Message{}, false
}

// hasAttachments : un message de la conversation porte des fichiers joints.
func hasAttachments(c Conversation) bool {
	for _, m := range c.Messages {
		if len(m.Attachments) > 0 {
			return true
		}
	}
	return false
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
	text, err := cleanQuestion(text, 0)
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
	// Fichiers joints dans la conversation : comment les lire, et quoi
	// faire d'un document encore en traitement.
	gctx, gcancel := context.WithTimeout(base, 15*time.Second)
	conv, convOK, convErr := store.Get(gctx, id)
	gcancel()
	convOK = convOK && convErr == nil
	if convOK && hasAttachments(conv) {
		if s.Documents != nil {
			system += "\n\n" + AttachmentNotice
		} else {
			system += "\n\n" + AttachmentNoticeNoResume
		}
	}
	// Le web : seulement si l'utilisateur l'a autorisé pour la dernière
	// question — jamais pour une relance automatique (ni, sans case, pour
	// une consigne planifiée).
	wantWeb := false
	if last, found := lastQuestion(conv); convOK && found {
		wantWeb = last.Web && !last.Auto
	}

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
	var opt ModelOption
	var optErr error
	if convOK {
		opt, optErr = s.conversationModel(mctx, scope, conv)
	} else {
		opt, optErr = s.modelFor(mctx, scope)
	}
	mcancel()
	web := wantWeb && optErr == nil && opt.Web
	if web {
		system += "\n\n" + WebNotice
	}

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
	if s.Tools != nil && s.Tools.Jobs != nil {
		system += "\n\n" + DeleteNotice
	}
	system += s.preferencesSection(base, scope)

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
		reply, err = s.run(base, scope, origin, ps, store, opt.Runner, id, system, web, record)
	}

	mu.Lock()
	msg := Message{Role: RoleAssistant, Steps: append([]Step(nil), steps...), At: s.now(), System: system, ReplyID: replyID, Model: opt.Label, Web: web}
	mu.Unlock()
	le, limited := usagelimit.As(err)
	switch {
	case limited:
		msg.Error, msg.Limited = usagelimit.Message(le, s.now()), true
		s.Limits.Pause(usagelimit.ResumeAt(le, s.now()))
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
func (s *Service) run(base context.Context, scope tenancy.Scope, origin changes.Origin, ps *ProjectScope, store Store, runner Runner, id, system string, web bool, record func(Step)) (reply Reply, err error) {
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
	reply, err = runner.Run(ctx, Request{System: system, Prompt: Prompt(conv.Messages), Tools: tools, Web: web, OnStep: record})
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		return Reply{}, fmt.Errorf("réponse arrêtée après %s", s.timeout())
	}
	return reply, err
}
