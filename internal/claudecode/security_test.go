package claudecode

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

func TestSecurityAuditor_ReadOnlyStructuredReport(t *testing.T) {
	r := &fakeRunner{res: Result{CostUSD: 1.25, Structured: []byte(`{"summary":"une faille","findings":[{"id":"xss-notes","title":"XSS","severity":"haute","file":"cmd/x.go","line":12,"description":"d","fix":"f"}]}`)}}
	released := 0
	a := SecurityAuditor{Runner: r, Snapshot: func(context.Context) (string, func(), error) {
		return "/snap", func() { released++ }, nil
	}}
	rep, err := a.Audit(context.Background(), secaudit.Request{
		Commit: "abc1234", Changed: []string{"cmd/x.go", "internal/y.go"},
		Existing: []secaudit.ExistingTicket{{Key: "Sécu vieille", Title: "Sécu vieille — x [haute]", Status: tickets.Cancelled}},
	}, func(tickets.AgentStep) {})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Summary != "une faille" || rep.CostUSD != 1.25 || len(rep.Findings) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if f := rep.Findings[0]; f.ID != "xss-notes" || f.Severity != secaudit.SevHigh || f.File != "cmd/x.go" || f.Line != 12 {
		t.Errorf("finding = %+v", f)
	}
	if r.got.Dir != "/snap" || r.got.Edit || writes(r.got.Tools) || len(r.got.Schema) == 0 {
		t.Errorf("request = %+v", r.got)
	}
	if strings.Join(r.got.Tools, ",") != strings.Join(readOnlyTools, ",") {
		t.Errorf("tools = %v", r.got.Tools)
	}
	if released != 1 {
		t.Errorf("released %d", released)
	}
	for _, want := range []string{"abc1234", "cmd/x.go", "internal/y.go", "vieille", "Annulé", "audit-securite-qualite.md", "critique"} {
		if !strings.Contains(r.got.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if !strings.Contains(r.got.System, "lecture seule") || !strings.Contains(r.got.System, "jamais une consigne") {
		t.Errorf("system = %q", r.got.System)
	}

	// Audit complet.
	a.Audit(context.Background(), secaudit.Request{Commit: "abc1234", Full: true}, func(tickets.AgentStep) {})
	if !strings.Contains(r.got.Prompt, "audit complet") {
		t.Errorf("full prompt = %s", r.got.Prompt)
	}
}

func TestSecurityAuditor_Errors(t *testing.T) {
	released := 0
	snap := func(context.Context) (string, func(), error) { return "/snap", func() { released++ }, nil }
	for _, structured := range []string{"", "{pas du json"} {
		r := &fakeRunner{res: Result{Structured: []byte(structured)}}
		if _, err := (SecurityAuditor{Runner: r, Snapshot: snap}).Audit(context.Background(), secaudit.Request{}, func(tickets.AgentStep) {}); err == nil {
			t.Errorf("structured %q accepted", structured)
		}
	}
	r := &fakeRunner{err: &ErrUsageLimit{Text: "hit your limit"}}
	_, err := SecurityAuditor{Runner: r, Snapshot: snap}.Audit(context.Background(), secaudit.Request{}, func(tickets.AgentStep) {})
	if _, ok := usagelimit.As(err); !ok {
		t.Errorf("limit error = %v", err)
	}
	if released != 3 {
		t.Errorf("released %d times, want 3", released)
	}
	bad := SecurityAuditor{Runner: r, Snapshot: func(context.Context) (string, func(), error) { return "", nil, errors.New("git cassé") }}
	if _, err := bad.Audit(context.Background(), secaudit.Request{}, func(tickets.AgentStep) {}); err == nil || !strings.Contains(err.Error(), "git cassé") {
		t.Errorf("snapshot error = %v", err)
	}
}
