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
	store.Create(context.Background(), tickets.Ticket{ID: "r1", Title: "T", Status: tickets.Review, Diff: sampleDiff, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/r1").Body.String()
	if !strings.Contains(body, "attend ta validation") || !strings.Contains(body, `hx-post="/tickets/r1/accept"`) {
		t.Error("review page does not say it waits for validation")
	}
}

// Sécu validation-deploiement-sans-diff-visible : « Mettre en service »
// ne se clique pas sans voir le diff, la relecture et la vérification.
func TestTicketPage_ReviewUnderHoldShowsDiffBeforeAccept(t *testing.T) {
	s, store := newTicketServer(t, "p")
	s.Tickets.DeployHold = deployHold(false, false)
	store.Create(context.Background(), tickets.Ticket{ID: "r1", Title: "T", Status: tickets.Review, CreatedAt: time.Now(),
		Diff: sampleDiff, Report: "ok  github.com/x RAPPORT-VERIF", Branch: "ticket/r1",
		Review: &tickets.ReviewResult{Approved: true, Summary: "RELECTURE <b>ok</b>",
			Issues: []tickets.ReviewIssue{{File: "internal/webapp/store.go", Line: 12, Severity: "mineur", Message: "nom <i>x</i>"}}}})
	body := get(t, s, "/tickets/r1").Body.String()
	for _, want := range []string{`class="diff-file"`, "internal/webapp/store.go", "&lt;script&gt;alert(1)&lt;/script&gt;",
		"RAPPORT-VERIF", "RELECTURE &lt;b&gt;ok&lt;/b&gt;", "nom &lt;i&gt;x&lt;/i&gt;", "store.go:12", "Relecture : approuvé",
		`hx-post="/tickets/r1/accept"`} {
		if !strings.Contains(body, want) {
			t.Errorf("review page lacks %q", want)
		}
	}
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<b>ok</b>") {
		t.Error("model text not escaped")
	}
	if d, a := strings.Index(body, `class="diff-file"`), strings.Index(body, `hx-post="/tickets/r1/accept"`); d < 0 || a < 0 || d > a {
		t.Errorf("diff (%d) must come before the accept button (%d)", d, a)
	}
}

func TestTicketPage_ReviewWithoutDiffOffersNoAccept(t *testing.T) {
	s, store := newTicketServer(t, "p")
	s.Tickets.DeployHold = deployHold(false, false)
	store.Create(context.Background(), tickets.Ticket{ID: "r2", Title: "T", Status: tickets.Review, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/r2").Body.String()
	if strings.Contains(body, "/tickets/r2/accept") {
		t.Error("accept offered without a visible diff")
	}
	if !strings.Contains(body, "Diff introuvable") || !strings.Contains(body, "warn-box") {
		t.Error("missing diff not reported")
	}
	if !strings.Contains(body, `hx-post="/tickets/r2/cancel"`) {
		t.Error("cancel not offered")
	}
}

func TestTicketPage_ReviewFlagsSensitiveFiles(t *testing.T) {
	s, store := newTicketServer(t, "p")
	diff := "diff --git a/go.mod b/go.mod\n--- a/go.mod\n+++ b/go.mod\n@@ -1 +1 @@\n-x\n+y\n" +
		"diff --git a/internal/deploy/deploy.go b/internal/deploy/deploy.go\n--- a/internal/deploy/deploy.go\n+++ b/internal/deploy/deploy.go\n@@ -1 +1 @@\n-x\n+y\n"
	store.Create(context.Background(), tickets.Ticket{ID: "r3", Title: "T", Status: tickets.Review, Diff: diff, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/r3").Body.String()
	if strings.Count(body, `class="file-sensitive"`) != 2 {
		t.Errorf("want 2 sensitive files flagged, got %d", strings.Count(body, `class="file-sensitive"`))
	}
	if !strings.Contains(body, "fichiers sensibles : go.mod, internal/deploy/deploy.go") {
		t.Error("sensitive files not announced")
	}
	store.Create(context.Background(), tickets.Ticket{ID: "r4", Title: "T", Status: tickets.Review, Diff: sampleDiff, CreatedAt: time.Now()})
	if strings.Contains(get(t, s, "/tickets/r4").Body.String(), `class="file-sensitive"`) {
		t.Error("ordinary files flagged as sensitive")
	}
}

func TestTicketPage_ReviewClippedDiffSaysSo(t *testing.T) {
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "r5", Title: "T", Status: tickets.Review, Diff: sampleDiff + "\n…", Branch: "ticket/r5", CreatedAt: time.Now()})
	body := get(t, s, "/tickets/r5").Body.String()
	if !strings.Contains(body, "Diff tronqué") || !strings.Contains(body, "ticket/r5") {
		t.Error("clipped diff not reported")
	}
}

// Ticket « Sécu fichiers-sensibles-masques-par-diff-tronque » : un fichier
// sensible passé après la coupure reste annoncé, et la mise en service
// demande une confirmation explicite.
func TestTicketPage_ClippedDiffShowsHiddenSensitiveFiles(t *testing.T) {
	s, store := newTicketServer(t, "p")
	files := append(tickets.ChangedFiles(sampleDiff), "internal/sandbox/policy.go")
	store.Create(context.Background(), tickets.Ticket{ID: "c1", Title: "T", Status: tickets.Review, Diff: sampleDiff + "\n…",
		ChangedFiles: files, Branch: "ticket/c1", CreatedAt: time.Now()})
	body := get(t, s, "/tickets/c1").Body.String()
	for _, want := range []string{"fichiers sensibles : internal/sandbox/policy.go", "absent du diff affiché", "Diff tronqué",
		`hx-post="/tickets/c1/accept?clipped=1"`, "hx-confirm=", "ticket/c1"} {
		if !strings.Contains(body, want) {
			t.Errorf("clipped review page lacks %q", want)
		}
	}
	if strings.Contains(body, `hx-post="/tickets/c1/accept"`) {
		t.Error("plain accept offered for a clipped diff")
	}
}

func TestTicketAccept_ClippedWithoutConfirmationRefused(t *testing.T) {
	s, store := newTicketServer(t, "p")
	ctx := context.Background()
	store.Create(ctx, tickets.Ticket{ID: "c2", Title: "T", Status: tickets.Review, Diff: sampleDiff + "\n…", CreatedAt: time.Now()})
	if rec := postForm(t, s, "/tickets/c2/accept", nil); rec.Code != 409 {
		t.Errorf("unconfirmed clipped accept: %d, want 409", rec.Code)
	}
	if got, _, _ := store.Get(ctx, "c2"); got.Status != tickets.Review {
		t.Errorf("status = %s, want review", got.Status)
	}
	if rec := postForm(t, s, "/tickets/c2/accept?clipped=1", nil); rec.Code != 200 {
		t.Errorf("confirmed clipped accept: %d, want 200", rec.Code)
	}
	if got, _, _ := store.Get(ctx, "c2"); got.Status != tickets.Accepted {
		t.Errorf("status = %s, want accepted", got.Status)
	}
	store.Create(ctx, tickets.Ticket{ID: "c3", Title: "T", Status: tickets.Review, CreatedAt: time.Now()})
	if rec := postForm(t, s, "/tickets/c3/accept?clipped=1", nil); rec.Code != 409 {
		t.Errorf("accept without diff: %d, want 409", rec.Code)
	}
}

func TestTicketPage_ReviewWithoutReviewer(t *testing.T) {
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "r6", Title: "T", Status: tickets.Review, Diff: sampleDiff, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/r6").Body.String()
	if !strings.Contains(body, "Pas de relecture") {
		t.Error("missing review not reported")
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
