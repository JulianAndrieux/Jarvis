package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Audit SEC-05 : sans authentification, rien n'est mis en service ni
// poussé sans validation.
func TestDeployHold(t *testing.T) {
	if h := deployHold(true, false); h != "" {
		t.Errorf("with auth: %q, want none", h)
	}
	h := deployHold(false, false)
	for _, want := range []string{"authentification désactivée", "oauth.json"} {
		if !strings.Contains(h, want) {
			t.Errorf("hold %q lacks %q", h, want)
		}
	}
}

func TestAutopilotStartupLine(t *testing.T) {
	hold := deployHold(false, false)
	for _, c := range []struct {
		autopilot, push bool
		hold            string
		want, not       []string
	}{
		{true, true, "", []string{"pilote automatique des tickets activé", "GitHub"}, []string{"ATTENTION"}},
		{true, false, "", []string{"pilote automatique des tickets activé"}, []string{"GitHub", "ATTENTION"}},
		{true, true, hold, []string{"ATTENTION", hold, "Mettre en service"}, nil},
		{false, true, hold, []string{"ATTENTION"}, nil},
	} {
		got := autopilotStartupLine(c.autopilot, c.push, c.hold)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: %q lacks %q", c, got, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(got, n) {
				t.Errorf("%+v: %q contains %q", c, got, n)
			}
		}
	}
	if got := autopilotStartupLine(false, false, hold); got != "" {
		t.Errorf("nothing automatic: %q", got)
	}
	if got := autopilotStartupLine(false, false, ""); got != "" {
		t.Errorf("nothing automatic: %q", got)
	}
}

func TestTicketsPage_SaysDeploymentWaitsWithoutAuth(t *testing.T) {
	s, _ := newTicketServer(t, "p")
	s.Tickets.DeployHold = deployHold(false, false)
	body := get(t, s, "/tickets").Body.String()
	if !strings.Contains(body, "authentification désactivée") || !strings.Contains(body, "warn-box") {
		t.Error("tickets page does not say deployment waits without auth")
	}
	s.Tickets.DeployHold = ""
	if body := get(t, s, "/tickets").Body.String(); strings.Contains(body, "authentification désactivée") {
		t.Error("banner shown with authentication")
	}
}

func TestTicketPage_ReviewSaysItWaitsForValidation(t *testing.T) {
	s, store := newTicketServer(t, "p")
	s.Tickets.DeployHold = deployHold(false, false)
	store.Create(context.Background(), tickets.Ticket{ID: "r1", Title: "T", Status: tickets.Review, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/r1").Body.String()
	if !strings.Contains(body, "attend ta validation") || !strings.Contains(body, `hx-post="/tickets/r1/accept"`) {
		t.Error("review page does not say it waits for validation")
	}
}

func TestTicketPage_ManualPushWithHold(t *testing.T) {
	s, store := newTicketServer(t, "p")
	s.Tickets.Pusher = &stubPusher{}
	s.Unpushed = func(context.Context) ([]string, error) { return []string{"abc1234 x"}, nil }
	store.Create(context.Background(), tickets.Ticket{ID: "d1", Title: "T", Status: tickets.Deployed, CreatedAt: time.Now()})
	if strings.Contains(get(t, s, "/tickets/d1").Body.String(), "/push") {
		t.Error("push offered with authentication and no failure")
	}
	s.Tickets.DeployHold = deployHold(false, false)
	body := get(t, s, "/tickets/d1").Body.String()
	if !strings.Contains(body, `hx-post="/tickets/d1/push"`) || !strings.Contains(body, "envoi vers GitHub se fait à la main") {
		t.Error("manual push not offered without authentication")
	}
}

// La retenue ne se lève que par un choix explicite : le fichier.
func TestDeployWaived_OnlyByTheFile(t *testing.T) {
	dir := t.TempDir()
	if deployWaived(dir) || deployWaived("") {
		t.Fatal("waived without the file")
	}
	path := filepath.Join(dir, deployWithoutAuthFile)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if deployWaived(dir) {
		t.Error("waived by a directory")
	}
	os.Remove(path)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !deployWaived(dir) {
		t.Error("not waived with the file")
	}
	if h := deployHold(false, true); h != "" {
		t.Errorf("waived: %q, want none", h)
	}
}
