package webapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/logging"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// syncBuffer : un buffer protégé, écrit depuis la goroutine du job.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// scopedUpdateFailing fait échouer Update, y compris sur la vue portée
// (For) par laquelle passe le JobManager.
type scopedUpdateFailing struct{ Store }

func (s scopedUpdateFailing) For(sc tenancy.Scope) Store {
	return scopedUpdateFailing{s.Store.For(sc)}
}

func (s scopedUpdateFailing) Update(context.Context, Job) error {
	return errors.New("update boom")
}

func TestJobManager_LogCarriesJobAndEnv(t *testing.T) {
	buf := &syncBuffer{}
	runner := &fakeRunner{result: pipeline.Result{Path: "somewhere"}}
	m := NewJobManager(scopedUpdateFailing{NewFakeStore()}, runner)
	m.Log = slog.New(logging.NewHandler(slog.NewJSONHandler(buf, nil)))

	job, err := m.Submit(context.Background(), "doc.pdf", []byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("ligne non JSON %q : %v", line, err)
			}
			if rec["level"] != "ERROR" || rec["job"] != job.ID {
				continue
			}
			if rec["env"] != string(m.DefaultScope.Env) {
				t.Fatalf("env = %v, attendu %s", rec["env"], m.DefaultScope.Env)
			}
			if n := strings.Count(line, `"job":`); n != 1 {
				t.Fatalf("attribut job présent %d fois : %s", n, line)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("aucune ligne d'erreur portant job et env : %s", buf.String())
}

func TestJobManager_NilLogUsesDefault(t *testing.T) {
	m := &JobManager{}
	if m.log() != slog.Default() {
		t.Fatal("un Log nil doit valoir slog.Default()")
	}
}
