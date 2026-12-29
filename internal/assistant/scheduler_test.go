package assistant

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type schedFixture struct {
	sch    *Scheduler
	store  *FakeScheduleStore
	runner *fakeRunner
	clock  *testClock
	notes  *notes.Service
	// access : (env/user) → rôle ; absent : plus d'accès.
	access map[string]tenancy.Role
	mu     sync.Mutex
}

func newSchedFixture(t *testing.T, start time.Time) *schedFixture {
	t.Helper()
	f := &schedFixture{clock: &testClock{t: start}, access: map[string]tenancy.Role{}}
	f.runner = &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) { return Reply{Text: "Voici ton résumé."}, nil }}
	f.notes = &notes.Service{Store: notes.NewFakeStore(), Now: f.clock.now}
	svc := &Service{Store: NewFakeStore(), Runner: f.runner, Now: f.clock.now, DefaultScope: tenancy.LocalScope(),
		Tools: &Toolbox{Notes: f.notes, Now: f.clock.now}}
	f.store = NewFakeScheduleStore()
	f.sch = &Scheduler{
		Service: svc, Store: f.store, Directory: f.store.Directory(), Location: lux(t), Now: f.clock.now,
		DefaultScope: tenancy.LocalScope(),
		ScopeFor: func(ctx context.Context, env tenancy.EnvID, user tenancy.UserID) (tenancy.Scope, bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			role, ok := f.access[string(env)+"/"+string(user)]
			if !ok {
				return tenancy.Scope{}, false, nil
			}
			return tenancy.Scope{Env: env, User: user, Role: role}, true, nil
		},
	}
	return f
}

func (f *schedFixture) grant(env, user string, role tenancy.Role) {
	f.mu.Lock()
	f.access[env+"/"+user] = role
	f.mu.Unlock()
}

func (f *schedFixture) revoke(env, user string) {
	f.mu.Lock()
	delete(f.access, env+"/"+user)
	f.mu.Unlock()
}

func (f *schedFixture) calls() int {
	f.runner.mu.Lock()
	defer f.runner.mu.Unlock()
	return len(f.runner.requests)
}

func aliceCtx() context.Context {
	return tenancy.WithScope(context.Background(), tenancy.Scope{Env: "envA", User: "alice", Session: "web", Role: tenancy.RoleMember})
}

var morning = Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}

func (f *schedFixture) create(t *testing.T, text string, freq Frequency) Schedule {
	t.Helper()
	f.grant("envA", "alice", tenancy.RoleMember)
	s, err := f.sch.Create(aliceCtx(), text, freq, true)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *schedFixture) get(t *testing.T, id string) Schedule {
	t.Helper()
	s, ok, err := f.sch.Get(aliceCtx(), id)
	if err != nil || !ok {
		t.Fatalf("Get(%s) = %v, %v", id, ok, err)
	}
	return s
}

func (f *schedFixture) conversation(t *testing.T, id string) Conversation {
	t.Helper()
	c, ok, err := f.sch.Service.Get(aliceCtx(), id)
	if err != nil || !ok {
		t.Fatalf("conversation %s = %v, %v", id, ok, err)
	}
	return c
}

func TestScheduler_CreateComputesNextRun(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "  Résume ce que je dois payer\net mes tâches  ", morning)
	if s.Title != "Résume ce que je dois payer" || s.Text != "Résume ce que je dois payer\net mes tâches" || !s.Active {
		t.Errorf("consigne = %+v", s)
	}
	if !s.NextRun.Equal(at(loc, 2026, 12, 24, 7, 30)) {
		t.Errorf("prochaine exécution = %s", s.NextRun)
	}
	if _, err := f.sch.Create(aliceCtx(), "  ", morning, true); err == nil {
		t.Error("consigne vide acceptée")
	}
	if _, err := f.sch.Create(aliceCtx(), "x", Frequency{Kind: FreqWeekly, Hour: 7}, true); err == nil {
		t.Error("fréquence invalide acceptée")
	}
	if l, _ := f.sch.List(aliceCtx()); len(l) != 1 {
		t.Errorf("consignes = %d", len(l))
	}
}

