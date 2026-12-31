package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/claudecode"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

type nopClaudeRunner struct{}

func (nopClaudeRunner) Run(context.Context, claudecode.Request, func(tickets.AgentStep)) (claudecode.Result, error) {
	return claudecode.Result{}, nil
}

func TestSecurityNotifier_OwnerOnly(t *testing.T) {
	store := notify.NewFakeStore()
	n := &notify.Service{Store: store, Now: func() time.Time { return notifyNow }}
	securityNotifier(n)(secaudit.Finding{ID: "x", Title: "Injection <script>", Severity: secaudit.SevCritical, File: "cmd/a.go", Line: 3}, "t9")
	owner := tenancy.Scope{Env: tenancy.Local, User: "julian", Session: "s", Role: tenancy.RoleOwner}
	member := tenancy.Scope{Env: tenancy.Local, User: "m", Session: "s", Role: tenancy.RoleMember}
	evs, err := store.For(owner).Since(context.Background(), notifyNow.Add(-time.Hour), 0)
	if err != nil || len(evs) != 1 {
		t.Fatalf("owner = %+v, %v", evs, err)
	}
	e := evs[0]
	if e.Kind != notify.KindSecurityCritical || !e.OwnerOnly || e.Link != "/tickets/t9" || e.Title != "Faille critique : Injection <script>" || e.Body != "cmd/a.go:3 — ticket créé" {
		t.Errorf("event = %+v", e)
	}
	if evs, _ := store.For(member).Since(context.Background(), notifyNow.Add(-time.Hour), 0); len(evs) != 0 {
		t.Error("un membre voit la faille")
	}
}

func TestNewSecurityAudit(t *testing.T) {
	withClaude := &tickets.Manager{Store: tickets.NewFakeStore(), Claude: &tickets.AgentSet{Developer: claudecode.Developer{}}}
	base := securityAuditDeps{On: true, Runner: nopClaudeRunner{}, Tickets: withClaude, Limits: &usagelimit.Tracker{}, Notifier: &notify.Service{Store: notify.NewFakeStore()}, StatePath: "/tmp/x.json", Interval: time.Hour}
	s := newSecurityAudit(base)
	if s == nil || s.Notify == nil || s.Paused == nil || s.Paused() || s.StatePath != "/tmp/x.json" || s.Interval != time.Hour {
		t.Fatalf("service = %+v", s)
	}
	off := base
	off.On = false
	noRunner := base
	noRunner.Runner = nil
	noClaude := base
	noClaude.Tickets = &tickets.Manager{Store: tickets.NewFakeStore()}
	for name, d := range map[string]securityAuditDeps{"off": off, "no runner": noRunner, "no claude": noClaude} {
		if newSecurityAudit(d) != nil {
			t.Errorf("%s: service créé", name)
		}
	}
	var logs []string
	noDev := base
	noDev.Tickets = &tickets.Manager{Store: tickets.NewFakeStore(), Claude: &tickets.AgentSet{}}
	noDev.Log = func(f string, a ...any) { logs = append(logs, f) }
	if newSecurityAudit(noDev) == nil || len(logs) != 1 || !strings.Contains(logs[0], "pas corrigées") {
		t.Errorf("sans développeur : logs %v", logs)
	}
}
