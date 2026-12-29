package templates

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// La page des tickets dit ce qui occupe la file, et quand elle attend
// l'utilisateur.
func TestTicketsPage_ShowsWhatHoldsTheQueue(t *testing.T) {
	render := func(list ...tickets.Ticket) string {
		var b bytes.Buffer
		if err := TicketsPage(TicketsView{List: list}).Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	html := render(tickets.Ticket{ID: "a", Title: "Agenda", Status: tickets.Review}, tickets.Ticket{ID: "b", Title: "Projets", Status: tickets.Queued})
	for _, want := range []string{"« Agenda »", "attend ta décision", "En file d&#39;attente"} {
		if !strings.Contains(html, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if html := render(tickets.Ticket{ID: "a", Title: "Agenda", Status: tickets.Failed}); strings.Contains(html, "Un ticket à la fois") {
		t.Error("a failed ticket is shown as holding the queue")
	}
}
