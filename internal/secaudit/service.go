package secaudit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Seeder crée les tickets (tickets.Manager.Seed : idempotent par la clé du
// titre, tous statuts confondus, un ticket à la fois).
type Seeder interface {
	Seed(ctx context.Context, props []tickets.Proposal) (tickets.SeedResult, error)
}

// TicketLister liste les tickets (pour donner à l'auditeur ceux qu'il a
// déjà fait créer, et compter ceux encore ouverts).
type TicketLister interface {
	List(ctx context.Context, status tickets.Status) ([]tickets.Ticket, error)
}

// Tickets : *tickets.Manager en production.
type Tickets interface {
	Seeder
	TicketLister
}

// Valeurs par défaut.
const (
	DefaultInterval     = time.Hour
	DefaultMaxAge       = 24 * time.Hour
	DefaultStartDelay   = 2 * time.Minute
	DefaultAuditTimeout = 30 * time.Minute
	DefaultMaxTickets   = 3
	DefaultMaxOpen      = 5
)

// Service : l'agent sécurité. Toutes les heures (Interval), il audite si
// main a changé depuis le dernier audit réussi (seulement les fichiers
// modifiés), ou en entier si le dernier audit complet date de plus de
// MaxAge ; rien pendant une pause de la limite d'usage de Claude. Chaque
// constat de gravité moyenne ou plus devient un ticket (Seed) : au plus
// MaxTickets non critiques par passage, aucun si MaxOpen tickets de
// l'agent sont déjà ouverts ; un critique est toujours ouvert, et notifié
// s'il est nouveau.
type Service struct {
	Auditor Auditor
	Tickets Tickets
	// Head : le commit courant de main ; Changed : les fichiers modifiés
	// depuis un commit (workspace.Manager).
	Head    func(ctx context.Context) (string, error)
	Changed func(ctx context.Context, from string) ([]string, error)
	// Paused : Claude est en pause (limite d'usage) — pas d'audit.
	Paused func() bool
	// Notify : une faille critique nouvelle, et son ticket.
	Notify func(f Finding, ticketID string)
	// StatePath : fichier d'état ; vide = en mémoire seulement.
	StatePath string

	Interval, MaxAge, StartDelay, AuditTimeout time.Duration
	MaxTickets, MaxOpen                        int
	// StartDelaySet : StartDelay vaut même à zéro (tests).
	StartDelaySet bool

	Now func() time.Time
	Log func(string, ...any)

	mu  sync.Mutex
	mem State
}

// PassResult : ce qu'un passage a fait.
type PassResult struct {
	Skipped  string // raison, si aucun audit n'a été lancé
	Full     bool
	Report   Report
	Created  []string
	Deferred int // constats non ouverts en ticket (plafonds)
	Notified int
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(f, a...)
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func orDefaultInt(n, def int) int {
	if n > 0 {
		return n
	}
	return def
}

func (s *Service) load() State {
	if s.StatePath == "" {
		return s.mem
	}
	st, err := LoadState(s.StatePath)
	if err != nil {
		s.logf("agent sécurité : %v", err)
	}
	return st
}

func (s *Service) save(st State) {
	s.mem = st
	if err := SaveState(s.StatePath, st); err != nil {
		s.logf("agent sécurité : %v", err)
	}
}

// State : l'état courant (pour l'affichage et les tests).
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// closed : un ticket qui n'attend plus rien.
func closed(st tickets.Status) bool {
	return st == tickets.Deployed || st == tickets.Cancelled || st == tickets.Accepted
}

// Pass : un réveil de l'agent. Sérialisé : deux passages simultanés ne
// lancent qu'un audit à la fois.
func (s *Service) Pass(ctx context.Context) (PassResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Paused != nil && s.Paused() {
		return PassResult{Skipped: "Claude en pause (limite d'usage)"}, nil
	}
	st := s.load()
	head, err := s.Head(ctx)
	if err != nil {
		return PassResult{}, fmt.Errorf("agent sécurité : commit de main : %w", err)
	}
	head = strings.TrimSpace(head)
	now := s.now()
	full := st.LastCommit == "" || now.Sub(st.LastFull) >= orDefault(s.MaxAge, DefaultMaxAge)
	req := Request{Commit: head, Full: full}
	if !full {
		if head == st.LastCommit {
			return PassResult{Skipped: "main inchangé"}, nil
		}
		changed, err := s.Changed(ctx, st.LastCommit)
		switch {
		case err != nil:
			// Le commit audité a disparu (historique réécrit) : audit complet.
			s.logf("agent sécurité : fichiers modifiés depuis %s : %v (audit complet)", st.LastCommit, err)
			req.Full, full = true, true
		case len(changed) == 0:
			st.LastCommit = head
			s.save(st)
			return PassResult{Skipped: "aucun fichier modifié"}, nil
		default:
			req.Changed = changed
		}
	}

	all, err := s.Tickets.List(ctx, "")
	if err != nil {
		return PassResult{}, fmt.Errorf("agent sécurité : tickets : %w", err)
	}
	open := 0
	for _, t := range all {
		if !strings.HasPrefix(t.Title, KeyPrefix) {
			continue
		}
		req.Existing = append(req.Existing, ExistingTicket{Key: keyOf(t.Title), Title: t.Title, Status: t.Status})
		if !closed(t.Status) {
			open++
		}
	}

	what := "incrémental (" + fmt.Sprint(len(req.Changed)) + " fichier(s))"
	if full {
		what = "complet"
	}
	s.logf("agent sécurité : audit %s de main %s", what, short(head))
	actx, cancel := context.WithTimeout(ctx, orDefault(s.AuditTimeout, DefaultAuditTimeout))
	steps := 0
	rep, err := s.Auditor.Audit(actx, req, func(tickets.AgentStep) { steps++ })
	cancel()
	st.LastTry = now
	if err != nil {
		if _, ok := usagelimit.As(err); ok {
			st.LastError = ""
			s.save(st)
			return PassResult{Skipped: "Claude en pause (limite d'usage)", Full: full}, err
		}
		st.LastError = err.Error()
		s.save(st)
		return PassResult{Full: full}, fmt.Errorf("agent sécurité : audit : %w", err)
	}
	rep = Normalize(rep)
	res := PassResult{Full: full, Report: rep}

	var errs []error
	allDone := true
	created := 0
	maxTickets, maxOpen := orDefaultInt(s.MaxTickets, DefaultMaxTickets), orDefaultInt(s.MaxOpen, DefaultMaxOpen)
	for _, f := range rep.Findings {
		if !f.Severity.AtLeast(SevMedium) {
			continue
		}
		if f.Severity != SevCritical && (created >= maxTickets || open >= maxOpen) {
			res.Deferred++
			continue
		}
		sr, err := s.Tickets.Seed(ctx, []tickets.Proposal{Proposal(f)})
		if err != nil {
			errs = append(errs, err)
			if len(sr.Created) == 0 && len(sr.Skipped) == 0 {
				allDone = false
				continue
			}
		}
		if len(sr.Created) == 0 {
			continue // déjà en ticket
		}
		id := sr.Created[0]
		res.Created = append(res.Created, id)
		open++
		if f.Severity != SevCritical {
			created++
		} else if s.Notify != nil {
			s.Notify(f, id)
			res.Notified++
		}
	}

	st.LastError = ""
	if len(errs) > 0 {
		st.LastError = errors.Join(errs...).Error()
	}
	st.Summary, st.Findings, st.Created, st.CostUSD = rep.Summary, rep.Findings, res.Created, rep.CostUSD
	if allDone {
		st.LastCommit, st.LastAudit = head, now
		if full {
			st.LastFull = now
		}
	}
	s.save(st)
	s.logf("agent sécurité : %d constat(s), %d ticket(s) créé(s), %d reporté(s), %d notification(s), %d étape(s), %.2f $",
		len(rep.Findings), len(res.Created), res.Deferred, res.Notified, steps, rep.CostUSD)
	if len(errs) > 0 {
		return res, fmt.Errorf("agent sécurité : tickets : %w", errors.Join(errs...))
	}
	return res, nil
}

func short(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

// Run : un premier passage après StartDelay (pour ne pas peser sur un
// démarrage qui suit un déploiement), puis toutes les Interval, jusqu'à
// l'annulation de ctx.
func (s *Service) Run(ctx context.Context) {
	delay := s.StartDelay
	if delay <= 0 && !s.StartDelaySet {
		delay = DefaultStartDelay
	}
	interval := orDefault(s.Interval, DefaultInterval)
	t := time.NewTimer(delay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		res, err := s.Pass(ctx)
		switch {
		case err != nil:
			s.logf("%v", err)
		case res.Skipped != "" && res.Skipped != "main inchangé":
			s.logf("agent sécurité : pas d'audit (%s)", res.Skipped)
		}
		t.Reset(interval)
	}
}