func TestScheduler_RunsAtTimeWithOwnerScope(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	var seen tenancy.Scope
	f.runner.script = func(ctx context.Context, req Request) (Reply, error) {
		seen, _ = tenancy.FromContext(ctx)
		if _, err := callTool(ctx, req, "create_note", `{"title":"Résumé du 24","text":"rien à payer"}`); err != nil {
			return Reply{}, err
		}
		return Reply{Text: "Rien à payer."}, nil
	}
	s := f.create(t, "Résume ce que je dois payer", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	if n := f.sch.Tick(context.Background()); n != 1 {
		t.Fatalf("Tick = %d", n)
	}
	want := tenancy.Scope{Env: "envA", User: "alice", Session: tenancy.SessionID("schedule:" + s.ID), Role: tenancy.RoleMember}
	if seen != want {
		t.Errorf("portée = %+v, veut %+v", seen, want)
	}
	got := f.get(t, s.ID)
	if got.LastRun == nil || got.LastRun.Status != RunOK || !got.LastRun.Slot.Equal(at(loc, 2026, 12, 24, 7, 30)) {
		t.Errorf("dernière exécution = %+v", got.LastRun)
	}
	if !got.NextRun.Equal(at(loc, 2026, 12, 25, 7, 30)) || !got.RetrySlot.IsZero() {
		t.Errorf("prochaine = %s, retry %s", got.NextRun, got.RetrySlot)
	}
	conv := f.conversation(t, got.ConversationID)
	if conv.ScheduleID != s.ID || conv.Title != "Résume ce que je dois payer" || len(conv.Messages) != 2 || conv.Messages[1].Text != "Rien à payer." {
		t.Errorf("conversation = %+v", conv)
	}
	if !strings.Contains(conv.Messages[0].Text, "Consigne planifiée (jeudi 24/12 07:30)") || !strings.HasSuffix(conv.Messages[0].Text, "Résume ce que je dois payer") {
		t.Errorf("question = %q", conv.Messages[0].Text)
	}
	// La note est dans l'environnement du propriétaire seulement.
	if l, _ := f.notes.DB(aliceCtx()).ListNotes(aliceCtx(), notes.NoteQuery{}); len(l) != 1 {
		t.Errorf("notes d'alice = %d", len(l))
	}
	if l, _ := f.notes.DB(context.Background()).ListNotes(context.Background(), notes.NoteQuery{}); len(l) != 0 {
		t.Errorf("notes de l'identité locale = %d", len(l))
	}
}

// Une consigne planifiée n'a jamais le web, même si le modèle du
// propriétaire peut le lire (ticket « recherche et lecture web »).
func TestScheduler_NeverOffersWeb(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	f.sch.Service.Models = []ModelOption{{ID: ModelClaude, Label: "Claude", Runner: f.runner, Web: true}}
	f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	if n := f.sch.Tick(context.Background()); n != 1 {
		t.Fatalf("Tick = %d", n)
	}
	if req := f.runner.last(); req.Web || strings.Contains(req.System, WebNotice) {
		t.Error("consigne planifiée exécutée avec le web")
	}
}

func TestScheduler_NotBeforeTime(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 29))
	if n := f.sch.Tick(context.Background()); n != 0 || f.calls() != 0 {
		t.Errorf("exécutée avant l'heure : %d", n)
	}
	if got := f.get(t, s.ID); got.LastRun != nil || got.ConversationID != "" {
		t.Errorf("consigne = %+v", got)
	}
}

func TestScheduler_OneConversationPerSchedule(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 31))
	f.sch.Tick(context.Background())
	f.clock.set(at(loc, 2026, 12, 25, 7, 30))
	f.sch.Tick(context.Background())
	if f.calls() != 2 {
		t.Fatalf("%d appels", f.calls())
	}
	convs, _ := f.sch.Service.List(aliceCtx())
	if len(convs) != 1 || convs[0].Title != "Résume" {
		t.Fatalf("conversations = %+v", convs)
	}
	if conv := f.conversation(t, f.get(t, s.ID).ConversationID); len(conv.Messages) != 4 {
		t.Errorf("%d messages", len(conv.Messages))
	}
	// Le deuxième appel porte l'historique (même conversation).
	if !strings.Contains(f.runner.last().Prompt, "Conversation jusqu'ici") {
		t.Error("le deuxième échange ne voit pas le premier")
	}
}

