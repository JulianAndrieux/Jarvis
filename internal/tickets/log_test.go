package tickets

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
)

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func jsonLogger(b *logBuffer) *slog.Logger {
	return slog.New(logging.NewHandler(slog.NewJSONHandler(b, nil)))
}

func logLines(t *testing.T, s string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("ligne non JSON %q : %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

// Une analyse impossible dont l'échec ne s'enregistre pas laisse une ligne
// d'erreur qui porte le ticket.
func TestManager_FailLogsTicket(t *testing.T) {
	buf := &logBuffer{}
	fs := NewFakeStore()
	m := &Manager{Store: failingUpdateStore{fs}, Log: jsonLogger(buf)}
	m.analyze(Ticket{ID: "t1"}, AnalysisRequest{})
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	for i, rec := range logLines(t, buf.String()) {
		if rec["level"] == "ERROR" && rec["ticket"] == "t1" {
			if n := strings.Count(lines[i], `"ticket":`); n != 1 {
				t.Fatalf("attribut ticket présent %d fois : %s", n, lines[i])
			}
			return
		}
	}
	t.Fatalf("aucune ligne d'erreur portant le ticket : %s", buf.String())
}

type failingListStore struct{ *FakeStore }

func (s failingListStore) List(context.Context, Status) ([]Ticket, error) {
	return nil, errors.New("base injoignable")
}

func TestManager_RunLoopLogsPickUpError(t *testing.T) {
	buf := &logBuffer{}
	m := &Manager{Store: failingListStore{NewFakeStore()}, Log: jsonLogger(buf)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.runLoop(ctx, time.Millisecond, true); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(buf.String(), "tickets: relève") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	for _, rec := range logLines(t, buf.String()) {
		if strings.HasPrefix(rec["msg"].(string), "tickets: relève") && rec["err"] != nil {
			return
		}
	}
	t.Fatalf("erreur de relève non journalisée : %s", buf.String())
}

func TestManager_NilLogUsesDefault(t *testing.T) {
	if (&Manager{}).log() != slog.Default() {
		t.Fatal("un Log nil doit valoir slog.Default()")
	}
}
