package tickets

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// pausedTicket : un ticket Claude mis en pause directement dans le store.
func pausedTicket(t *testing.T, m *Manager, s *FakeStore, title string, stage Status, at time.Time) Ticket {
	t.Helper()
	ctx := context.Background()
	tk, err := m.CreateFor(ctx, title, "", "", AgentClaude)
	if err != nil {
		t.Fatal(err)
	}
	tk, _, _ = s.Get(ctx, tk.ID)
	tk.Status, tk.PausedStage, tk.ResumeAt = Paused, stage, at
	if err := s.Update(ctx, tk); err != nil {
		t.Fatal(err)
	}
	return tk
}

// La boucle de relève ne se raccourcit que vers une reprise future : une
// reprise passée mais impossible (autre ticket actif) la faisait tourner
// chaque seconde.
func TestLoopWait_IgnoresPastResumeTimes(t *testing.T) {
	now := limitStart
	interval := 5 * time.Minute
	cases := []struct {
		name   string
		paused []time.Time
		want   time.Duration
	}{
		{"aucune pause", nil, interval},
		{"reprise passée", []time.Time{now.Add(-time.Hour)}, interval},
		{"reprise proche", []time.Time{now.Add(-time.Hour), now.Add(time.Minute)}, time.Minute},
		{"reprise lointaine", []time.Time{now.Add(time.Hour)}, interval},
		{"reprise imminente", []time.Time{now.Add(10 * time.Millisecond)}, time.Second},
	}
	for _, c := range cases {
		var ts []Ticket
		for _, at := range c.paused {
			ts = append(ts, Ticket{Status: Paused, ResumeAt: at})
		}
		if got := loopWait(interval, ts, now); got != c.want {
			t.Errorf("%s: loopWait = %v, want %v", c.name, got, c.want)
		}
	}
}

// Un ticket arrivé à son heure qui ne peut plus reprendre (développement
// plus configuré) sort de la boucle : en échec, avec la raison.
func TestManager_UnresumableTicketFailsInsteadOfLooping(t *testing.T) {
	m, s, _ := limitManager(&AgentSet{Analyst: &seqAnalyst{plan: "p"}, Developer: &seqDeveloper{}})
	ctx := context.Background()
	tk := pausedTicket(t, m, s, "t", Developing, limitStart.Add(-time.Minute)) // pas de Workspace
	if _, err := m.PickUp(ctx); err == nil {
		t.Error("PickUp: error = nil, want the reason once")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if got.Status != Failed || !hasEvent(got, EventError, "Reprise impossible") {
		t.Fatalf("status = %s, events %+v", got.Status, got.Events)
	}
	if id, err := m.PickUp(ctx); err != nil || id != "" {
		t.Errorf("second PickUp = %q, %v ; want nothing", id, err)
	}
}

var errStoreDown = errors.New("store indisponible")

// failResumeStore refuse l'écriture qui sort un ticket de la pause.
type failResumeStore struct{ *FakeStore }

func (s failResumeStore) Update(ctx context.Context, t Ticket) error {
	if t.Status != Paused {
		return errStoreDown
	}
	return s.FakeStore.Update(ctx, t)
}

// Une reprise qui échoue sur une erreur passagère est repoussée de 30 min,
// pas retentée à chaque tour.
func TestManager_ResumeFailureIsPostponed(t *testing.T) {
	m, s, _ := limitManager(&AgentSet{Analyst: &seqAnalyst{plan: "p"}})
	ctx := context.Background()
	tk := pausedTicket(t, m, s, "t", Analyzing, limitStart.Add(-time.Minute))
	m.Store = failResumeStore{s}
	if _, err := m.PickUp(ctx); err == nil {
		t.Error("PickUp: error = nil")
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if got.Status != Paused || !got.ResumeAt.Equal(limitStart.Add(usagelimit.RetryUnknown)) {
		t.Fatalf("after a failed resume: %s at %v", got.Status, got.ResumeAt)
	}
	if id, err := m.PickUp(ctx); err != nil || id != "" {
		t.Errorf("PickUp right after = %q, %v ; want nothing", id, err)
	}
}

// Deux reprises simultanées (bouton et relève) : une seule passe.
func TestManager_ResumeIsSerialized(t *testing.T) {
	analyst := &seqAnalyst{plan: "## Plan"}
	m, s, _ := limitManager(&AgentSet{Analyst: analyst})
	ctx := context.Background()
	tk := pausedTicket(t, m, s, "t", Analyzing, limitStart.Add(time.Hour))
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m.Resume(ctx, tk.ID) == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	waitTicket(t, s, tk.ID, PlanReady)
	if ok != 1 || analyst.Calls() != 1 {
		t.Errorf("resumes accepted = %d, analyses = %d ; want 1 and 1", ok, analyst.Calls())
	}
}

// Reprendre un ticket ne lève pas la pause des autres.
func TestManager_ResumeKeepsOtherPauses(t *testing.T) {
	m, s, _ := limitManager(&AgentSet{Analyst: &seqAnalyst{plan: "## Plan"}})
	ctx := context.Background()
	a := pausedTicket(t, m, s, "A", Analyzing, limitStart.Add(time.Hour))
	b := pausedTicket(t, m, s, "B", Analyzing, limitStart.Add(3*time.Hour))
	m.Limits.Pause(b.ResumeAt)
	if err := m.Resume(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if u, ok := m.Limits.Until(); !ok || !u.Equal(b.ResumeAt) {
		t.Errorf("tracker = %v, %v ; want B's resume time", u, ok)
	}
	waitTicket(t, s, a.ID, PlanReady)
	if err := m.Resume(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Limits.Until(); ok {
		t.Error("tracker still paused with no ticket left in pause")
	}
}
