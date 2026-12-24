package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Limite d'usage de Claude : message lisible dans l'assistant, bandeau tant
// qu'elle court, « Claude en pause » dans la barre latérale, tickets en
// pause affichés et reprenables.

type limitClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *limitClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *limitClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func TestAssistant_UsageLimitMessageAndBanner(t *testing.T) {
	reset := time.Now().Add(time.Hour)
	s, svc, _ := newAssistantServer(t, func(context.Context, assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{}, &usagelimit.Error{ResetAt: reset, Text: "You've hit your 5-hour limit"}
	})
	clock := &limitClock{t: time.Now()}
	s.ClaudeLimits = &usagelimit.Tracker{Now: clock.Now}
	svc.Limits = s.ClaudeLimits
	path := do(s, http.MethodPost, "/assistant", url.Values{"text": {"q"}}).Header().Get("Location")
	svc.Wait()
	resume := usagelimit.Clock(reset.Add(2 * time.Minute))
	body := do(s, http.MethodGet, path, nil).Body.String()
	if !strings.Contains(body, "Limite d&#39;usage de Claude atteinte, de nouveau disponible vers "+resume) {
		t.Errorf("message de limite absent :\n%s", body)
	}
	if strings.Contains(body, "a pas abouti") {
		t.Error("préfixe d'échec brut affiché")
	}
	for _, p := range []string{"/assistant", path} {
		if b := do(s, http.MethodGet, p, nil).Body.String(); !strings.Contains(b, "assistant-limit") {
			t.Errorf("%s : bandeau absent", p)
		}
	}
	clock.Set(reset.Add(time.Hour))
	if b := do(s, http.MethodGet, "/assistant", nil).Body.String(); strings.Contains(b, "assistant-limit") {
		t.Error("bandeau encore là après la limite")
	}
}

func TestSidebar_ShowsClaudePause(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	if strings.Contains(do(s, http.MethodGet, "/sidebar", nil).Body.String(), "Claude en pause") {
		t.Error("pause affichée sans limite")
	}
	until := time.Now().Add(time.Hour)
	s.ClaudeLimits = &usagelimit.Tracker{}
	s.ClaudeLimits.Pause(until)
	if b := do(s, http.MethodGet, "/sidebar", nil).Body.String(); !strings.Contains(b, "Claude en pause jusqu'à "+usagelimit.Clock(until)) {
		t.Errorf("pause absente de la barre latérale :\n%s", b)
	}
}

func TestBuildSidebar_PausedTicketIsRunningNotError(t *testing.T) {
	at := time.Now().Add(time.Hour)
	v := buildSidebar(time.Now(), nil, nil, nil, []tickets.Ticket{{ID: "p", Title: "En pause", Status: tickets.Paused, ResumeAt: at}}, nil)
	if len(v.Errors) != 0 {
		t.Errorf("errors = %+v", v.Errors)
	}
	found := false
	for _, r := range v.Running {
		if r.Title == "En pause" && strings.Contains(r.Detail, "En pause — reprise vers "+usagelimit.Clock(at)) {
			found = true
		}
	}
	if !found {
		t.Errorf("running = %+v", v.Running)
	}
}

func TestTickets_PausedTicketPageAndResume(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	store := tickets.NewFakeStore()
	analyst := &limitAnalyst{plan: "## Plan"}
	s.Tickets = &tickets.Manager{Store: store, Analyst: analyst}
	ctx := context.Background()
	at := time.Now().Add(time.Hour)
	now := time.Now()
	store.Create(ctx, tickets.Ticket{ID: "tp", Title: "Pause", Status: tickets.Paused, PausedStage: tickets.Analyzing, ResumeAt: at, CreatedAt: now, UpdatedAt: now})
	body := do(s, http.MethodGet, "/tickets/tp", nil).Body.String()
	for _, want := range []string{"reprise automatique vers " + usagelimit.Clock(at), `hx-post="/tickets/tp/resume"`, "Reprendre maintenant", "Annuler le ticket"} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche sans %q", want)
		}
	}
	rec := do(s, http.MethodPost, "/tickets/tp/resume", nil)
	if rec.Code >= 400 {
		t.Fatalf("resume = %d : %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tk, _, _ := store.Get(ctx, "tp"); tk.Status == tickets.PlanReady {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	tk, _, _ := store.Get(ctx, "tp")
	t.Errorf("after resume: %s", tk.Status)
}

type limitAnalyst struct{ plan string }

func (a *limitAnalyst) Analyze(ctx context.Context, req tickets.AnalysisRequest, onStep func(tickets.AgentStep)) (string, error) {
	return a.plan, nil
}
