package templates

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// TicketsView : la liste des tickets et le formulaire de création.
type TicketsView struct {
	List    []tickets.Ticket
	Filters []TicketFilter
	// Total : tickets chargés, tous statuts confondus.
	Total int
	// Hold : pourquoi rien n'est mis en service sans validation (audit
	// SEC-05 : authentification désactivée) ; "" : rien à dire.
	Hold string
}

// TicketFilter : une pastille de filtre par statut.
type TicketFilter struct {
	Value  string // "" (non déployés), "all", ou un statut
	Label  string
	Count  int
	Active bool
}

// TicketFilterAll : la valeur de ?status= qui montre tous les tickets.
const TicketFilterAll = "all"

// normalizeTicketFilter : "", "all" ou un statut connu ; toute autre valeur
// retombe sur le défaut (un vieux favori ne casse pas la page).
func normalizeTicketFilter(value string) string {
	if value == TicketFilterAll {
		return value
	}
	if st, ok := tickets.ParseStatus(value); ok {
		return string(st)
	}
	return ""
}

func ticketMatches(t tickets.Ticket, value string) bool {
	switch value {
	case TicketFilterAll:
		return true
	case "":
		return t.Status != tickets.Deployed
	}
	return string(t.Status) == value
}

// FilterTickets : les tickets du filtre value, dans l'ordre d'origine. Par
// défaut, tous sauf les déployés.
func FilterTickets(list []tickets.Ticket, value string) []tickets.Ticket {
	value = normalizeTicketFilter(value)
	out := []tickets.Ticket{}
	for _, t := range list {
		if ticketMatches(t, value) {
			out = append(out, t)
		}
	}
	return out
}

// BuildTicketFilters : « Non déployés », « Tous », puis chaque statut qui a
// au moins un ticket (ou celui demandé), dans l'ordre du cycle de vie.
func BuildTicketFilters(list []tickets.Ticket, value string) []TicketFilter {
	value = normalizeTicketFilter(value)
	counts := map[tickets.Status]int{}
	for _, t := range list {
		counts[t.Status]++
	}
	out := []TicketFilter{
		{Value: "", Label: "Non déployés", Count: len(list) - counts[tickets.Deployed], Active: value == ""},
		{Value: TicketFilterAll, Label: "Tous", Count: len(list), Active: value == TicketFilterAll},
	}
	for _, st := range tickets.AllStatuses {
		if counts[st] == 0 && string(st) != value {
			continue
		}
		out = append(out, TicketFilter{Value: string(st), Label: st.Label(), Count: counts[st], Active: string(st) == value})
	}
	return out
}

// ticketFilterURL : l'adresse d'une pastille.
func ticketFilterURL(value string) string {
	if value == "" {
		return "/tickets"
	}
	return "/tickets?" + url.Values{"status": {value}}.Encode()
}

// activeTicketFilter : la valeur du filtre actif ("" par défaut).
func activeTicketFilter(filters []TicketFilter) string {
	for _, f := range filters {
		if f.Active {
			return f.Value
		}
	}
	return ""
}

// TicketActions : ce que la page d'un ticket doit savoir en plus de lui.
type TicketActions struct {
	// NextRetry : prochaine relance automatique d'un ticket en échec (nulle :
	// il n'y en aura pas).
	NextRetry time.Time
	// PushFailed : le changement déployé n'a pas pu partir vers GitHub.
	PushFailed bool
	// Hold : pourquoi rien n'est mis en service ni poussé sans validation
	// ("" : le pilote automatique peut le faire).
	Hold string
	// PushManual : déployé mais pas encore sur GitHub, l'envoi automatique
	// étant coupé (Hold).
	PushManual bool
}

// ticketStateLine : où en est le ticket, en une phrase.
func ticketStateLine(t tickets.Ticket, a TicketActions) string {
	switch t.Status {
	case tickets.Draft, tickets.Queued:
		return "Il démarre seul dès que son tour arrive."
	case tickets.Paused:
		return "Limite d'usage de Claude atteinte : il reprend seul vers " + usagelimit.Clock(t.ResumeAt) + "."
	case tickets.Failed:
		if !a.NextRetry.IsZero() {
			return "Jarvis réessaie seul après " + a.NextRetry.Local().Format("15:04") + "."
		}
		return "Jarvis n'y est pas arrivé : relance-le, ou recrée-le en le décrivant autrement."
	case tickets.Review:
		if a.Hold != "" {
			return "Prêt et vérifié : il attend ta validation (« Mettre en service ») — " + a.Hold + "."
		}
		return "Prêt : il attend ta validation."
	}
	return ""
}

// TicketDiffFile : un fichier touché par le diff d'un ticket à valider.
type TicketDiffFile struct {
	Path string
	// Sensitive : à relire en priorité (tickets.IsSensitivePath).
	Sensitive bool
}

// ticketDiffFiles : les fichiers touchés, sensibles signalés.
func ticketDiffFiles(diff string) []TicketDiffFile {
	var out []TicketDiffFile
	for _, p := range tickets.ChangedFiles(diff) {
		out = append(out, TicketDiffFile{Path: p, Sensitive: tickets.IsSensitivePath(p)})
	}
	return out
}

// ticketSensitiveFiles : les fichiers sensibles, séparés par des virgules
// ("" : aucun).
func ticketSensitiveFiles(diff string) string {
	return strings.Join(tickets.SensitiveFiles(diff), ", ")
}

// ticketHasDiff : le diff du ticket touche au moins un fichier, donc la
// page a quelque chose à montrer avant « Mettre en service ».
func ticketHasDiff(t tickets.Ticket) bool {
	return len(tickets.ChangedFiles(t.Diff)) > 0
}

// ticketDiffClipped : le diff gardé en base a été tronqué (clip).
func ticketDiffClipped(t tickets.Ticket) bool {
	return strings.HasSuffix(t.Diff, "\n…")
}

// reviewVerdictLabel : le verdict de la relecture, en clair.
func reviewVerdictLabel(r *tickets.ReviewResult) string {
	if r == nil {
		return "Pas de relecture"
	}
	label := "Relecture : refusé"
	if r.Approved {
		label = "Relecture : approuvé"
	}
	if r.Rounds > 1 {
		label += " (" + strconv.Itoa(r.Rounds) + " tours)"
	}
	return label
}

// reviewIssueLocation : « fichier » ou « fichier:ligne ».
func reviewIssueLocation(i tickets.ReviewIssue) string {
	if i.Line > 0 {
		return i.File + ":" + strconv.Itoa(i.Line)
	}
	return i.File
}

func ticketChipClass(s tickets.Status) string {
	switch s {
	case tickets.Paused, tickets.Queued:
		return "chip chip-review"
	case tickets.Analyzing, tickets.Developing, tickets.Deploying:
		return "chip chip-running"
	case tickets.PlanReady, tickets.Review:
		return "chip chip-review"
	case tickets.PlanApproved, tickets.Accepted, tickets.Deployed:
		return "chip chip-done"
	case tickets.Failed:
		return "chip chip-failed"
	default:
		return "chip"
	}
}
