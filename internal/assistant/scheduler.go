package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// DefaultScheduleInterval : intervalle entre deux passages du planificateur.
const DefaultScheduleInterval = time.Minute

const (
	// minDefer : un report n'est jamais plus court (une heure de reprise
	// passée ne fait pas tourner la consigne en boucle).
	minDefer = 15 * time.Minute
	// busyDefer : la conversation de la consigne est occupée (une question
	// de l'utilisateur, un « Lancer maintenant ») : nouvel essai bientôt.
	busyDefer = 5 * time.Minute
)

// Scheduler exécute les consignes planifiées à leur heure, avec la portée
// de leur propriétaire, une à la fois (jamais plusieurs sessions Claude en
// même temps), et porte leur gestion côté utilisateur.
type Scheduler struct {
	Service   *Service
	Store     ScheduleStore
	Directory ScheduleDirectory
	// Location : le fuseau des heures saisies (nil : time.Local).
	Location *time.Location
	Now      func() time.Time
	// Interval : entre deux passages (0 : DefaultScheduleInterval).
	Interval time.Duration
	// ScopeFor rend la portée du propriétaire (son rôle, relu à chaque
	// exécution) ; ok=false : il n'a plus accès à l'environnement. La
	// session est fixée par le planificateur (« schedule:<id> »).
	ScopeFor func(ctx context.Context, env tenancy.EnvID, user tenancy.UserID) (tenancy.Scope, bool, error)
	Log      func(format string, args ...any)
	// DefaultScope : la portée quand le contexte n'en porte pas.
	DefaultScope tenancy.Scope
	// OnRun, s'il est donné, est appelé quand une exécution a abouti
	// (RunOK) ou échoué (RunError) — pour prévenir le propriétaire. Jamais
	// pour un report ni une exécution sautée.
	OnRun func(scope tenancy.Scope, sc Schedule, convID string, run ScheduleRun)

	mu sync.Mutex // une exécution à la fois
	wg sync.WaitGroup
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Clock : l'heure du planificateur (celle qu'il compare aux échéances).
func (s *Scheduler) Clock() time.Time { return s.now() }

func (s *Scheduler) loc() *time.Location {
	if s.Location != nil {
		return s.Location
	}
	return time.Local
}

func (s *Scheduler) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

func (s *Scheduler) scope(ctx context.Context) tenancy.Scope {
	if scope, ok := tenancy.FromContext(ctx); ok {
		return scope
	}
	return s.DefaultScope
}

func (s *Scheduler) db(ctx context.Context) ScheduleStore { return s.Store.For(s.scope(ctx)) }

// ScheduleSession : la session sous laquelle s'exécute une consigne — jamais
// vide, sinon journal et changeset seraient ignorés (travail de fond).
func ScheduleSession(id string) tenancy.SessionID { return tenancy.SessionID("schedule:" + id) }

func cleanScheduleText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("la consigne est vide")
	}
	if len([]rune(text)) > MaxScheduleText {
		return "", fmt.Errorf("la consigne dépasse %d caractères", MaxScheduleText)
	}
	return text, nil
}

// --- Gestion côté utilisateur (portée du contexte) ---

func (s *Scheduler) List(ctx context.Context) ([]Schedule, error) {
	return s.db(ctx).ListSchedules(ctx)
}

func (s *Scheduler) Get(ctx context.Context, id string) (Schedule, bool, error) {
	return s.db(ctx).GetSchedule(ctx, id)
}

func (s *Scheduler) Delete(ctx context.Context, id string) error {
	// La conversation reste : c'est l'historique des exécutions.
	return s.db(ctx).DeleteSchedule(ctx, id)
}

// Create enregistre une consigne ; sa prochaine exécution part de
// maintenant.
func (s *Scheduler) Create(ctx context.Context, text string, freq Frequency, active bool) (Schedule, error) {
	text, err := cleanScheduleText(text)
	if err != nil {
		return Schedule{}, err
	}
	if err := freq.Validate(); err != nil {
		return Schedule{}, err
	}
	id, err := newID()
	if err != nil {
		return Schedule{}, err
	}
	now := s.now()
	sc := Schedule{ID: id, Text: text, Title: titleOf(text), Freq: freq, Active: active,
		NextRun: freq.Next(now, s.loc()), CreatedAt: now, UpdatedAt: now}
	if err := s.db(ctx).CreateSchedule(ctx, sc); err != nil {
		return Schedule{}, err
	}
	got, _, err := s.db(ctx).GetSchedule(ctx, id)
	if err != nil {
		return Schedule{}, err
	}
	return got, nil
}

func (s *Scheduler) load(ctx context.Context, id string) (Schedule, error) {
	sc, ok, err := s.db(ctx).GetSchedule(ctx, id)
	if err != nil {
		return Schedule{}, err
	}
	if !ok {
		return Schedule{}, fmt.Errorf("%w : %s", ErrScheduleNotFound, id)
	}
	return sc, nil
}

