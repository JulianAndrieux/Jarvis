// Package secaudit : l'agent sécurité. Toutes les heures, si main a changé
// (et en entier une fois par jour), un auditeur (Claude Code, en lecture
// seule sur un instantané de main) cherche des failles ; chacune devient un
// ticket, que le cycle existant corrige (analyse, développement,
// vérification, relecture, déploiement) ; une faille critique nouvelle est
// signalée au propriétaire par une notification.
package secaudit

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"golang.org/x/text/unicode/norm"
)

// Severity : la gravité d'un constat.
type Severity string

const (
	SevCritical Severity = "critique"
	SevHigh     Severity = "haute"
	SevMedium   Severity = "moyenne"
	SevLow      Severity = "basse"
)

// Severities, de la plus grave à la moins grave.
func Severities() []Severity { return []Severity{SevCritical, SevHigh, SevMedium, SevLow} }

// rank : 0 pour critique, 3 pour basse, -1 si inconnue.
func (s Severity) rank() int {
	for i, v := range Severities() {
		if v == s {
			return i
		}
	}
	return -1
}

// Valid : une des quatre gravités.
func (s Severity) Valid() bool { return s.rank() >= 0 }

// AtLeast : s est au moins aussi grave que min.
func (s Severity) AtLeast(min Severity) bool {
	return s.Valid() && min.Valid() && s.rank() <= min.rank()
}

// Finding : un constat de l'auditeur. ID est un identifiant stable (slug)
// qui sert de clé au ticket.
type Finding struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Severity    Severity `json:"severity"`
	File        string   `json:"file,omitempty"`
	Line        int      `json:"line,omitempty"`
	Description string   `json:"description"`
	Fix         string   `json:"fix"`
}

// Location : « fichier:ligne », « fichier », ou vide.
func (f Finding) Location() string {
	if f.File == "" {
		return ""
	}
	if f.Line > 0 {
		return f.File + ":" + strconv.Itoa(f.Line)
	}
	return f.File
}

// ExistingTicket : un ticket de l'agent déjà créé, donné à l'auditeur pour
// qu'il ne signale pas deux fois la même faille.
type ExistingTicket struct {
	Key, Title string
	Status     tickets.Status
}

// Request : ce que l'auditeur reçoit. Full : audit complet du dépôt ;
// sinon Changed liste les fichiers modifiés depuis le dernier audit.
type Request struct {
	Commit   string
	Changed  []string
	Full     bool
	Existing []ExistingTicket
}

// Report : le résultat d'un audit.
type Report struct {
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
	CostUSD  float64   `json:"cost_usd,omitempty"`
}

// Auditor : l'agent qui audite (Claude Code en production, une fake dans
// les tests).
type Auditor interface {
	Audit(ctx context.Context, req Request, onStep func(tickets.AgentStep)) (Report, error)
}

// FakeAuditor rend Reports dans l'ordre, puis le dernier ; Err si posée.
type FakeAuditor struct {
	mu      sync.Mutex
	Reports []Report
	Err     error
	Calls   []Request
}

func (f *FakeAuditor) Audit(ctx context.Context, req Request, onStep func(tickets.AgentStep)) (Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, req)
	if onStep != nil {
		onStep(tickets.AgentStep{Summary: "Read x.go"})
	}
	if f.Err != nil {
		return Report{}, f.Err
	}
	if len(f.Reports) == 0 {
		return Report{}, nil
	}
	r := f.Reports[0]
	if len(f.Reports) > 1 {
		f.Reports = f.Reports[1:]
	}
	return r, nil
}

// CallCount : le nombre d'audits demandés.
func (f *FakeAuditor) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Calls)
}

const (
	MaxIDLen    = 40
	MaxTitleLen = 120
	MaxTextLen  = 4000
	// KeyPrefix : le début du titre des tickets de l'agent.
	KeyPrefix = "Sécu "
)

// Slug : minuscules ASCII, chiffres et tirets, MaxIDLen au plus.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > MaxIDLen {
		out = strings.TrimRight(out[:MaxIDLen], "-")
	}
	return out
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// oneLine : le titre d'un ticket tient sur une ligne.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Normalize : vérifie la sortie de l'auditeur avant qu'elle devienne des
// tickets — gravité connue, identifiant ramené à un slug, titre non vide,
// doublons écartés, textes bornés ; trié par gravité puis identifiant.
func Normalize(r Report) Report {
	seen := map[string]bool{}
	var out []Finding
	for _, f := range r.Findings {
		f.Severity = Severity(strings.ToLower(strings.TrimSpace(string(f.Severity))))
		if !f.Severity.Valid() {
			continue
		}
		f.ID = Slug(f.ID)
		f.Title = clip(oneLine(f.Title), MaxTitleLen)
		if f.ID == "" || f.Title == "" || seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		f.File = clip(oneLine(f.File), 300)
		if f.Line < 0 {
			f.Line = 0
		}
		f.Description = clip(f.Description, MaxTextLen)
		f.Fix = clip(f.Fix, MaxTextLen)
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity.rank() < out[j].Severity.rank()
		}
		return out[i].ID < out[j].ID
	})
	r.Findings = out
	r.Summary = clip(r.Summary, MaxTextLen)
	return r
}

// Key : la clé du ticket d'un constat (« Sécu xss-notes »).
func Key(f Finding) string { return KeyPrefix + f.ID }

// Origin : d'où viennent les tickets, dans leur fil.
const Origin = "l'agent sécurité"

// Proposal : le ticket qui corrige un constat.
func Proposal(f Finding) tickets.Proposal {
	key := Key(f)
	var need strings.Builder
	need.WriteString("Faille signalée par l'agent sécurité (gravité : " + string(f.Severity) + ").\n\n")
	if f.Description != "" {
		need.WriteString(f.Description + "\n\n")
	}
	if loc := f.Location(); loc != "" {
		need.WriteString("Emplacement : " + loc + "\n\n")
	}
	if f.Fix != "" {
		need.WriteString("Correctif proposé :\n" + f.Fix + "\n")
	}
	return tickets.Proposal{
		Key:        key,
		Title:      key + " — " + f.Title + " [" + string(f.Severity) + "]",
		Need:       strings.TrimSpace(need.String()),
		Acceptance: "La faille est corrigée ; un test la reproduit (rouge avant, vert après) ; aucune régression (go test ./...)",
		Origin:     Origin,
		Kind:       tickets.KindSecurity,
	}
}

// keyOf : la clé d'un titre de ticket (« Sécu x — … » → « Sécu x »).
func keyOf(title string) string {
	k, _, _ := strings.Cut(title, " —")
	return strings.TrimSpace(k)
}
