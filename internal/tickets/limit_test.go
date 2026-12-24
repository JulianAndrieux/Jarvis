package tickets

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Vu le 20/12/2026 : un ticket a échoué en analyse sur « You've hit your
// 5-hour limit · resets 6:40pm (Europe/Luxembourg) · out of usage credits »
// et est resté en échec jusqu'à une relance à la main. Interrompu par la
// limite d'usage, un travail est mis en pause et repart seul.

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func limitErr(reset time.Time) error {
	return &usagelimit.Error{ResetAt: reset, Text: "You've hit your 5-hour limit · resets 6:40pm (Europe/Luxembourg) · out of usage credits"}
}

// seqAnalyst rend ses erreurs dans l'ordre, puis le plan.
type seqAnalyst struct {
	mu    sync.Mutex
	errs  []error
	plan  string
	calls int
}

func (a *seqAnalyst) Analyze(ctx context.Context, req AnalysisRequest, onStep func(AgentStep)) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if len(a.errs) > 0 {
		err := a.errs[0]
		a.errs = a.errs[1:]
		return "", err
	}
	return a.plan, nil
}

func (a *seqAnalyst) Calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

type seqDeveloper struct {
	mu   sync.Mutex
	errs []error
	got  []DevRequest
}

func (d *seqDeveloper) Develop(ctx context.Context, req DevRequest, onStep func(AgentStep)) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.got = append(d.got, req)
	if len(d.errs) > 0 {
		err := d.errs[0]
		d.errs = d.errs[1:]
		return "", err
	}
	return "fait", nil
}

func (d *seqDeveloper) Requests() []DevRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]DevRequest(nil), d.got...)
}

type seqReviewer struct {
	mu   sync.Mutex
	errs []error
}

func (r *seqReviewer) Review(ctx context.Context, req ReviewRequest, onStep func(AgentStep)) (ReviewResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.errs) > 0 {
		err := r.errs[0]
		r.errs = r.errs[1:]
		return ReviewResult{}, err
	}
	return ReviewResult{Approved: true, Summary: "RAS"}, nil
}

var limitStart = time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)

// limitManager : un Manager dont les tickets Claude passent par ces agents,
// à l'horloge injectée.
func limitManager(set *AgentSet) (*Manager, *FakeStore, *fakeClock) {
	clock := &fakeClock{t: limitStart}
	s := NewFakeStore()
	m := &Manager{Store: s, Analyst: &fakeAnalyst{plan: "## Plan local"}, Claude: set, Now: clock.Now,
		Limits: &usagelimit.Tracker{Now: clock.Now}}
	return m, s, clock
}

func TestManager_AnalysisHitByLimitIsPausedNotFailed(t *testing.T) {
	reset := limitStart.Add(2*time.Hour + 40*time.Minute)
	m, s, _ := limitManager(&AgentSet{Analyst: &seqAnalyst{errs: []error{limitErr(reset)}, plan: "p"}})
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "t", "", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	got := waitTicket(t, s, tk.ID, Paused)
	resume := reset.Add(2 * time.Minute)
	if got.PausedStage != Analyzing || !got.ResumeAt.Equal(resume) {
		t.Errorf("paused = %s at %v, want analyse at %v", got.PausedStage, got.ResumeAt, resume)
	}
	if !hasEvent(got, EventStatus, "Limite d'usage de Claude atteinte — reprise vers "+usagelimit.Clock(resume)) {
		t.Errorf("events = %+v", got.Events)
	}
	if hasEvent(got, EventError, "L'analyse a échoué") {
		t.Error("analysis marked as failed")
	}
	if u, ok := m.Limits.Until(); !ok || !u.Equal(resume) {
		t.Errorf("tracker = %v, %v", u, ok)
	}
}

