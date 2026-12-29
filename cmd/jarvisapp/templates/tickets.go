package templates

import (
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// TicketsView : la liste des tickets et le formulaire de création.
type TicketsView struct {
	List []tickets.Ticket
}

// TicketActions : ce que la page d'un ticket doit savoir en plus de lui.
type TicketActions struct {
	// NextRetry : prochaine relance automatique d'un ticket en échec (nulle :
	// il n'y en aura pas).
	NextRetry time.Time
	// PushFailed : le changement déployé n'a pas pu partir vers GitHub.
	PushFailed bool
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
	}
	return ""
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
