package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/parsing"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/watch"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

func TestNewJobManager_Wiring(t *testing.T) {
	sb := sandboxSetup{}
	jobs, hooks := newJobManager(jobDeps{
		Store: webapp.NewFakeStore(), Folders: webapp.NewFakeFolderStore(), Sandbox: sb,
		Docs: documentFlags{WorkDir: "/w", IndexConcurrency: 2},
	})
	if hooks == nil || jobs.OnFinish == nil {
		t.Fatal("crochets de fin absents")
	}
	if jobs.OnProcessed != nil {
		t.Error("OnProcessed posé sans notifications")
	}
	conv, ok := jobs.Converter.(*formats.LocalConverter)
	if !ok || conv.Sandbox != sb.SB {
		t.Errorf("convertisseur : %#v", jobs.Converter)
	}
	idx, ok := jobs.IndexConverter.(*formats.LocalConverter)
	if !ok || idx.ProfileDir != filepath.Join(os.TempDir(), "jarvis-libreoffice-bulk") {
		t.Errorf("convertisseur de l'import en masse : %#v", jobs.IndexConverter)
	}
	if jobs.WorkDir != "/w" || jobs.IndexConcurrency != 2 || jobs.Indexer == nil || jobs.Folders == nil {
		t.Errorf("réglages : %q %d", jobs.WorkDir, jobs.IndexConcurrency)
	}
	if _, ok := jobs.Renderer.(parsing.PdftoppmRenderer); !ok {
		t.Errorf("rendu : %#v", jobs.Renderer)
	}

	withNotify, _ := newJobManager(jobDeps{Store: webapp.NewFakeStore(), Notifier: &notify.Service{Store: notify.NewFakeStore()}})
	if withNotify.OnProcessed == nil {
		t.Error("OnProcessed absent avec les notifications")
	}
}

func TestNewJobManager_OutDirHook(t *testing.T) {
	out := t.TempDir()
	jobs, _ := newJobManager(jobDeps{Store: webapp.NewFakeStore(), Docs: documentFlags{OutDir: out}})
	jobs.OnFinish(webapp.Job{Status: webapp.StatusDone, Env: "e1", SourceHash: "abc", Filename: "f.pdf", Result: &pipeline.Result{}})
	if _, err := os.Stat(filepath.Join(out, "e1", "abc", "document.json")); err != nil {
		t.Fatalf("copie locale absente : %v", err)
	}
}

func TestConversionToolWarnings(t *testing.T) {
	found := func(string) (string, error) { return "/bin/x", nil }
	missing := func(string) (string, error) { return "", errors.New("absent") }
	if w := conversionToolWarnings(found, true); len(w) != 0 {
		t.Errorf("tout présent : %v", w)
	}
	if w := conversionToolWarnings(missing, true); len(w) != 1 || !strings.Contains(w[0], "soffice (LibreOffice) introuvable") {
		t.Errorf("soffice : %v", w)
	}
	if w := conversionToolWarnings(found, false); len(w) != 1 || !strings.Contains(w[0], "décodeur HEIC introuvable") {
		t.Errorf("HEIC : %v", w)
	}
	if w := conversionToolWarnings(missing, false); len(w) != 2 {
		t.Errorf("les deux : %v", w)
	}
}

func TestNewWatcher_SubmitsInWatchEnvAndFolder(t *testing.T) {
	st := webapp.NewFakeStore()
	jobs := webapp.NewJobManager(st, &countRunner{})
	jobs.Folders = webapp.NewFakeFolderStore()
	w := newWatcher(documentFlags{WatchDir: "/d", WatchInterval: 3 * time.Second, WatchEnv: "maison", WatchMaxBacklog: 7}, jobs)
	if w.Dir != "/d" || w.Interval != 3*time.Second || w.MaxBacklog != 7 {
		t.Errorf("réglages : %+v", w)
	}
	ctx := context.Background()
	content := []byte("%PDF-1.4 test")
	if err := w.OnFile(ctx, "a/b", "x.pdf", content); err != nil {
		t.Fatal(err)
	}
	env := tenancy.WithScope(ctx, tenancy.System("maison"))
	list, err := jobs.List(env, webapp.ListQuery{})
	if err != nil || len(list) != 1 {
		t.Fatalf("documents de l'environnement : %v %v", list, err)
	}
	if list[0].FolderID == "" {
		t.Error("pas rangé dans le sous-dossier")
	}
	if other, _ := jobs.List(tenancy.WithScope(ctx, tenancy.System(tenancy.Local)), webapp.ListQuery{}); len(other) != 0 {
		t.Errorf("rangé dans l'environnement local : %v", other)
	}
	if err := w.OnFile(ctx, "a/b", "x.pdf", content); !errors.Is(err, watch.ErrDuplicate) {
		t.Errorf("doublon : %v", err)
	}
	if _, err := w.Backlog(ctx); err != nil {
		t.Errorf("attente : %v", err)
	}
}