// Save change le texte et la fréquence ; la prochaine exécution est
// recalculée depuis maintenant (un report en cours est abandonné).
func (s *Scheduler) Save(ctx context.Context, id, text string, freq Frequency) (Schedule, error) {
	text, err := cleanScheduleText(text)
	if err != nil {
		return Schedule{}, err
	}
	if err := freq.Validate(); err != nil {
		return Schedule{}, err
	}
	sc, err := s.load(ctx, id)
	if err != nil {
		return Schedule{}, err
	}
	now := s.now()
	sc.Text, sc.Title, sc.Freq = text, titleOf(text), freq
	sc.NextRun, sc.RetrySlot, sc.UpdatedAt = freq.Next(now, s.loc()), time.Time{}, now
	if err := s.db(ctx).UpdateSchedule(ctx, sc); err != nil {
		return Schedule{}, err
	}
	return s.load(ctx, id)
}

// SetActive active ou désactive une consigne. Réactiver repart de
// maintenant : la période inactive n'est pas rattrapée.
func (s *Scheduler) SetActive(ctx context.Context, id string, active bool) error {
	sc, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	now := s.now()
	sc.Active, sc.UpdatedAt = active, now
	if active {
		sc.NextRun, sc.RetrySlot = sc.Freq.Next(now, s.loc()), time.Time{}
	}
	return s.db(ctx).UpdateSchedule(ctx, sc)
}

// MarkSeen : l'auteur a ouvert la conversation de la consigne.
func (s *Scheduler) MarkSeen(ctx context.Context, id string) error {
	return s.db(ctx).MarkSeen(ctx, id, s.now())
}

// UnreadToday : les consignes exécutées avec succès aujourd'hui (jour local
// de now) dont l'auteur n'a pas encore ouvert la conversation.
func (s *Scheduler) UnreadToday(ctx context.Context, now time.Time) ([]Schedule, error) {
	list, err := s.db(ctx).ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	loc := s.loc()
	y, m, d := now.In(loc).Date()
	var out []Schedule
	for _, sc := range list {
		r := sc.LastRun
		if r == nil || r.Status != RunOK || sc.ConversationID == "" {
			continue
		}
		ry, rm, rd := r.At.In(loc).Date()
		if ry == y && rm == m && rd == d && sc.SeenAt.Before(r.At) {
			out = append(out, sc)
		}
	}
	return out, nil
}

// RunNow lance la consigne tout de suite, en arrière-plan, sans toucher à
// sa prochaine exécution. Rend la conversation où suivre la réponse.
func (s *Scheduler) RunNow(ctx context.Context, id string) (string, error) {
	scope := s.scope(ctx)
	if scope.Session == "" {
		scope.Session = ScheduleSession(id)
	}
	store := s.Store.For(scope)
	sc, ok, err := store.GetSchedule(ctx, id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w : %s", ErrScheduleNotFound, id)
	}
	convID, err := s.ensureConversation(ctx, scope, store, sc)
	if err != nil {
		return "", err
	}
	if conv, ok, _ := s.Service.Store.For(scope).Get(ctx, convID); ok && conv.Active(s.now(), s.Service.BusyLimit()) {
		return "", ErrBusy
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		base := context.Background()
		now := s.now()
		_, err := s.Service.AskAndWait(base, scope, convID, s.question(sc, now))
		run := ScheduleRun{At: s.now(), Slot: now, Status: RunOK}
		if err != nil {
			run.Status, run.Error = RunError, err.Error()
			if errors.Is(err, ErrDeferred) {
				run.Status = RunDeferred
			}
		}
		if err := store.SetLastRun(base, id, run); err != nil {
			s.logf("assistant: consigne %s : dernière exécution non enregistrée : %v", id, err)
		}
		s.notifyRun(scope, sc, convID, run)
	}()
	return convID, nil
}

// notifyRun appelle OnRun pour une exécution aboutie ou en échec.
func (s *Scheduler) notifyRun(scope tenancy.Scope, sc Schedule, convID string, run ScheduleRun) {
	if s.OnRun == nil || (run.Status != RunOK && run.Status != RunError) {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.logf("assistant: consigne %s : notification : %v", sc.ID, r)
		}
	}()
	s.OnRun(scope, sc, convID, run)
}

// Wait attend la fin des exécutions lancées par RunNow (tests, arrêt).
func (s *Scheduler) Wait() { s.wg.Wait() }

// --- Exécution ---

// Run fait un passage tout de suite — c'est le rattrapage au redémarrage —
// puis à chaque Interval, jusqu'à l'annulation de ctx.
func (s *Scheduler) Run(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultScheduleInterval
	}
	s.Tick(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Tick exécute les consignes échues, la plus ancienne d'abord, une à la
// fois. Rend le nombre d'exécutions lancées.
func (s *Scheduler) Tick(ctx context.Context) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs, err := s.Directory.Due(ctx, s.now())
	if err != nil {
		s.logf("assistant: consignes échues : %v", err)
		return 0
	}
	sortRefs(refs)
	ran := 0
	for _, ref := range refs {
		if ctx.Err() != nil {
			break
		}
		if s.process(ctx, ref) {
			ran++
		}
	}
	return ran
}

// slotLabel : « jeudi 24/12 07:30 ».
func (s *Scheduler) slotLabel(slot time.Time) string {
	l := slot.In(s.loc())
	return weekdays[l.Weekday()] + " " + l.Format("02/01 15:04")
}