func TestManager_UnknownResetRetriesEvery30Min(t *testing.T) {
	m, s, clock := limitManager(&AgentSet{Analyst: &seqAnalyst{errs: []error{limitErr(time.Time{}), limitErr(time.Time{})}, plan: "p"}})
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "t", "", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	got := waitTicket(t, s, tk.ID, Paused)
	if !got.ResumeAt.Equal(limitStart.Add(30 * time.Minute)) {
		t.Errorf("ResumeAt = %v, want now + 30 min", got.ResumeAt)
	}
	if !hasEvent(got, EventStatus, "inconnue") {
		t.Errorf("events = %+v", got.Events)
	}
	later := limitStart.Add(31 * time.Minute)
	clock.Set(later)
	if id, err := m.PickUp(ctx); err != nil || id != tk.ID {
		t.Fatalf("PickUp = %q, %v", id, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, _, _ = s.Get(ctx, tk.ID)
		if got.Status == Paused && got.ResumeAt.Equal(later.Add(30*time.Minute)) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("second limit: %s at %v, want paused at %v", got.Status, got.ResumeAt, later.Add(30*time.Minute))
}

func TestManager_PickUpResumesAtResetTime(t *testing.T) {
	reset := limitStart.Add(time.Hour)
	analyst := &seqAnalyst{errs: []error{limitErr(reset)}, plan: "## Plan"}
	m, s, clock := limitManager(&AgentSet{Analyst: analyst})
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "t", "", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Paused)

	clock.Set(reset.Add(time.Minute))
	if id, _ := m.PickUp(ctx); id != "" {
		t.Fatalf("PickUp before resume time = %q", id)
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Status != Paused {
		t.Fatalf("status = %s", got.Status)
	}
	clock.Set(reset.Add(2 * time.Minute))
	if id, err := m.PickUp(ctx); err != nil || id != tk.ID {
		t.Fatalf("PickUp at resume time = %q, %v", id, err)
	}
	got := waitTicket(t, s, tk.ID, PlanReady)
	if !hasEvent(got, EventStatus, "Reprise automatique après la limite d'usage de Claude") {
		t.Errorf("events = %+v", got.Events)
	}
	if got.PausedStage != "" || !got.ResumeAt.IsZero() || got.PausedFeedback != "" {
		t.Errorf("pause fields kept: %+v", got)
	}
	if analyst.Calls() != 2 {
		t.Errorf("analyst calls = %d", analyst.Calls())
	}
}

func TestManager_NoOtherClaudeTicketBeforeResume(t *testing.T) {
	reset := limitStart.Add(time.Hour)
	analyst := &seqAnalyst{errs: []error{limitErr(reset)}, plan: "## Plan"}
	m, s, clock := limitManager(&AgentSet{Analyst: analyst})
	local := &fakeAnalyst{plan: "## Local", proceed: make(chan struct{})}
	m.Analyst = local
	ctx := context.Background()
	a, _ := m.CreateFor(ctx, "A", "", "", AgentClaude)
	m.StartAnalysis(ctx, a.ID)
	waitTicket(t, s, a.ID, Paused)
	b, _ := m.CreateFor(ctx, "B", "", "", AgentClaude)
	c, _ := m.CreateFor(ctx, "C", "", "", AgentLocal)
	// B est plus ancien que C : seule la pause l'écarte.
	bt, _, _ := s.Get(ctx, b.ID)
	ct, _, _ := s.Get(ctx, c.ID)
	ct.CreatedAt = bt.CreatedAt.Add(time.Second)
	s.Update(ctx, ct)

	id, err := m.PickUp(ctx)
	if err != nil || id != c.ID {
		t.Fatalf("PickUp during the pause = %q, %v ; want the local draft", id, err)
	}
	if got, _, _ := s.Get(ctx, b.ID); got.Status != Draft {
		t.Errorf("Claude draft launched during the pause: %s", got.Status)
	}
	clock.Set(reset.Add(5 * time.Minute))
	if id, _ := m.PickUp(ctx); id != "" {
		t.Errorf("PickUp while C is active = %q", id)
	}
	close(local.proceed)
	waitTicket(t, s, c.ID, PlanReady)
	if id, _ := m.PickUp(ctx); id != a.ID {
		t.Fatalf("PickUp after the pause = %q, want the paused ticket first", id)
	}
	waitTicket(t, s, a.ID, PlanReady)
	if got, _, _ := s.Get(ctx, b.ID); got.Status != Draft {
		t.Errorf("B = %s, want still a draft", got.Status)
	}
	if id, _ := m.PickUp(ctx); id != b.ID {
		t.Errorf("PickUp then = %q, want B", id)
	}
}

func developingManager(t *testing.T, dev Developer, rev Reviewer) (*Manager, *FakeStore, *fakeClock, Ticket) {
	t.Helper()
	m, s, clock := limitManager(&AgentSet{Analyst: &seqAnalyst{plan: "## Plan"}, Developer: dev, Reviewer: rev})
	m.Workspace = &fakeWorkspace{diff: "+++ b/a.go\n+x\n+++ b/a_test.go\n+y"}
	m.Verifier = &fakeVerifier{results: []bool{true}}
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "t", "", "", AgentClaude)
	m.StartAnalysis(ctx, tk.ID)
	waitTicket(t, s, tk.ID, PlanReady)
	return m, s, clock, tk
}

func TestManager_DevelopmentHitByLimitResumesDevelopment(t *testing.T) {
	reset := limitStart.Add(time.Hour)
	dev := &seqDeveloper{errs: []error{limitErr(reset)}}
	m, s, clock, tk := developingManager(t, dev, nil)
	ctx := context.Background()
	m.ApprovePlan(ctx, tk.ID)
	got := waitTicket(t, s, tk.ID, Paused)
	if got.PausedStage != Developing {
		t.Fatalf("PausedStage = %s", got.PausedStage)
	}
	clock.Set(reset.Add(2 * time.Minute))
	if id, _ := m.PickUp(ctx); id != tk.ID {
		t.Fatalf("PickUp = %q", id)
	}
	waitTicket(t, s, tk.ID, Review)
	reqs := dev.Requests()
	if len(reqs) != 2 || reqs[0].Dir != reqs[1].Dir || reqs[1].Dir == "" {
		t.Errorf("requests = %+v, want two in the same copy", reqs)
	}
}

func TestManager_DevelopmentPauseKeepsFeedback(t *testing.T) {
	dev := &seqDeveloper{}
	m, s, _, tk := developingManager(t, dev, nil)
	ctx := context.Background()
	m.ApprovePlan(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Review)
	dev.mu.Lock()
	dev.errs = []error{limitErr(limitStart.Add(time.Hour))}
	dev.mu.Unlock()
	m.RequestChanges(ctx, tk.ID, "renomme la fonction")
	got := waitTicket(t, s, tk.ID, Paused)
	if !strings.Contains(got.PausedFeedback, "renomme la fonction") {
		t.Errorf("PausedFeedback = %q", got.PausedFeedback)
	}
	if err := m.Resume(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Review)
	reqs := dev.Requests()
	if last := reqs[len(reqs)-1]; !strings.Contains(last.Feedback, "renomme la fonction") {
		t.Errorf("feedback on resume = %q", last.Feedback)
	}
}

func TestManager_ReviewHitByLimitPausesTicket(t *testing.T) {
	for name, rev := range map[string]func() Reviewer{
		"seul": func() Reviewer { return &seqReviewer{errs: []error{limitErr(limitStart.Add(time.Hour))}} },
		"MultiReviewer": func() Reviewer {
			return MultiReviewer{&seqReviewer{errs: []error{limitErr(limitStart.Add(time.Hour))}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, s, clock, tk := developingManager(t, &seqDeveloper{}, rev())
			ctx := context.Background()
			m.ApprovePlan(ctx, tk.ID)
			got := waitTicket(t, s, tk.ID, Paused)
			if got.PausedStage != Developing || !strings.Contains(got.PausedFeedback, "intact") {
				t.Errorf("paused = %s, feedback %q", got.PausedStage, got.PausedFeedback)
			}
			if hasEvent(got, EventError, "Relecture impossible") {
				t.Error("limit reported as an impossible review")
			}
			clock.Set(limitStart.Add(time.Hour + 2*time.Minute))
			m.PickUp(ctx)
			if got := waitTicket(t, s, tk.ID, Review); got.Review == nil || !got.Review.Approved {
				t.Errorf("review = %+v", got.Review)
			}
		})
	}
}

func TestManager_RestartKeepsResumeTime(t *testing.T) {
	reset := limitStart.Add(time.Hour)
	set := &AgentSet{Analyst: &seqAnalyst{errs: []error{limitErr(reset)}, plan: "## Plan"}}
	m1, s, clock := limitManager(set)
	ctx := context.Background()
	tk, _ := m1.CreateFor(ctx, "t", "", "", AgentClaude)
	m1.StartAnalysis(ctx, tk.ID)
	before := waitTicket(t, s, tk.ID, Paused)

	m2 := &Manager{Store: s, Claude: set, Now: clock.Now, Limits: &usagelimit.Tracker{Now: clock.Now}}
	if _, err := m2.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if got.Status != Paused || !got.ResumeAt.Equal(before.ResumeAt) {
		t.Fatalf("after restart: %s at %v", got.Status, got.ResumeAt)
	}
	if u, ok := m2.Limits.Until(); !ok || !u.Equal(before.ResumeAt) {
		t.Errorf("tracker after restart = %v, %v", u, ok)
	}
	if id, _ := m2.PickUp(ctx); id != "" {
		t.Errorf("PickUp before time = %q", id)
	}
	clock.Set(before.ResumeAt)
	if id, _ := m2.PickUp(ctx); id != tk.ID {
		t.Errorf("PickUp after time = %q", id)
	}
	waitTicket(t, s, tk.ID, PlanReady)
}

func TestManager_ResumeNowAndCancelFromPause(t *testing.T) {
	reset := limitStart.Add(time.Hour)
	m, s, _ := limitManager(&AgentSet{Analyst: &seqAnalyst{errs: []error{limitErr(reset), limitErr(reset)}, plan: "## Plan"}})
	ctx := context.Background()
	tk, _ := m.CreateFor(ctx, "t", "", "", AgentClaude)
	if err := m.Resume(ctx, tk.ID); err == nil {
		t.Error("Resume of a draft: error = nil")
	}
	m.StartAnalysis(ctx, tk.ID)
	waitTicket(t, s, tk.ID, Paused)
	if err := m.Resume(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	waitTicket(t, s, tk.ID, Paused) // toujours la limite
	if err := m.Cancel(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if got.Status != Cancelled || !got.ResumeAt.IsZero() {
		t.Errorf("after cancel: %s, resume %v", got.Status, got.ResumeAt)
	}
}
