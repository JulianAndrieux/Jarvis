package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// --- Ticket « Type de ticket » ---

func TestTicketCreate_WithKind(t *testing.T) {
	s, store := newTicketServer(t, "p")
	rec := postForm(t, s, "/tickets", url.Values{"title": {"T"}, "kind": {"ergonomie"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create = %d, want 303", rec.Code)
	}
	list, _ := store.List(context.Background(), "")
	if len(list) != 1 || list[0].Kind != tickets.KindErgonomics {
		t.Fatalf("stored = %+v", list)
	}
	if rec := postForm(t, s, "/tickets", url.Values{"title": {"T"}, "kind": {"xyz"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown kind = %d, want 400", rec.Code)
	}
}

func TestTicketsPage_KindFilter(t *testing.T) {
	s, store := newTicketServer(t, "p")
	ctx := context.Background()
	now := time.Now()
	store.Create(ctx, tickets.Ticket{ID: "t1", Title: "Bouton trop petit", Kind: tickets.KindErgonomics, Status: tickets.Draft, CreatedAt: now})
	store.Create(ctx, tickets.Ticket{ID: "t2", Title: "Filtre par date", Kind: tickets.KindFeature, Status: tickets.Draft, CreatedAt: now.Add(time.Second)})

	body := get(t, s, "/tickets?kind=ergonomie").Body.String()
	if !strings.Contains(body, "Bouton trop petit") || strings.Contains(body, "Filtre par date") {
		t.Error("kind filter: wrong tickets shown")
	}
	if !strings.Contains(body, `href="/tickets?kind=fonctionnalite"`) {
		t.Error("kind filter: no chip for the other kind")
	}

	body = get(t, s, "/tickets").Body.String()
	for _, want := range []string{"Bouton trop petit", "Filtre par date", "chip-kind-ergonomie", "Ergonomie", "Fonctionnalité", `name="kind"`} {
		if !strings.Contains(body, want) {
			t.Errorf("tickets page lacks %q", want)
		}
	}
}

func TestTicketSetKind(t *testing.T) {
	s, store := newTicketServer(t, "p")
	ctx := context.Background()
	store.Create(ctx, tickets.Ticket{ID: "t1", Title: "T", Status: tickets.Draft, CreatedAt: time.Now()})
	rec := postForm(t, s, "/tickets/t1/kind", url.Values{"kind": {"bug"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="ticket-panel"`) {
		t.Fatalf("set kind = %d, body %q", rec.Code, rec.Body.String())
	}
	if got, _, _ := store.Get(ctx, "t1"); got.Kind != tickets.KindBug {
		t.Errorf("kind = %q, want %q", got.Kind, tickets.KindBug)
	}
	if rec := postForm(t, s, "/tickets/t1/kind", url.Values{"kind": {"xyz"}}); rec.Code != http.StatusConflict {
		t.Errorf("unknown kind = %d, want 409", rec.Code)
	}
	if rec := postForm(t, s, "/tickets/inconnu/kind", url.Values{"kind": {"bug"}}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown ticket = %d, want 404", rec.Code)
	}
}

func TestTicketPanel_ShowsKindSelect(t *testing.T) {
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "t1", Title: "T", Kind: tickets.KindSecurity, Status: tickets.Draft, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/t1").Body.String()
	if !strings.Contains(body, `hx-post="/tickets/t1/kind"`) {
		t.Error("panel lacks the kind form")
	}
	if !strings.Contains(body, `<option value="securite" selected>`) {
		t.Error("current kind not selected")
	}
}