func (s *Scheduler) question(sc Schedule, slot time.Time) string {
	return "Consigne planifiée (" + s.slotLabel(slot) + ") :\n" + sc.Text
}

// process traite une consigne échue ; true si l'assistant a été lancé.
func (s *Scheduler) process(ctx context.Context, ref ScheduleRef) bool {
	now := s.now()
	scope, ok, err := tenancy.Scope{}, false, error(nil)
	if s.ScopeFor != nil {
		scope, ok, err = s.ScopeFor(ctx, ref.Env, ref.User)
	}
	if err != nil {
		// Passager (base des comptes injoignable) : on réessaie au passage
		// suivant, la consigne reste échue.
		s.logf("assistant: consigne %s : portée du propriétaire : %v", ref.ID, err)
		return false
	}
	scope.Env, scope.User, scope.Session = ref.Env, ref.User, ScheduleSession(ref.ID)
	store := s.Store.For(scope)
	sc, found, err := store.GetSchedule(ctx, ref.ID)
	if err != nil {
		s.logf("assistant: consigne %s : %v", ref.ID, err)
		return false
	}
	if !found || !sc.Active || !sc.NextRun.Equal(ref.NextRun) {
		return false
	}
	loc := s.loc()
	slot := sc.RetrySlot
	if slot.IsZero() {
		slot = lastSlot(sc.Freq, sc.NextRun, now, loc)
	}
	next := sc.Freq.Next(now, loc)
	claimed, err := store.Claim(ctx, sc.ID, sc.NextRun, next, time.Time{})
	if err != nil {
		s.logf("assistant: consigne %s : %v", sc.ID, err)
		return false
	}
	if !claimed {
		return false // un autre passage l'a prise
	}
	record := func(run ScheduleRun) {
		run.At, run.Slot = s.now(), slot
		if err := store.SetLastRun(ctx, sc.ID, run); err != nil {
			s.logf("assistant: consigne %s : dernière exécution non enregistrée : %v", sc.ID, err)
		}
	}
	if !ok {
		record(ScheduleRun{Status: RunSkipped, Error: "le propriétaire n'a plus accès à cet environnement"})
		return false
	}
	convID, err := s.ensureConversation(ctx, scope, store, sc)
	if err != nil {
		record(ScheduleRun{Status: RunError, Error: err.Error()})
		return false
	}
	skip := func(reason string) {
		text := "Exécution du " + slot.In(loc).Format("02/01 15:04") + " sautée : " + reason
		if err := s.Service.Store.For(scope).Append(ctx, convID, Message{Role: RoleAssistant, Error: text, At: s.now()}); err != nil {
			s.logf("assistant: consigne %s : %v", sc.ID, err)
		}
		record(ScheduleRun{Status: RunSkipped, Error: text})
	}
	if now.Sub(slot) >= CatchUpWindow {
		skip("Jarvis était arrêté (plus de 12 h)")
		return false
	}

	_, err = s.Service.AskAndWait(ctx, scope, convID, s.question(sc, slot))
	var deferred *DeferredError
	switch {
	case err == nil:
		run := ScheduleRun{Status: RunOK}
		record(run)
		s.notifyRun(scope, sc, convID, run)
	case errors.As(err, &deferred) || errors.Is(err, ErrBusy):
		until := now.Add(busyDefer)
		reason := "conversation occupée"
		if deferred != nil {
			until, reason = deferred.Until, deferred.Reason
			if floor := s.now().Add(minDefer); until.Before(floor) {
				until = floor
			}
		}
		until = until.Truncate(time.Second)
		if until.Sub(slot) >= CatchUpWindow {
			skip(reason + " jusqu'à " + until.In(loc).Format("02/01 15:04") + " (plus de 12 h après l'heure prévue)")
			break
		}
		if _, cerr := store.Claim(ctx, sc.ID, next, until, slot); cerr != nil {
			s.logf("assistant: consigne %s : report non enregistré : %v", sc.ID, cerr)
		}
		record(ScheduleRun{Status: RunDeferred, Error: reason + " : nouvel essai à " + until.In(loc).Format("15:04")})
	default:
		run := ScheduleRun{Status: RunError, Error: err.Error()}
		record(run)
		s.notifyRun(scope, sc, convID, run)
	}
	return true
}

// ensureConversation rend la conversation de la consigne, recréée si elle
// n'existe plus (supprimée par l'utilisateur).
func (s *Scheduler) ensureConversation(ctx context.Context, scope tenancy.Scope, store ScheduleStore, sc Schedule) (string, error) {
	if sc.ConversationID != "" {
		if _, ok, err := s.Service.Store.For(scope).Get(ctx, sc.ConversationID); err != nil {
			return "", err
		} else if ok {
			return sc.ConversationID, nil
		}
	}
	conv, err := s.Service.StartFor(ctx, scope, sc.Title, sc.ID)
	if err != nil {
		return "", err
	}
	if err := store.SetConversation(ctx, sc.ID, conv.ID); err != nil {
		return "", err
	}
	return conv.ID, nil
}
