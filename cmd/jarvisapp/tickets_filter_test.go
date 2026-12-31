package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

func filterServer(t *testing.T) *Server {
	t.Helper()
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "t1", Title: "Ticket livré", Status: tickets.Deployed, CreatedAt: time.Now()})
	store.Create(context.Background(), tickets.Ticket{ID: "t2", Title: "Ticket en échec", Status: tickets.Failed, CreatedAt: time.Now()})
	return s
}

func TestTickets_ListHidesDeployedByDefault(t *testing.T) {
	s := filterServer(t)
	body := get(t, s, "/tickets").Body.String()
	if !strings.Contains(body, "Ticket en échec") || strings.Contains(body, "Ticket livré") {
		t.Error("default list should hide deployed tickets only")
	}
	if !strings.Contains(body, "Non déployés") {
		t.Error("default filter chip missing")
	}
}

func TestTickets_ListFilterByStatus(t *testing.T) {
	s := filterServer(t)
	body := get(t, s, "/tickets?status=deploye").Body.String()
	if !strings.Contains(body, "Ticket livré") || strings.Contains(body, "Ticket en échec") {
		t.Error("status=deploye should show only deployed tickets")
	}
	if !strings.Contains(body, `filter-chip active" href="/tickets?status=deploye"`) {
		t.Error("deployed chip not active")
	}
	body = get(t, s, "/tickets?status=all").Body.String()
	if !strings.Contains(body, "Ticket livré") || !strings.Contains(body, "Ticket en échec") {
		t.Error("status=all should show every ticket")
	}
}

func TestTickets_ListUnknownStatusFallsBackToDefault(t *testing.T) {
	s := filterServer(t)
	rec := get(t, s, "/tickets?status=%3Cscript%3E")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Ticket livré") {
		t.Error("unknown status should fall back to the default filter")
	}
	if strings.Contains(body, "%3Cscript") || strings.Contains(body, "&lt;script") {
		t.Error("requested value echoed in the page")
	}
}

func TestTickets_ListEmptyFilterSaysSo(t *testing.T) {
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "t1", Title: "Ticket livré", Status: tickets.Deployed, CreatedAt: time.Now()})
	body := get(t, s, "/tickets").Body.String()
	if !strings.Contains(body, "Aucun ticket non déployé.") || !strings.Contains(body, `href="/tickets?status=all"`) {
		t.Error("empty default filter not explained")
	}
	body = get(t, s, "/tickets?status=echec").Body.String()
	if !strings.Contains(body, "Aucun ticket dans cet état.") {
		t.Error("empty status filter not explained")
	}
}
