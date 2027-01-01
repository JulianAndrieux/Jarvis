package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// blockingAnalyst garde l'analyse du premier ticket en cours jusqu'à la
// fin du test.
type blockingAnalyst struct{ proceed chan struct{} }

func (a *blockingAnalyst) Analyze(ctx context.Context, req tickets.AnalysisRequest, onStep func(tickets.AgentStep)) (string, error) {
	<-a.proceed
	return "plan", nil
}

// Ticket « Sécurité et qualité » : un ticket par ligne du plan de
// remédiation, créé et lancé une seule fois.
func TestSeedAuditTickets_RealDoc(t *testing.T) {
	a := &blockingAnalyst{proceed: make(chan struct{})}
	defer close(a.proceed)
	s := tickets.NewFakeStore()
	m := &tickets.Manager{Store: s, Analyst: a}
	ctx := context.Background()
	path := filepath.Join("..", "..", "docs", "audit-securite-qualite.md")
	res, err := seedAuditTickets(ctx, m, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 20 {
		t.Fatalf("%d created, want 20", len(res.Created))
	}
	all, _ := s.List(ctx, "")
	analyzing, queued := 0, 0
	titles := map[string]bool{}
	for _, tk := range all {
		switch tk.Status {
		case tickets.Analyzing:
			analyzing++
		case tickets.Queued:
			queued++
		}
		if len(tk.Title) >= len("Audit 01 —") {
			titles[tk.Title[:len("Audit 01 —")]] = true
		}
		if tk.Kind != tickets.KindAudit {
			t.Errorf("ticket %q: kind %q, want %q", tk.Title, tk.Kind, tickets.KindAudit)
		}
		if !strings.Contains(tk.Need, "plan de remédiation") || tk.Acceptance == "" {
			t.Errorf("ticket %q: need %q, acceptance %q", tk.Title, tk.Need, tk.Acceptance)
		}
	}
	if analyzing != 1 || queued != 19 {
		t.Errorf("%d analyzing, %d queued, want 1 and 19", analyzing, queued)
	}
	for i := 1; i <= 20; i++ {
		if key := fmt.Sprintf("Audit %02d —", i); !titles[key] {
			t.Errorf("no ticket %q", key)
		}
	}
	again, err := seedAuditTickets(ctx, m, path)
	if err != nil || len(again.Created) != 0 || len(again.Skipped) != 20 {
		t.Errorf("second seed = %+v, %v", again, err)
	}
}

func TestSeedAuditTickets_MissingDocIsNotAnError(t *testing.T) {
	s := tickets.NewFakeStore()
	m := &tickets.Manager{Store: s, Analyst: &blockingAnalyst{}}
	res, err := seedAuditTickets(context.Background(), m, filepath.Join(t.TempDir(), "absent.md"))
	if err != nil || len(res.Created) != 0 {
		t.Errorf("seed = %+v, %v", res, err)
	}
	if all, _ := s.List(context.Background(), ""); len(all) != 0 {
		t.Errorf("%d tickets, want 0", len(all))
	}
}
