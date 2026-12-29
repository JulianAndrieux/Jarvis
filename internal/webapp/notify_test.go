package webapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type processedCall struct {
	job       Job
	requester tenancy.UserID
}

type processedRecorder struct {
	mu    sync.Mutex
	calls []processedCall
}

func (r *processedRecorder) hook(_ context.Context, job Job, u tenancy.UserID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, processedCall{job, u})
}

func (r *processedRecorder) get() []processedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]processedCall(nil), r.calls...)
}

func (r *processedRecorder) waitN(t *testing.T, n int) []processedCall {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c := r.get(); len(c) >= n {
			return c
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("OnProcessed appelé %d fois, veut %d", len(r.get()), n)
	return nil
}

func humanCtx(user tenancy.UserID) context.Context {
	return tenancy.WithScope(context.Background(), tenancy.Scope{Env: tenancy.Local, User: user, Session: "s1", Role: tenancy.RoleMember})
}

func waitRequestersEmpty(t *testing.T, m *JobManager) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for m.pendingRequesters() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d demandeurs gardés en mémoire", m.pendingRequesters())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestJobManager_OnProcessed_RequesterOfSubmit(t *testing.T) {
	m := newTestJobManager(&fakeRunner{result: pipeline.Result{DocType: "facture"}})
	rec := &processedRecorder{}
	m.OnProcessed = rec.hook
	job, err := m.Submit(humanCtx("alice"), "a.pdf", []byte("%PDF a"))
	if err != nil {
		t.Fatal(err)
	}
	c := rec.waitN(t, 1)
	if c[0].job.ID != job.ID || c[0].job.Status != StatusDone || c[0].requester != "alice" || c[0].job.Env != tenancy.Local {
		t.Fatalf("appel = %+v", c[0])
	}
	waitRequestersEmpty(t, m)
	time.Sleep(20 * time.Millisecond)
	if len(rec.get()) != 1 {
		t.Fatalf("appelé %d fois", len(rec.get()))
	}
}

func TestJobManager_OnProcessed_Failed(t *testing.T) {
	m := newTestJobManager(&fakeRunner{err: errors.New("modèle absent")})
	rec := &processedRecorder{}
	m.OnProcessed = rec.hook
	if _, err := m.Submit(humanCtx("alice"), "a.pdf", []byte("%PDF a")); err != nil {
		t.Fatal(err)
	}
	c := rec.waitN(t, 1)
	if c[0].job.Status != StatusFailed || c[0].job.Err == "" || c[0].requester != "alice" {
		t.Fatalf("appel = %+v", c[0])
	}
}

func TestJobManager_OnProcessed_ReprocessAndProcessWithAI(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{result: pipeline.Result{DocType: "facture"}}
	m := newIndexManager(t, store, runner, &fakeIndexer{})
	rec := &processedRecorder{}
	m.OnProcessed = rec.hook
	indexed(t, store, "a", "", StatusIndexed)
	if err := m.ProcessWithAI(humanCtx("bob"), "a"); err != nil {
		t.Fatal(err)
	}
	c := rec.waitN(t, 1)
	if c[0].job.ID != "a" || c[0].requester != "bob" {
		t.Fatalf("IA : %+v", c[0])
	}
	if err := m.Reprocess(humanCtx("carol"), "a", "devis"); err != nil {
		t.Fatal(err)
	}
	c = rec.waitN(t, 2)
	if c[1].job.ID != "a" || c[1].requester != "carol" {
		t.Fatalf("ré-extraction : %+v", c[1])
	}
}

func TestJobManager_OnProcessed_NotForBackground(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{}
	m := newIndexManager(t, store, runner, &fakeIndexer{result: nativeIndex("x")})
	rec := &processedRecorder{}
	m.OnProcessed = rec.hook

	// Dossier surveillé : portée système, sans session.
	sys := tenancy.WithScope(context.Background(), tenancy.System(tenancy.Local))
	w, err := m.Submit(sys, "w.pdf", []byte("%PDF w"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, store, w.ID, StatusDone)

	// Import en masse : indexation seule.
	ix, err := m.SubmitIndexOnly(humanCtx("alice"), "i.pdf", "", []byte("%PDF i"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, store, ix.ID, StatusIndexed)

	// Fichier seulement stocké.
	z, err := m.Submit(humanCtx("alice"), "a.zip", []byte("PK\x03\x04zip"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, store, z.ID, StatusDone)

	// Traitement IA d'un dossier entier.
	ctx := humanCtx("alice")
	f, err := m.EnsureFolderPath(ctx, "/Perso")
	if err != nil {
		t.Fatal(err)
	}
	indexed(t, store, "f1", f, StatusIndexed)
	if n, err := m.ProcessFolderWithAI(ctx, f); err != nil || n != 1 {
		t.Fatalf("ProcessFolderWithAI = %d, %v", n, err)
	}
	waitStatus(t, store, "f1", StatusDone)

	waitRequestersEmpty(t, m)
	time.Sleep(20 * time.Millisecond)
	if c := rec.get(); len(c) != 0 {
		t.Fatalf("notifié pour du travail de fond : %+v", c)
	}
}
