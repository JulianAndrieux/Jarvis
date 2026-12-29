package tickets

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- Relance automatique des tickets en échec ---

// testClock : horloge injectable, lue par PickUp (goroutine du test).
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// switchableAnalyst : un analyste dont l'erreur change en cours de test.
type switchableAnalyst struct {
	mu   sync.Mutex
	err  error
	plan string
	got  []AnalysisRequest
}

func (a *switchableAnalyst) Analyze(ctx context.Context, req AnalysisRequest, onStep func(AgentStep)) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, req)
	return a.plan, a.err
}

func (a *switchableAnalyst) SetErr(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.err = err
}

func (a *switchableAnalyst) Requests() []AnalysisRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]AnalysisRequest(nil), a.got...)
}

func retryManager(a Analyst) (*Manager, *FakeStore, *testClock) {
	m, s := newManager(a)
	clock := &testClock{t: time.Now()}
	m.Now = clock.Now
	m.AutoRetry = 2
	m.RetryDelay = 10 * time.Minute
	return m, s, clock
}

// seedFailed : un ticket en échec, au fil maîtrisé, dont le dernier
// événement est l'erreur à failedAt.
func seedFailed(t *testing.T, s *FakeStore, tk Ticket, failedAt time.Time, events ...Event) {
	t.Helper()
	ctx := context.Background()
	tk.Status = Failed
	if tk.Title == "" {
		tk.Title = "T " + tk.ID
	}
	if tk.CreatedAt.IsZero() {
		tk.CreatedAt = failedAt.Add(-time.Hour)
	}
	tk.UpdatedAt = failedAt
	if err := s.Create(ctx, tk); err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.At.IsZero() {
			e.At = failedAt.Add(-time.Minute)
		}
		s.AppendEvent(ctx, tk.ID, e)
	}
	s.AppendEvent(ctx, tk.ID, Event{At: failedAt, Kind: EventError, Author: AuthorAgent, Text: "L'analyse a échoué : llm down"})
}

func countErrors(tk Ticket) int {
	n := 0
	for _, e := range tk.Events {
		if e.Kind == EventError {
			n++
		}
	}
	return n
}

// waitFailedWith attend que le ticket soit en échec avec au moins n
// erreurs dans son fil (l'erreur est écrite juste après le statut).
func waitFailedWith(t *testing.T, s *FakeStore, id string, n int) Ticket {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tk, _, _ := s.Get(context.Background(), id)
		if tk.Status == Failed && countErrors(tk) >= n {
			return tk
		}
		time.Sleep(2 * time.Millisecond)
	}
	tk, _, _ := s.Get(context.Background(), id)
	t.Fatalf("ticket = %s with %d errors, want failed with %d", tk.Status, countErrors(tk), n)
	return tk
}

func retryEvent(n int, kind string) Event {
	return Event{Kind: EventStatus, Author: AuthorAgent, Text: autoRetryPrefix + " (" + string(rune('0'+n)) + "/2) : " + kind}
}

func TestAutoRetriesSinceProgress_CountsOnlyAfterLastPlanEvent(t *testing.T) {
	events := []Event{
		retryEvent(1, "analyse"),
		retryEvent(2, "analyse"),
		{Kind: EventPlan, Author: AuthorAgent, Text: "Plan proposé"},
		retryEvent(1, "développement"),
		// Un commentaire qui cite la relance ne compte pas.
		{Kind: EventComment, Author: AuthorUser, Text: autoRetryPrefix + " : pourquoi ?"},
		// Ni un événement de l'utilisateur.
		{Kind: EventStatus, Author: AuthorUser, Text: autoRetryPrefix + " (x)"},
	}
	if n := autoRetriesSinceProgress(events); n != 1 {
		t.Errorf("autoRetriesSinceProgress = %d, want 1", n)
	}
	if n := autoRetriesSinceProgress(nil); n != 0 {
		t.Errorf("autoRetriesSinceProgress(nil) = %d", n)
	}
}

func TestLastFailure_ReturnsLatestErrorEvent(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	events := []Event{
		{At: t0, Kind: EventError, Text: "premier"},
		{At: t0.Add(time.Minute), Kind: EventStatus, Text: "Tentative 1"},
		{At: t0.Add(2 * time.Minute), Kind: EventError, Text: "second", Detail: "rapport"},
		{At: t0.Add(3 * time.Minute), Kind: EventComment, Text: "commentaire"},
	}
	e, ok := lastFailure(events)
	if !ok || e.Text != "second" || e.Detail != "rapport" || !e.At.Equal(t0.Add(2*time.Minute)) {
		t.Errorf("lastFailure = %+v, %v", e, ok)
	}
	if _, ok := lastFailure(events[1:2]); ok {
		t.Error("lastFailure without error: ok = true")
	}
}