func TestScheduler_RecreatesDeletedConversation(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	f.sch.Tick(context.Background())
	first := f.get(t, s.ID).ConversationID
	if err := f.sch.Service.Delete(aliceCtx(), first); err != nil {
		t.Fatal(err)
	}
	f.clock.set(at(loc, 2026, 12, 25, 7, 30))
	f.sch.Tick(context.Background())
	second := f.get(t, s.ID).ConversationID
	if second == "" || second == first {
		t.Fatalf("conversation = %q (avant %q)", second, first)
	}
	if conv := f.conversation(t, second); len(conv.Messages) != 2 || conv.ScheduleID != s.ID {
		t.Errorf("conversation recréée = %+v", conv)
	}
}

// Rattrapage au redémarrage : manquée depuis moins de 12 h, faite une fois.
func TestScheduler_CatchUpUnder12h(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 23, 22, 0))
	s := f.create(t, "Bilan du soir", Frequency{Kind: FreqDaily, Hour: 23})
	// Application arrêtée de 22 h à 7 h.
	f.clock.set(at(loc, 2026, 12, 24, 7, 0))
	if n := f.sch.Tick(context.Background()); n != 1 || f.calls() != 1 {
		t.Fatalf("Tick = %d, %d appels", n, f.calls())
	}
	got := f.get(t, s.ID)
	if got.LastRun == nil || got.LastRun.Status != RunOK || !got.LastRun.Slot.Equal(at(loc, 2026, 12, 23, 23, 0)) {
		t.Errorf("dernière exécution = %+v", got.LastRun)
	}
	if !got.NextRun.Equal(at(loc, 2026, 12, 24, 23, 0)) {
		t.Errorf("prochaine = %s", got.NextRun)
	}
	if !strings.Contains(f.runner.last().Prompt, "mercredi 23/12 23:00") {
		t.Errorf("la question ne dit pas le créneau rattrapé : %q", f.runner.last().Prompt)
	}
	// Un second passage ne refait rien.
	if n := f.sch.Tick(context.Background()); n != 0 || f.calls() != 1 {
		t.Errorf("rattrapage refait : %d", n)
	}
}

func TestScheduler_SkipsOver12h(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 23, 22, 0))
	s := f.create(t, "Bilan du soir", Frequency{Kind: FreqDaily, Hour: 23})
	f.clock.set(at(loc, 2026, 12, 24, 12, 0)) // 13 h après
	f.sch.Tick(context.Background())
	if f.calls() != 0 {
		t.Fatal("exécutée plus de 12 h après")
	}
	got := f.get(t, s.ID)
	if got.LastRun == nil || got.LastRun.Status != RunSkipped {
		t.Fatalf("dernière exécution = %+v", got.LastRun)
	}
	if !got.NextRun.Equal(at(loc, 2026, 12, 24, 23, 0)) {
		t.Errorf("prochaine = %s", got.NextRun)
	}
	conv := f.conversation(t, got.ConversationID)
	if len(conv.Messages) != 1 || !strings.Contains(conv.Messages[0].Error, "23/12 23:00 sautée") || conv.Running {
		t.Errorf("conversation = %+v", conv)
	}
}

func TestScheduler_SeveralMissedSlotsRunOnce(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 20, 6, 0))
	s := f.create(t, "Résume", morning)
	// Trois jours d'arrêt, redémarrage le 24 à 9 h.
	f.clock.set(at(loc, 2026, 12, 24, 9, 0))
	f.sch.Tick(context.Background())
	f.sch.Tick(context.Background())
	if f.calls() != 1 {
		t.Fatalf("%d appels, veut 1", f.calls())
	}
	got := f.get(t, s.ID)
	if !got.LastRun.Slot.Equal(at(loc, 2026, 12, 24, 7, 30)) || !got.NextRun.Equal(at(loc, 2026, 12, 25, 7, 30)) {
		t.Errorf("créneau %s, prochaine %s", got.LastRun.Slot, got.NextRun)
	}
}

