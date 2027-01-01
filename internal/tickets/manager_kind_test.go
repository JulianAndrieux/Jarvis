package tickets

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestManager_CreateWithKind(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	ctx := context.Background()
	tk, err := m.CreateWith(ctx, NewTicket{Title: "T", Kind: KindErgonomics})
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Kind != KindErgonomics || got.Status != Draft {
		t.Errorf("stored kind %q status %s, want %q %s", got.Kind, got.Status, KindErgonomics, Draft)
	}
	s.Delete(ctx, tk.ID)
	if _, err := m.CreateWith(ctx, NewTicket{Title: "T", Kind: "xyz"}); err == nil {
		t.Error("CreateWith with an unknown kind: error = nil")
	}
	if list, _ := s.List(ctx, ""); len(list) != 0 {
		t.Errorf("unknown kind: %d ticket(s) created, want 0", len(list))
	}
	tk, err = m.CreateFor(ctx, "T", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, tk.ID); got.Kind != "" {
		t.Errorf("CreateFor: kind %q, want empty", got.Kind)
	}
}

func lastEvent(t *testing.T, s Store, id string) Event {
	t.Helper()
	tk, _, _ := s.Get(context.Background(), id)
	if len(tk.Events) == 0 {
		t.Fatal("no event")
	}
	return tk.Events[len(tk.Events)-1]
}

func TestManager_SetKind(t *testing.T) {
	m, s := newManager(&fakeAnalyst{})
	ctx := context.Background()
	tk, _ := m.Create(ctx, "T", "", "")
	if err := m.SetKind(ctx, tk.ID, KindBug); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, tk.ID)
	if got.Kind != KindBug {
		t.Errorf("kind = %q, want %q", got.Kind, KindBug)
	}
	if e := lastEvent(t, s, tk.ID); e.Kind != EventStatus || e.Author != AuthorUser || e.Text != "Type : Bug" {
		t.Errorf("last event = %+v", e)
	}
	n := len(got.Events)
	if err := m.SetKind(ctx, tk.ID, KindBug); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, tk.ID); len(got.Events) != n {
		t.Errorf("same kind again: %d events, want %d", len(got.Events), n)
	}
	if err := m.SetKind(ctx, tk.ID, ""); err != nil {
		t.Fatal(err)
	}
	if e := lastEvent(t, s, tk.ID); e.Text != "Type : Non classé" {
		t.Errorf("clear: last event %q", e.Text)
	}
	if err := m.SetKind(ctx, tk.ID, Kind("xyz")); err == nil {
		t.Error("unknown kind: error = nil")
	}
	if err := m.SetKind(ctx, "inconnu", KindBug); err == nil || !strings.Contains(err.Error(), "introuvable") {
		t.Errorf("unknown id: error = %v, want « introuvable »", err)
	}
	// Une simple étiquette : changeable à toute étape.
	for _, st := range []Status{Analyzing, Deployed} {
		now := time.Now()
		id := "k-" + string(st)
		s.Create(ctx, Ticket{ID: id, Title: "x", Status: st, CreatedAt: now, UpdatedAt: now})
		if err := m.SetKind(ctx, id, KindAudit); err != nil {
			t.Errorf("status %s: %v", st, err)
		}
		if got, _, _ := s.Get(ctx, id); got.Kind != KindAudit || got.Status != st {
			t.Errorf("status %s: kind %q status %s", st, got.Kind, got.Status)
		}
	}
}
