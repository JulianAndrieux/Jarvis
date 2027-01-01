package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

func TestModuleRoot(t *testing.T) {
	dir := t.TempDir()
	if _, err := moduleRoot(dir); err == nil || !strings.Contains(err.Error(), "pas de go.mod dans") {
		t.Errorf("sans go.mod : %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := moduleRoot(dir); err != nil || got != dir {
		t.Errorf("%q %v", got, err)
	}
	// Vide : le répertoire courant (cmd/jarvisapp n'a pas de go.mod).
	if _, err := moduleRoot(""); err == nil {
		t.Error("répertoire courant sans go.mod accepté")
	}
}

func TestTicketLoopKind(t *testing.T) {
	if got := ticketLoopKind(time.Minute, &tickets.Manager{}); got != "pickup" {
		t.Errorf("avec relève : %q", got)
	}
	if got := ticketLoopKind(0, &tickets.Manager{Claude: &tickets.AgentSet{}}); got != "resumes" {
		t.Errorf("Claude sans relève : %q", got)
	}
	if got := ticketLoopKind(0, &tickets.Manager{Developer: &agent.Developer{}}); got != "resumes" {
		t.Errorf("développeur sans relève : %q", got)
	}
	if got := ticketLoopKind(0, &tickets.Manager{}); got != "" {
		t.Errorf("sans agent : %q", got)
	}
}

func TestNewServer(t *testing.T) {
	deps := serverDeps{NotesStore: notes.NewFakeStore(), Projects: projects.NewFakeStore(), Tickets: &tickets.Manager{}}
	srv, err := newServer(deps)
	if err != nil {
		t.Fatal(err)
	}
	if srv.Cameras != nil || srv.Notify != nil || deps.Tickets.OnStatus != nil {
		t.Error("caméras ou notifications câblées sans configuration")
	}
	if srv.Notes == nil || srv.Projects == nil {
		t.Error("notes ou projets absents")
	}

	deps.CamerasURL = "http://127.0.0.1:1984"
	deps.Notifier = &notify.Service{Store: notify.NewFakeStore()}
	srv, err = newServer(deps)
	if err != nil {
		t.Fatal(err)
	}
	if srv.Cameras == nil || srv.Notify == nil || deps.Tickets.OnStatus == nil {
		t.Error("caméras ou notifications absentes")
	}

	deps.CamerasURL = "://pas une adresse"
	if _, err := newServer(deps); err == nil {
		t.Error("adresse des caméras invalide acceptée")
	}
}

func TestAttachInfra_NoNilPointerInInterfaces(t *testing.T) {
	f := registerFlags(flag.NewFlagSet("x", flag.ContinueOnError))
	f.Agent.Dev, f.Monitor.On = false, false
	lc := newLifecycle(context.Background(), lifecycleConfig{})
	defer lc.Stop("fin du test")
	srv := &Server{}
	attachInfra(lc, srv, infraDeps{F: f, Home: t.TempDir(), ModuleDir: t.TempDir()})
	if srv.DBSync != nil || srv.Backups != nil || srv.FullBackups != nil {
		t.Error("pointeur nil dans une interface : l'Admin le croirait actif")
	}
	if srv.Unpushed != nil {
		t.Error("commits non poussés sans --agent-dev")
	}
	if srv.SysMon != nil {
		t.Error("supervision malgré --monitor=false")
	}
}