// Limite d'usage de Claude : reportée, puis faite au créneau d'origine ;
// un report au-delà de 12 h la saute.
func TestScheduler_DeferredOnUsageLimit(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	until := at(loc, 2026, 12, 24, 10, 0)
	f.runner.script = func(context.Context, Request) (Reply, error) {
		return Reply{}, &DeferredError{Until: until, Reason: "limite d'usage de Claude"}
	}
	s := f.create(t, "Résume", morning)
	slot := at(loc, 2026, 12, 24, 7, 30)
	f.clock.set(slot)
	f.sch.Tick(context.Background())
	got := f.get(t, s.ID)
	if got.LastRun == nil || got.LastRun.Status != RunDeferred || !strings.Contains(got.LastRun.Error, "10:00") {
		t.Fatalf("dernière exécution = %+v", got.LastRun)
	}
	if !got.NextRun.Equal(until) || !got.RetrySlot.Equal(slot) {
		t.Fatalf("prochaine %s, retry %s", got.NextRun, got.RetrySlot)
	}
	// Pas avant l'heure du report.
	f.clock.set(at(loc, 2026, 12, 24, 9, 0))
	if f.sch.Tick(context.Background()); f.calls() != 1 {
		t.Fatalf("%d appels avant la reprise", f.calls())
	}
	// À la reprise : faite, pour le même créneau.
	f.runner.script = func(context.Context, Request) (Reply, error) { return Reply{Text: "ok"}, nil }
	f.clock.set(until)
	f.sch.Tick(context.Background())
	got = f.get(t, s.ID)
	if f.calls() != 2 || got.LastRun.Status != RunOK || !got.LastRun.Slot.Equal(slot) || !got.RetrySlot.IsZero() {
		t.Fatalf("après la reprise : %d appels, %+v, retry %s", f.calls(), got.LastRun, got.RetrySlot)
	}
	if !got.NextRun.Equal(at(loc, 2026, 12, 25, 7, 30)) || !strings.Contains(f.runner.last().Prompt, "jeudi 24/12 07:30") {
		t.Errorf("prochaine %s, question %q", got.NextRun, f.runner.last().Prompt)
	}

	// Le lendemain, report au-delà de 12 h : sautée.
	f.runner.script = func(context.Context, Request) (Reply, error) {
		return Reply{}, &DeferredError{Until: at(loc, 2026, 12, 25, 21, 0), Reason: "limite d'usage de Claude"}
	}
	f.clock.set(at(loc, 2026, 12, 25, 7, 30))
	f.sch.Tick(context.Background())
	got = f.get(t, s.ID)
	if got.LastRun.Status != RunSkipped || !got.NextRun.Equal(at(loc, 2026, 12, 26, 7, 30)) || !got.RetrySlot.IsZero() {
		t.Errorf("report trop long : %+v, prochaine %s", got.LastRun, got.NextRun)
	}
}

// Report minimal : une heure de reprise passée ou trop proche ne fait pas
// tourner la consigne en boucle.
func TestScheduler_DeferredHasMinimumDelay(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	f.runner.script = func(context.Context, Request) (Reply, error) {
		return Reply{}, &DeferredError{Reason: "limite"}
	}
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	f.sch.Tick(context.Background())
	if got := f.get(t, s.ID); !got.NextRun.Equal(at(loc, 2026, 12, 24, 7, 45)) {
		t.Errorf("prochaine = %s, veut 07:45", got.NextRun)
	}
}

func TestScheduler_ErrorIsRecorded(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	f.runner.script = func(context.Context, Request) (Reply, error) { return Reply{}, errors.New("session en échec") }
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	f.sch.Tick(context.Background())
	got := f.get(t, s.ID)
	if got.LastRun == nil || got.LastRun.Status != RunError || !strings.Contains(got.LastRun.Error, "session en échec") {
		t.Errorf("dernière exécution = %+v", got.LastRun)
	}
	if !got.NextRun.Equal(at(loc, 2026, 12, 25, 7, 30)) {
		t.Errorf("une erreur doit passer au créneau suivant : %s", got.NextRun)
	}
}