func TestManager_PickUp_RetriesFailedAnalysisAfterDelay(t *testing.T) {
	a := &switchableAnalyst{plan: "## Plan", err: errors.New("llm down")}
	m, s, clock := retryManager(a)
	ctx := context.Background()
	tk, _ := m.Create(ctx, "T", "b", "")
	m.StartAnalysis(ctx, tk.ID)
	failed := waitFailedWith(t, s, tk.ID, 1)
	at, _ := lastFailure(failed.Events)
	a.SetErr(nil)

	clock.Set(at.At.Add(9 * time.Minute))
	if id, err := m.PickUp(ctx); id != "" || err != nil {
		t.Fatalf("PickUp before the delay = %q, %v", id, err)
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Status != Failed {
		t.Fatalf("status before the delay = %s", got.Status)
	}

	clock.Set(at.At.Add(10 * time.Minute))
	id, err := m.PickUp(ctx)
	if err != nil || id != tk.ID {
		t.Fatalf("PickUp after the delay = %q, %v", id, err)
	}
	done := waitTicket(t, s, tk.ID, PlanReady)
	if !hasEvent(done, EventStatus, "Relance automatique (1/2) : analyse") {
		t.Errorf("events lack the automatic retry: %+v", done.Events)
	}
	if n := len(a.Requests()); n != 2 {
		t.Errorf("analyst calls = %d, want 2", n)
	}
}

func TestManager_PickUp_RetriesDevelopmentWhenBranchExists(t *testing.T) {
	a := &fakeAnalyst{plan: "p"}
	m, s, clock := retryManager(a)
	dev := &fakeDeveloper{summaries: []string{"corrigé"}}
	m.Developer, m.Workspace, m.Verifier = dev, &fakeWorkspace{diff: "+x"}, &fakeVerifier{results: []bool{true}}
	ctx := context.Background()
	failedAt := clock.Now().Add(-time.Hour)
	s.Create(ctx, Ticket{ID: "d1", Title: "T", Status: Failed, Plan: "## Plan", Branch: "ticket/d1", CreatedAt: failedAt.Add(-time.Hour), UpdatedAt: failedAt})
	s.AppendEvent(ctx, "d1", Event{At: failedAt, Kind: EventError, Author: AuthorAgent, Text: "Vérification finale en échec", Detail: "--- FAIL: TestSince"})

	id, err := m.PickUp(ctx)
	if err != nil || id != "d1" {
		t.Fatalf("PickUp = %q, %v", id, err)
	}
	done := waitTicket(t, s, "d1", Review)
	if len(a.Requests()) != 0 {
		t.Error("the analysis was rerun instead of the development")
	}
	reqs := dev.Requests()
	if len(reqs) != 1 {
		t.Fatalf("developer calls = %d, want 1", len(reqs))
	}
	fb := reqs[0].Feedback
	for _, want := range []string{"Relance automatique après un échec", "Vérification finale en échec", "TestSince"} {
		if !strings.Contains(fb, want) {
			t.Errorf("feedback %q lacks %q", fb, want)
		}
	}
	if !hasEvent(done, EventStatus, "Relance automatique (1/2) : développement") {
		t.Errorf("events lack the automatic retry: %+v", done.Events)
	}
}

func TestManager_PickUp_RetryBudgetAndBackoff(t *testing.T) {
	a := &switchableAnalyst{err: errors.New("toujours en panne")}
	m, s, clock := retryManager(a)
	ctx := context.Background()
	t0 := clock.Now().Add(-time.Hour)
	seedFailed(t, s, Ticket{ID: "b1"}, t0)

	clock.Set(t0.Add(10 * time.Minute))
	if id, _ := m.PickUp(ctx); id != "b1" {
		t.Fatalf("first retry = %q", id)
	}
	tk := waitFailedWith(t, s, "b1", 2)
	f2, _ := lastFailure(tk.Events)

	clock.Set(f2.At.Add(19 * time.Minute))
	if id, _ := m.PickUp(ctx); id != "" {
		t.Fatalf("second retry before 20 min = %q", id)
	}
	clock.Set(f2.At.Add(20 * time.Minute))
	if id, _ := m.PickUp(ctx); id != "b1" {
		t.Fatalf("second retry at 20 min = %q", id)
	}
	tk = waitFailedWith(t, s, "b1", 3)
	if !hasEvent(tk, EventStatus, "Relance automatique (2/2)") {
		t.Errorf("events lack the second retry: %+v", tk.Events)
	}

	f3, _ := lastFailure(tk.Events)
	clock.Set(f3.At.Add(10 * time.Hour))
	before := len(tk.Events)
	if id, err := m.PickUp(ctx); id != "" || err != nil {
		t.Errorf("retry beyond the budget = %q, %v", id, err)
	}
	if got, _, _ := s.Get(ctx, "b1"); len(got.Events) != before || got.Status != Failed {
		t.Errorf("exhausted ticket changed: %s, %d events (was %d)", got.Status, len(got.Events), before)
	}
	if n := len(a.Requests()); n != 2 {
		t.Errorf("analyst calls = %d, want 2", n)
	}
}

func TestManager_PickUp_RetryBudgetResetsAfterProgress(t *testing.T) {
	m, s, clock := retryManager(&fakeAnalyst{plan: "p"})
	dev := &fakeDeveloper{summaries: []string{"ok"}}
	m.Developer, m.Workspace, m.Verifier = dev, &fakeWorkspace{diff: "+x"}, &fakeVerifier{results: []bool{true}}
	failedAt := clock.Now().Add(-time.Hour)
	seedFailed(t, s, Ticket{ID: "r1", Plan: "## Plan", Branch: "ticket/r1"}, failedAt,
		Event{Kind: EventError, Text: "a"}, retryEvent(1, "analyse"),
		Event{Kind: EventError, Text: "b"}, retryEvent(2, "analyse"),
		Event{Kind: EventPlan, Author: AuthorAgent, Text: "Plan proposé"},
	)
	if id, err := m.PickUp(context.Background()); id != "r1" || err != nil {
		t.Fatalf("PickUp after progress = %q, %v", id, err)
	}
	done := waitTicket(t, s, "r1", Review)
	if !hasEvent(done, EventStatus, "Relance automatique (1/2) : développement") {
		t.Errorf("events: %+v", done.Events)
	}
}

func TestManager_PickUp_RetryRedoesRevisionWithFeedback(t *testing.T) {
	a := &fakeAnalyst{plan: "## Plan révisé"}
	m, s, clock := retryManager(a)
	failedAt := clock.Now().Add(-time.Hour)
	seedFailed(t, s, Ticket{ID: "v1", Plan: "## Ancien plan"}, failedAt,
		Event{At: failedAt.Add(-3 * time.Minute), Kind: EventComment, Author: AuthorUser, Text: "trop vague"},
		Event{At: failedAt.Add(-2 * time.Minute), Kind: EventPlan, Author: AuthorAgent, Text: "Plan proposé"},
		Event{At: failedAt.Add(-time.Minute), Kind: EventComment, Author: AuthorUser, Text: "ajoute les tests"},
	)
	if id, err := m.PickUp(context.Background()); id != "v1" || err != nil {
		t.Fatalf("PickUp = %q, %v", id, err)
	}
	waitTicket(t, s, "v1", PlanReady)
	req := a.Requests()[0]
	if req.PreviousPlan != "## Ancien plan" || !strings.Contains(req.Feedback, "ajoute les tests") || strings.Contains(req.Feedback, "trop vague") {
		t.Errorf("revision request = %+v", req)
	}
}

func TestManager_PickUp_NoRetryWhenDisabledOrIneligible(t *testing.T) {
	ctx := context.Background()
	check := func(name string, m *Manager, s *FakeStore, id string) {
		t.Helper()
		before, _, _ := s.Get(ctx, id)
		if got, err := m.PickUp(ctx); got != "" || err != nil {
			t.Errorf("%s: PickUp = %q, %v", name, got, err)
		}
		after, _, _ := s.Get(ctx, id)
		if after.Status != Failed || len(after.Events) != len(before.Events) {
			t.Errorf("%s: ticket changed (%s, %d events)", name, after.Status, len(after.Events))
		}
	}

	m, s, clock := retryManager(&fakeAnalyst{plan: "p"})
	m.AutoRetry = 0
	seedFailed(t, s, Ticket{ID: "x"}, clock.Now().Add(-time.Hour))
	check("disabled", m, s, "x")

	m, s, clock = retryManager(&fakeAnalyst{plan: "p"})
	seedFailed(t, s, Ticket{ID: "c", Agent: AgentClaude}, clock.Now().Add(-time.Hour))
	check("claude without Claude", m, s, "c")

	m, s, clock = retryManager(&fakeAnalyst{plan: "p"})
	seedFailed(t, s, Ticket{ID: "w", Plan: "p", Branch: "ticket/w"}, clock.Now().Add(-time.Hour))
	check("branch without development", m, s, "w")
}

func TestManager_PickUp_RetryWaitsForActiveTicketAndPrefersFailedOverDrafts(t *testing.T) {
	a := &fakeAnalyst{plan: "p", proceed: make(chan struct{})}
	m, s, clock := retryManager(a)
	ctx := context.Background()
	now := clock.Now()
	s.Create(ctx, Ticket{ID: "draft", Title: "D", Status: Draft, CreatedAt: now.Add(-5 * time.Hour)})
	seedFailed(t, s, Ticket{ID: "f1", CreatedAt: now.Add(-3 * time.Hour)}, now.Add(-time.Hour))
	seedFailed(t, s, Ticket{ID: "f2", CreatedAt: now.Add(-2 * time.Hour)}, now.Add(-time.Hour))
	s.Create(ctx, Ticket{ID: "active", Title: "A", Status: Analyzing, CreatedAt: now.Add(-6 * time.Hour)})

	if id, _ := m.PickUp(ctx); id != "" {
		t.Fatalf("PickUp while a ticket is active = %q", id)
	}
	act, _, _ := s.Get(ctx, "active")
	act.Status = Deployed
	s.Update(ctx, act)

	for _, want := range []string{"f1", "f2", "draft"} {
		id, err := m.PickUp(ctx)
		if err != nil || id != want {
			t.Fatalf("PickUp = %q, %v, want %s", id, err, want)
		}
		if id, _ := m.PickUp(ctx); id != "" {
			t.Fatalf("PickUp while %s is active = %q", want, id)
		}
		a.proceed <- struct{}{}
		waitTicket(t, s, want, PlanReady)
		m.Cancel(ctx, want) // le plan qui attend une validation tient la file
	}
}

func TestManager_RetryFailedAfterRestartInterruption(t *testing.T) {
	m, s, clock := retryManager(&fakeAnalyst{plan: "p"})
	dev := &fakeDeveloper{summaries: []string{"repris"}}
	m.Developer, m.Workspace, m.Verifier = dev, &fakeWorkspace{diff: "+x"}, &fakeVerifier{results: []bool{true}}
	ctx := context.Background()
	s.Create(ctx, Ticket{ID: "o1", Title: "T", Status: Developing, Plan: "## Plan", Branch: "ticket/o1", CreatedAt: time.Now().Add(-time.Hour)})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	waitFailedWith(t, s, "o1", 1)

	if id, _ := m.PickUp(ctx); id != "" {
		t.Fatalf("PickUp right after the restart = %q", id)
	}
	clock.Set(time.Now().Add(10*time.Minute + time.Second))
	if id, err := m.PickUp(ctx); id != "o1" || err != nil {
		t.Fatalf("PickUp after the delay = %q, %v", id, err)
	}
	waitTicket(t, s, "o1", Review)
	if reqs := dev.Requests(); len(reqs) != 1 || !strings.Contains(reqs[0].Feedback, "redémarrage") {
		t.Errorf("developer requests = %+v", reqs)
	}
}

func TestManager_NextAutoRetry(t *testing.T) {
	m, s, _ := retryManager(&fakeAnalyst{plan: "p"})
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	seedFailed(t, s, Ticket{ID: "n1"}, t0, Event{Kind: EventError, Text: "x"}, retryEvent(1, "analyse"))
	tk, _, _ := s.Get(ctx, "n1")
	at, n, ok := m.NextAutoRetry(tk)
	if !ok || n != 2 || !at.Equal(t0.Add(20*time.Minute)) {
		t.Errorf("NextAutoRetry = %v, %d, %v; want %v, 2, true", at, n, ok, t0.Add(20*time.Minute))
	}

	seedFailed(t, s, Ticket{ID: "n2"}, t0, retryEvent(1, "analyse"), retryEvent(2, "analyse"))
	tk2, _, _ := s.Get(ctx, "n2")
	if _, _, ok := m.NextAutoRetry(tk2); ok {
		t.Error("exhausted budget: ok = true")
	}

	notFailed := tk
	notFailed.Status = PlanReady
	if _, _, ok := m.NextAutoRetry(notFailed); ok {
		t.Error("not failed: ok = true")
	}

	m.AutoRetry = 0
	if _, _, ok := m.NextAutoRetry(tk); ok {
		t.Error("disabled: ok = true")
	}
}

// Sans erreur dans le fil, le délai part de la dernière mise à jour.
func TestManager_NextAutoRetry_WithoutErrorUsesUpdatedAt(t *testing.T) {
	m, _, _ := retryManager(&fakeAnalyst{plan: "p"})
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at, n, ok := m.NextAutoRetry(Ticket{ID: "u", Status: Failed, UpdatedAt: t0})
	if !ok || n != 1 || !at.Equal(t0.Add(10*time.Minute)) {
		t.Errorf("NextAutoRetry = %v, %d, %v", at, n, ok)
	}
}
