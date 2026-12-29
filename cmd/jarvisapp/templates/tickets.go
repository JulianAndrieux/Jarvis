package templates

import (
	"encoding/base64"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// renderPlan met en forme le plan de l'agent : sortie d'un modèle, donc
// non fiable — tout le texte est échappé, seuls les titres Markdown
// ("## ...") deviennent des <h4>, le reste garde ses retours à la ligne.
func renderPlan(plan string) templ.Component {
	var b strings.Builder
	var para []string
	flush := func() {
		if len(para) > 0 {
			b.WriteString(`<div class="plan-text">` + html.EscapeString(strings.Join(para, "\n")) + `</div>`)
			para = nil
		}
	}
	for _, line := range strings.Split(plan, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			flush()
			b.WriteString("<h4>" + html.EscapeString(strings.TrimSpace(strings.TrimLeft(trimmed, "#"))) + "</h4>")
			continue
		}
		para = append(para, line)
	}
	flush()
	return templ.Raw(b.String())
}

// pauseClock : l'heure de reprise d'un ticket en pause (limite d'usage de
// Claude).
func pauseClock(t tickets.Ticket) string { return usagelimit.Clock(t.ResumeAt) }

// queueLine : ce qui occupe la file ("" : rien).
func queueLine(list []tickets.Ticket) string {
	cur, ok := tickets.Current(list)
	if !ok {
		return ""
	}
	line := "Un ticket à la fois — en ce moment : « " + cur.Title + " » (" + cur.Status.Label() + ")."
	if cur.Status == tickets.PlanReady || cur.Status == tickets.Review {
		line += " La file attend ta décision : valide-le, demande des changements ou annule-le."
	}
	return line
}

// pausedStageLabel : ce qui reprendra.
func pausedStageLabel(t tickets.Ticket) string {
	if t.PausedStage == tickets.Developing {
		return "développement"
	}
	return "analyse"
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

func eventIcon(e tickets.Event) string {
	switch e.Kind {
	case tickets.EventStep:
		return "🔎"
	case tickets.EventPlan:
		return "📝"
	case tickets.EventError:
		return "⚠️"
	case tickets.EventComment:
		return "💬"
	default:
		return "•"
	}
}

// renderDiff affiche un diff unifié par fichier, lignes colorées. Le diff
// contient du code écrit par un modèle : tout est échappé. Construit en
// Go, comme les blocs de code (templ insérerait des espaces dans le
// <pre>).
func renderDiff(diff string) templ.Component {
	var b strings.Builder
	open := false
	closeFile := func() {
		if open {
			b.WriteString("</pre></div>")
			open = false
		}
	}
	files := 0
	for _, line := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			closeFile()
			name := line
			if i := strings.LastIndex(line, " b/"); i >= 0 {
				name = line[i+3:]
			}
			fmt.Fprintf(&b, `<div class="diff-file"><div class="diff-name">%s</div><pre class="diff">`, html.EscapeString(name))
			open = true
			files++
			continue
		}
		if !open {
			continue
		}
		class := "diff-ctx"
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "index "),
			strings.HasPrefix(line, "new file"), strings.HasPrefix(line, "deleted file"):
			class = "diff-meta"
		case strings.HasPrefix(line, "@@"):
			class = "diff-hunk"
		case strings.HasPrefix(line, "+"):
			class = "diff-add"
		case strings.HasPrefix(line, "-"):
			class = "diff-del"
		}
		fmt.Fprintf(&b, `<span class="diff-line %s">%s</span>`+"\n", class, html.EscapeString(strings.ReplaceAll(line, "\t", "    ")))
	}
	closeFile()
	if files == 0 {
		return templ.Raw(`<p class="muted">Aucune modification.</p>`)
	}
	return templ.Raw(b.String())
}

// TicketActions : ce que l'instance permet sur un ticket (jalon 30).
// AgentOption : un agent proposé pour un ticket (jalon 41).
type AgentOption struct {
	Value    string
	Label    string
	Selected bool
}

// TicketsView : la liste des tickets et le formulaire de création.
type TicketsView struct {
	List []tickets.Ticket
	// Agents : le choix de l'agent (vide : un seul agent, pas de choix).
	Agents []AgentOption
	// Autopilot : plan et déploiement sans validation humaine.
	Autopilot bool
}

type TicketActions struct {
	// Agents : changer l'agent du ticket (vide : pas de choix).
	Agents []AgentOption
	// Autopilot : pilote automatique activé.
	Autopilot bool
	// Deploy : déploiement automatique configuré.
	Deploy bool
	// Push : push vers GitHub depuis l'application configuré ; Unpushed :
	// commits de main pas encore sur GitHub (ticket déployé seulement).
	Push bool
	// PushKnown : on sait ce qui manque sur GitHub (Unpushed renseigné).
	PushKnown   bool
	Unpushed    []string
	UnpushedErr string
	// AutoRetryMax : relances automatiques permises (0 : désactivées, rien
	// n'est affiché) ; AutoRetryAt et AutoRetryN : la prochaine relance
	// d'un ticket en échec (date nulle : épuisées ou impossibles).
	AutoRetryMax int
	AutoRetryN   int
	AutoRetryAt  time.Time
}

// autoRetryLine : la prochaine relance automatique d'un ticket en échec.
func autoRetryLine(a TicketActions) string {
	return fmt.Sprintf("↻ Relance automatique %d/%d prévue vers %s — ou relance-la toi-même.", a.AutoRetryN, a.AutoRetryMax, a.AutoRetryAt.Local().Format("15:04"))
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

// issueLocation : « fichier:ligne » d'une remarque de relecture.
func issueLocation(i tickets.ReviewIssue) string {
	if i.Line > 0 {
		return fmt.Sprintf("%s:%d", i.File, i.Line)
	}
	return i.File
}

// pngDataURI : une capture de la relecture visuelle, affichée en ligne.
func pngDataURI(png []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}