func TestScheduler_InactiveNeverRuns(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	if err := f.sch.SetActive(aliceCtx(), s.ID, false); err != nil {
		t.Fatal(err)
	}
	f.clock.set(at(loc, 2026, 12, 24, 8, 0))
	if f.sch.Tick(context.Background()); f.calls() != 0 {
		t.Error("une consigne inactive a été exécutée")
	}
}

// Réactiver ne rattrape pas la période inactive.
func TestScheduler_ReactivateDoesNotCatchUp(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	f.sch.SetActive(aliceCtx(), s.ID, false)
	f.clock.set(at(loc, 2026, 12, 24, 9, 0))
	if err := f.sch.SetActive(aliceCtx(), s.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, s.ID); !got.NextRun.Equal(at(loc, 2026, 12, 25, 7, 30)) {
		t.Errorf("prochaine après réactivation = %s", got.NextRun)
	}
	if f.sch.Tick(context.Background()); f.calls() != 0 {
		t.Error("période inactive rattrapée")
	}
}

func TestScheduler_OwnerLostAccess(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	f.revoke("envA", "alice")
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	f.sch.Tick(context.Background())
	if f.calls() != 0 {
		t.Fatal("exécutée sans accès")
	}
	got, _, _ := f.store.For(tenancy.Scope{Env: "envA", User: "alice"}).GetSchedule(context.Background(), s.ID)
	if got.LastRun == nil || got.LastRun.Status != RunSkipped || !strings.Contains(got.LastRun.Error, "plus accès") {
		t.Errorf("dernière exécution = %+v", got.LastRun)
	}
	if !got.NextRun.Equal(at(loc, 2026, 12, 25, 7, 30)) {
		t.Errorf("prochaine = %s", got.NextRun)
	}
}

func TestScheduler_ClaimPreventsDoubleRun(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	// Deux planificateurs sur le même store (deux processus) : un seul
	// exécute.
	other := &Scheduler{Service: f.sch.Service, Store: f.sch.Store, Directory: f.sch.Directory,
		Location: f.sch.Location, Now: f.sch.Now, ScopeFor: f.sch.ScopeFor}
	var wg sync.WaitGroup
	for _, s := range []*Scheduler{f.sch, other} {
		wg.Add(1)
		go func(s *Scheduler) {
			defer wg.Done()
			s.Tick(context.Background())
		}(s)
	}
	wg.Wait()
	if f.calls() != 1 {
		t.Errorf("%d appels, veut 1", f.calls())
	}
}

func TestScheduler_RunNowKeepsNextRun(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	var seen tenancy.Scope
	f.runner.script = func(ctx context.Context, req Request) (Reply, error) {
		seen, _ = tenancy.FromContext(ctx)
		return Reply{Text: "ok"}, nil
	}
	convID, err := f.sch.RunNow(aliceCtx(), s.ID)
	if err != nil || convID == "" {
		t.Fatalf("RunNow = %q, %v", convID, err)
	}
	f.sch.Wait()
	got := f.get(t, s.ID)
	if got.ConversationID != convID || got.LastRun == nil || got.LastRun.Status != RunOK {
		t.Errorf("consigne = %+v", got)
	}
	if !got.NextRun.Equal(s.NextRun) || !got.RetrySlot.IsZero() {
		t.Errorf("prochaine exécution modifiée : %s", got.NextRun)
	}
	// Lancée par l'utilisateur : sa session.
	if seen.Session != "web" || seen.User != "alice" {
		t.Errorf("portée = %+v", seen)
	}
	// Celle d'un autre : introuvable.
	bob := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "envA", User: "bob", Session: "w"})
	if _, err := f.sch.RunNow(bob, s.ID); !errors.Is(err, ErrScheduleNotFound) {
		t.Errorf("RunNow d'un autre = %v", err)
	}
}

