package main

import (
	"os"
	"path/filepath"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/claudecode"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/workspace"
)

// defaultSecurityAuditState : l'état de l'agent sécurité, local.
func defaultSecurityAuditState() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "security-audit.json")
}

// securityNotifier : une faille critique nouvelle. Comme les tickets, elle
// vit dans l'environnement local, réservée au propriétaire.
func securityNotifier(n *notify.Service) func(secaudit.Finding, string) {
	return func(f secaudit.Finding, ticketID string) {
		body := "ticket créé"
		if loc := f.Location(); loc != "" {
			body = loc + " — ticket créé"
		}
		ctx, cancel := publishCtx()
		defer cancel()
		n.Publish(ctx, tenancy.Local, notify.Event{OwnerOnly: true, Kind: notify.KindSecurityCritical,
			Title: "Faille critique : " + f.Title, Body: body, Link: "/tickets/" + ticketID})
	}
}

// securityAuditDeps : ce dont l'agent sécurité a besoin.
type securityAuditDeps struct {
	On         bool
	Runner     claudecode.Runner // nil : Claude Code introuvable
	Repo       workspace.Manager // dépôt (instantanés, commit de main)
	Tickets    *tickets.Manager
	Limits     *usagelimit.Tracker
	Notifier   *notify.Service
	StatePath  string
	Interval   time.Duration
	MaxAge     time.Duration
	MaxTickets int
	Log        func(string, ...any)
}

// newSecurityAudit : l'agent sécurité, ou nil s'il est désactivé ou sans
// Claude Code (l'audit part à Claude, exception n° 5).
func newSecurityAudit(d securityAuditDeps) *secaudit.Service {
	if !d.On || d.Runner == nil || d.Tickets == nil || d.Tickets.Claude == nil {
		return nil
	}
	if d.Tickets.Claude.Developer == nil && d.Log != nil {
		d.Log("jarvisapp: agent sécurité : développement des tickets désactivé — les failles seront ouvertes en ticket et signalées, pas corrigées")
	}
	s := &secaudit.Service{
		Auditor:    claudecode.SecurityAuditor{Runner: d.Runner, Snapshot: d.Repo.Snapshot},
		Tickets:    d.Tickets,
		Head:       d.Repo.BaseHead,
		Changed:    d.Repo.ChangedFiles,
		StatePath:  d.StatePath,
		Interval:   d.Interval,
		MaxAge:     d.MaxAge,
		MaxTickets: d.MaxTickets,
		Log:        d.Log,
	}
	if d.Limits != nil {
		s.Paused = func() bool { _, ok := d.Limits.Until(); return ok }
	}
	if d.Notifier != nil {
		s.Notify = securityNotifier(d.Notifier)
	}
	return s
}
