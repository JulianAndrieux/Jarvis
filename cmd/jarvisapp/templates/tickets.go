package templates

import (
	"fmt"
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
	// KindFilters : les pastilles de filtre par type (ticket « Type de
	// ticket »).
	KindFilters []TicketFilter
	// Total : tickets chargés, tous statuts confondus.
	Total int
	// Hold : pourquoi rien n'est mis en service sans validation (audit
	// SEC-05 : authentification désactivée) ; "" : rien à dire.
	Hold string
}

// TicketFilter : une pastille de filtre par statut ou par type.
type TicketFilter struct {
	Value  string // statut : "" (non déployés), "all", ou un statut ; type : "" (tous), "none", ou un type
	Label  string
	Count  int
	Active bool
	// Href : l'adresse de la pastille, qui garde l'autre filtre.
	Href string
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

// FilterTickets : les tickets du filtre de statut status et du filtre de
// type kind, dans l'ordre d'origine. Par défaut, tous sauf les déployés,
// tous types.
func FilterTickets(list []tickets.Ticket, status, kind string) []tickets.Ticket {
	status, kind = normalizeTicketFilter(status), normalizeTicketKind(kind)
	out := []tickets.Ticket{}
	for _, t := range list {
		if ticketMatches(t, status) && ticketKindMatches(t, kind) {
			out = append(out, t)
		}
	}
	return out
}

// BuildTicketFilters : « Non déployés », « Tous », puis chaque statut qui a
// au moins un ticket (ou celui demandé), dans l'ordre du cycle de vie. Les
// comptes et les liens respectent le filtre de type kind.
func BuildTicketFilters(list []tickets.Ticket, status, kind string) []TicketFilter {
	status, kind = normalizeTicketFilter(status), normalizeTicketKind(kind)
	counts := map[tickets.Status]int{}
	total := 0
	for _, t := range list {
		if ticketKindMatches(t, kind) {
			counts[t.Status]++
			total++
		}
	}
	out := []TicketFilter{
		{Value: "", Label: "Non déployés", Count: total - counts[tickets.Deployed], Active: status == ""},
		{Value: TicketFilterAll, Label: "Tous", Count: total, Active: status == TicketFilterAll},
	}
	for _, st := range tickets.AllStatuses {
		if counts[st] == 0 && string(st) != status {
			continue
		}
		out = append(out, TicketFilter{Value: string(st), Label: st.Label(), Count: counts[st], Active: string(st) == status})
	}
	for i := range out {
		out[i].Href = ticketFilterURL(out[i].Value, kind)
	}
	return out
}

// TicketKindNone : la valeur de ?kind= qui montre les tickets non classés.
const TicketKindNone = "none"

// normalizeTicketKind : "", "none" ou un type connu ; toute autre valeur
// retombe sur « tous types » (un vieux favori ne casse pas la page).
func normalizeTicketKind(value string) string {
	if value == TicketKindNone {
		return value
	}
	if k, ok := tickets.ParseKind(value); ok {
		return string(k)
	}
	return ""
}

func ticketKindMatches(t tickets.Ticket, kind string) bool {
	switch kind {
	case "":
		return true
	case TicketKindNone:
		return t.EffectiveKind() == ""
	}
	return string(t.EffectiveKind()) == kind
}

// BuildTicketKindFilters : « Tous types », puis chaque type qui a au moins
// un ticket (ou celui demandé), puis « Non classé ». Les comptes et les
// liens respectent le filtre de statut status.
func BuildTicketKindFilters(list []tickets.Ticket, status, kind string) []TicketFilter {
	status, kind = normalizeTicketFilter(status), normalizeTicketKind(kind)
	counts := map[tickets.Kind]int{}
	total := 0
	for _, t := range list {
		if ticketMatches(t, status) {
			counts[t.EffectiveKind()]++
			total++
		}
	}
	out := []TicketFilter{{Value: "", Label: "Tous types", Count: total, Active: kind == ""}}
	for _, k := range tickets.AllKinds {
		if counts[k] == 0 && string(k) != kind {
			continue
		}
		out = append(out, TicketFilter{Value: string(k), Label: k.Label(), Count: counts[k], Active: string(k) == kind})
	}
	if counts[""] > 0 || kind == TicketKindNone {
		out = append(out, TicketFilter{Value: TicketKindNone, Label: tickets.Kind("").Label(), Count: counts[""], Active: kind == TicketKindNone})
	}
	for i := range out {
		out[i].Href = ticketFilterURL(status, out[i].Value)
	}
	return out
}

// ticketFilterURL : l'adresse d'une pastille, qui garde l'autre filtre.
func ticketFilterURL(status, kind string) string {
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	if len(q) == 0 {
		return "/tickets"
	}
	return "/tickets?" + q.Encode()
}

// ticketKindChipClass : la pastille d'un type dans la liste.
func ticketKindChipClass(k tickets.Kind) string {
	if k == "" {
		return "chip"
	}
	return "chip chip-kind-" + string(k)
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
	// Sensitive : à relire en priorité (Ticket.IsSensitive : fichier
	// sensible ou lien symbolique versionné).
	Sensitive bool
	// Hidden : absent du diff affiché (coupé).
	Hidden bool
}

// ticketDiffFiles : les fichiers touchés — la liste complète enregistrée,
// pas celle du diff coupé —, sensibles et absents du diff signalés.
func ticketDiffFiles(t tickets.Ticket) []TicketDiffFile {
	hidden := map[string]bool{}
	for _, p := range t.HiddenFiles() {
		hidden[p] = true
	}
	var out []TicketDiffFile
	for _, p := range t.Files() {
		out = append(out, TicketDiffFile{Path: p, Sensitive: t.IsSensitive(p), Hidden: hidden[p]})
	}
	return out
}

// ticketSensitiveFiles : les fichiers sensibles touchés (liste complète),
// séparés par des virgules ("" : aucun).
func ticketSensitiveFiles(t tickets.Ticket) string {
	var out []string
	for _, p := range t.Files() {
		if t.IsSensitive(p) {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

// ticketHiddenCount : combien de fichiers touchés manquent au diff affiché.
func ticketHiddenCount(t tickets.Ticket) int {
	return len(t.HiddenFiles())
}

// ticketAcceptClippedConfirm : la question posée avant de mettre en
// service un diff tronqué (texte échappé par templ).
func ticketAcceptClippedConfirm(t tickets.Ticket) string {
	return fmt.Sprintf("Diff tronqué : %d fichier(s) n'ont pas été affichés. Mettre en service la branche entière (%s) ?", ticketHiddenCount(t), t.Branch)
}

// ticketHasDiff : le diff du ticket touche au moins un fichier, donc la
// page a quelque chose à montrer avant « Mettre en service ».
func ticketHasDiff(t tickets.Ticket) bool {
	return len(tickets.ChangedFiles(t.Diff)) > 0
}

// ticketDiffClipped : le diff gardé en base a été tronqué (clip).
func ticketDiffClipped(t tickets.Ticket) bool {
	return t.DiffClipped()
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
