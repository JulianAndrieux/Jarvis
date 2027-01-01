package agents

import (
	"context"
	"testing"
	"time"
)

// storeContract est le contrat commun à toute implémentation de Store
// (FakeStore ici, MongoStore sous le tag integration — audit QUA-10).
// Il ne lit que ses propres enregistrements (préfixés par stamp) : la
// collection Mongo de test est partagée. Dates UTC à la seconde (Mongo
// stocke à la milliseconde), comparées par Equal ; aucune hypothèse sur
// l'ordre de List, ni sur nil contre [] pour un historique vide.
func storeContract(t *testing.T, s Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	idA := "contract-" + stamp + "-a"
	idB := "contract-" + stamp + "-b"
	at := func(m int) time.Time { return time.Date(2026, 11, 1, 10, m, 0, 0, time.UTC) }

	mine := func() map[string][]Record {
		t.Helper()
		recs, err := s.List(ctx)
		if err != nil {
			t.Fatalf("List() error = %v", err)
		}
		out := map[string][]Record{}
		for _, r := range recs {
			if r.ID == idA || r.ID == idB {
				out[r.ID] = append(out[r.ID], r)
			}
		}
		return out
	}
	one := func(got map[string][]Record, id string) Record {
		t.Helper()
		if len(got[id]) != 1 {
			t.Fatalf("records for %s = %d, want exactly 1", id, len(got[id]))
		}
		return got[id][0]
	}

	// Premier enregistrement, sans historique.
	if err := s.Save(ctx, Record{ID: idA, Prompt: "v1", UpdatedAt: at(0)}); err != nil {
		t.Fatalf("Save(v1) error = %v", err)
	}
	a := one(mine(), idA)
	if a.Prompt != "v1" || !a.UpdatedAt.Equal(at(0)) || len(a.History) != 0 {
		t.Errorf("after first Save, record = %+v, want prompt v1, updated %v, no history", a, at(0))
	}

	// Second enregistrement : il remplace le premier, historique relu.
	v2 := Record{ID: idA, Prompt: "v2 {{types}}", UpdatedAt: at(1), History: []Version{{Prompt: "v1", At: at(0)}}}
	if err := s.Save(ctx, v2); err != nil {
		t.Fatalf("Save(v2) error = %v", err)
	}
	a = one(mine(), idA)
	if a.Prompt != "v2 {{types}}" || !a.UpdatedAt.Equal(at(1)) {
		t.Errorf("after second Save, record = %+v, want prompt v2 updated %v", a, at(1))
	}
	if len(a.History) != 1 || a.History[0].Prompt != "v1" || !a.History[0].At.Equal(at(0)) {
		t.Errorf("history = %+v, want [{v1 %v}]", a.History, at(0))
	}

	// Un autre agent (prompt vide : prompt par défaut) ne touche pas A.
	if err := s.Save(ctx, Record{ID: idB, Prompt: "", UpdatedAt: at(2)}); err != nil {
		t.Fatalf("Save(B) error = %v", err)
	}
	got := mine()
	b := one(got, idB)
	if b.Prompt != "" || !b.UpdatedAt.Equal(at(2)) {
		t.Errorf("record B = %+v, want empty prompt updated %v", b, at(2))
	}
	if a2 := one(got, idA); a2.Prompt != "v2 {{types}}" || len(a2.History) != 1 {
		t.Errorf("record A changed by saving B: %+v", a2)
	}

	// Historique à deux versions : l'ordre est préservé.
	v3 := Record{ID: idA, Prompt: "v3", UpdatedAt: at(3), History: []Version{{Prompt: "v2 {{types}}", At: at(1)}, {Prompt: "v1", At: at(0)}}}
	if err := s.Save(ctx, v3); err != nil {
		t.Fatalf("Save(v3) error = %v", err)
	}
	a = one(mine(), idA)
	if len(a.History) != 2 || a.History[0].Prompt != "v2 {{types}}" || !a.History[0].At.Equal(at(1)) ||
		a.History[1].Prompt != "v1" || !a.History[1].At.Equal(at(0)) {
		t.Errorf("history = %+v, want [v2 {{types}}, v1] in that order", a.History)
	}
}

func TestFakeStore_Contract(t *testing.T) {
	storeContract(t, NewFakeStore(), "fake")
}