func TestScheduler_SaveRecomputesNextRun(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	got, err := f.sch.Save(aliceCtx(), s.ID, "Nouveau texte", Frequency{Kind: FreqMonthly, Hour: 8, Day: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "Nouveau texte" || got.Title != "Nouveau texte" || !got.NextRun.Equal(at(loc, 2027, 1, 5, 8, 0)) {
		t.Errorf("après Save = %+v", got)
	}
	if _, err := f.sch.Save(aliceCtx(), s.ID, "", morning); err == nil {
		t.Error("texte vide accepté")
	}
	if _, err := f.sch.Save(aliceCtx(), "absent", "x", morning); !errors.Is(err, ErrScheduleNotFound) {
		t.Errorf("Save(absent) = %v", err)
	}
	if err := f.sch.Delete(aliceCtx(), s.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.sch.List(aliceCtx()); len(l) != 0 {
		t.Error("consigne supprimée encore listée")
	}
}

func TestUnreadToday(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	f.sch.Tick(context.Background())
	unread, err := f.sch.UnreadToday(aliceCtx(), at(loc, 2026, 12, 24, 9, 0))
	if err != nil || len(unread) != 1 || unread[0].ID != s.ID {
		t.Fatalf("non lus = %+v, %v", unread, err)
	}
	// Le lendemain : ce n'est plus le résumé du jour.
	if unread, _ := f.sch.UnreadToday(aliceCtx(), at(loc, 2026, 12, 25, 6, 0)); len(unread) != 0 {
		t.Errorf("résumé d'hier signalé : %+v", unread)
	}
	f.clock.set(at(loc, 2026, 12, 24, 8, 0))
	if err := f.sch.MarkSeen(aliceCtx(), s.ID); err != nil {
		t.Fatal(err)
	}
	if unread, _ := f.sch.UnreadToday(aliceCtx(), at(loc, 2026, 12, 24, 9, 0)); len(unread) != 0 {
		t.Errorf("résumé lu encore signalé : %+v", unread)
	}
}

// Run fait un passage tout de suite (le rattrapage au démarrage), puis à
// intervalle régulier, jusqu'à l'annulation.
func TestScheduler_RunTicksAtStart(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 23, 22, 0))
	f.create(t, "Bilan", Frequency{Kind: FreqDaily, Hour: 23})
	f.clock.set(at(loc, 2026, 12, 24, 7, 0))
	f.sch.Interval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.sch.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for f.calls() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if f.calls() != 1 {
		t.Errorf("%d appels au démarrage", f.calls())
	}
}

// Une consigne planifiée suit le réglage de son propriétaire : en mode
// validation, ce qu'elle fait faire attend sa validation.
func TestScheduler_ModeValidationRetientLesActions(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	staged := changes.NewFakeChangesetStore()
	base := f.notes.Store
	committer := &changes.Committer{Staged: staged, Appliers: []changes.Applier{notes.Applier{Base: base}}}
	f.notes.Staged, f.notes.Stager = staged, &changes.Stager{Store: staged, AutoCommit: committer}
	f.sch.Service.Settings, f.sch.Service.Validation = NewFakeSettingsStore(), true
	f.runner.script = func(ctx context.Context, req Request) (Reply, error) {
		_, err := callTool(ctx, req, "create_task", `{"title":"Payer Acme"}`)
		return Reply{Text: "En attente de ta validation."}, err
	}
	s := f.create(t, "Prépare mes paiements", morning)
	if err := f.sch.Service.SetMode(aliceCtx(), ModeValidate); err != nil {
		t.Fatal(err)
	}
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	if n := f.sch.Tick(context.Background()); n != 1 {
		t.Fatalf("Tick = %d", n)
	}
	if got := f.get(t, s.ID); got.LastRun == nil || got.LastRun.Status != RunOK {
		t.Fatalf("dernière exécution = %+v", got.LastRun)
	}
	if l, _ := base.For(tenancy.Scope{Env: "envA"}).ListTasks(context.Background(), notes.TaskQuery{}); len(l) != 0 {
		t.Errorf("base = %+v, veut la tâche retenue", l)
	}
	ops, _ := staged.Pending(context.Background(), "envA", "alice")
	if len(ops) == 0 || !ops[0].Hold || ops[0].By != changes.ByAssistant {
		t.Errorf("en attente = %+v", ops)
	}
}
