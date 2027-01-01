package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/deploy"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
	"github.com/JulianAndrieux/Jarvis/internal/workspace"
)

// Le déployeur utilise les opérations git de workspace.Manager, commit
// contrôlé et exports compris (ticket « Sécu deploy-toctou »).
var _ deploy.Git = workspace.Manager{}

// ticketTestDeps : des dépendances sans modèle ni Claude (ClaudeBin
// inexistant) ; le test règle ensuite les options.
func ticketTestDeps(t *testing.T) ticketDeps {
	t.Helper()
	f := registerFlags(flag.NewFlagSet("x", flag.ContinueOnError))
	f.Models.LLMURL, f.Models.LLMModel = "http://l", "l"
	f.Tickets.ClaudeBin = filepath.Join(t.TempDir(), "absent-claude")
	f.Agent.ChromePath = filepath.Join(t.TempDir(), "absent-chrome")
	home := t.TempDir()
	f.resolve(home)
	exe := filepath.Join(t.TempDir(), "jarvisapp")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	lc := newLifecycle(context.Background(), lifecycleConfig{})
	t.Cleanup(func() { lc.Stop("fin du test") })
	return ticketDeps{
		F: f, Dir: t.TempDir(), Home: home, Store: tickets.NewFakeStore(), Gate: gate.New(1),
		Agents: testAgentRegistry(t), Limits: &usagelimit.Tracker{},
		Jobs: webapp.NewJobManager(webapp.NewFakeStore(), nil), Lc: lc,
		Executable: func() (string, error) { return exe, nil },
	}
}

func TestWireTickets_NoDev(t *testing.T) {
	d := ticketTestDeps(t)
	d.F.Agent.Dev = false
	w, err := wireTickets(d)
	if err != nil {
		t.Fatal(err)
	}
	m := w.Manager
	if m.Analyst == nil {
		t.Error("pas d'analyste")
	}
	if m.Developer != nil || m.Reviewer != nil || m.Workspace != nil || m.Deployer != nil {
		t.Error("développement câblé sans --agent-dev")
	}
	if w.WorktreesRoot != "" {
		t.Errorf("copies de travail : %q", w.WorktreesRoot)
	}
	if m.Claude != nil || w.SecAudit != nil {
		t.Error("Claude câblé alors qu'il est introuvable")
	}
}

func TestWireTickets_DevReviewVisual(t *testing.T) {
	d := ticketTestDeps(t)
	w, err := wireTickets(d)
	if err != nil {
		t.Fatal(err)
	}
	if w.WorktreesRoot != filepath.Join(d.Home, ".jarvis", "worktrees") {
		t.Errorf("copies de travail : %q", w.WorktreesRoot)
	}
	if mr, ok := w.Manager.Reviewer.(tickets.MultiReviewer); !ok || len(mr) != 1 {
		t.Errorf("sans Chrome : %#v", w.Manager.Reviewer)
	}

	d = ticketTestDeps(t)
	chrome := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(chrome, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	d.F.Agent.ChromePath = chrome
	w, _ = wireTickets(d)
	if mr, ok := w.Manager.Reviewer.(tickets.MultiReviewer); !ok || len(mr) != 2 {
		t.Errorf("avec Chrome : %#v", w.Manager.Reviewer)
	}

	d = ticketTestDeps(t)
	d.F.Agent.Review = false
	w, _ = wireTickets(d)
	if w.Manager.Reviewer != nil {
		t.Error("relecture sans --agent-review")
	}
}

func TestWireTickets_Deploy(t *testing.T) {
	d := ticketTestDeps(t)
	d.F.Tickets.AutoPush = false
	w, err := wireTickets(d)
	if err != nil {
		t.Fatal(err)
	}
	dep, ok := w.Manager.Deployer.(deploy.Deployer)
	if !ok {
		t.Fatalf("déployeur : %#v", w.Manager.Deployer)
	}
	if dep.MarkerPath != d.F.Agent.DeployMarker || dep.Restart == nil || dep.Smoke == nil || dep.Binary == "" {
		t.Errorf("%+v", dep)
	}
	if w.Manager.Busy == nil || w.Manager.Pusher == nil || w.Manager.AutoPush {
		t.Error("attente du calme, push ou réglage du push mal câblés")
	}

	d = ticketTestDeps(t)
	d.F.Agent.Deploy = false
	w, _ = wireTickets(d)
	if w.Manager.Deployer != nil {
		t.Error("déploiement sans --deploy")
	}
}

func TestWireTickets_Claude(t *testing.T) {
	d := ticketTestDeps(t)
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	d.F.Tickets.ClaudeBin = bin
	d.F.Tickets.DefaultAgent = "local"
	w, err := wireTickets(d)
	if err != nil {
		t.Fatal(err)
	}
	c := w.Manager.Claude
	if c == nil || c.Analyst == nil || c.Developer == nil || c.Reviewer == nil {
		t.Fatalf("agents de Claude : %+v", c)
	}
	if w.Manager.DefaultAgent != tickets.AgentKind("local") {
		t.Errorf("agent par défaut : %q", w.Manager.DefaultAgent)
	}
	if w.SecAudit == nil {
		t.Error("agent sécurité absent")
	}

	d.F.Tickets.SecurityAudit = false
	w, _ = wireTickets(d)
	if w.SecAudit != nil {
		t.Error("agent sécurité malgré --security-audit=false")
	}
}

func TestWireTickets_RetrySettings(t *testing.T) {
	d := ticketTestDeps(t)
	d.F.Tickets.Autopilot, d.F.Tickets.AutoRetry, d.F.Tickets.RetryDelay = false, 4, time.Minute
	w, _ := wireTickets(d)
	if w.Manager.Autopilot || w.Manager.AutoRetry != 4 || w.Manager.RetryDelay != time.Minute {
		t.Errorf("%v %d %s", w.Manager.Autopilot, w.Manager.AutoRetry, w.Manager.RetryDelay)
	}
}

func TestAutoRetryLine(t *testing.T) {
	if got := autoRetryLine(2, time.Minute, 10*time.Minute); !strings.Contains(got, "2 fois au plus, délai 10m0s puis doublé") {
		t.Errorf("actif : %q", got)
	}
	if got := autoRetryLine(2, 0, time.Minute); !strings.Contains(got, "(--ticket-pickup=0)") {
		t.Errorf("sans relève : %q", got)
	}
	if got := autoRetryLine(0, time.Minute, time.Minute); got != "" {
		t.Errorf("désactivé : %q", got)
	}
}
