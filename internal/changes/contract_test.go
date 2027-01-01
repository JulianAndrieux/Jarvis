package changes

import (
	"context"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Contrats communs aux implémentations du Journal et du ChangesetStore :
// les fakes ici, Mongo sous le tag integration (audit QUA-10). Ils ne
// lisent que leurs propres environnements (préfixés par stamp : la
// collection Mongo de test est partagée), n'utilisent que des instants
// distincts (Mongo n'a pas de départage à instant égal) à la seconde
// (Mongo stocke à la milliseconde), comparés par Equal.

// contractEnvs : les deux environnements d'un passage du contrat — le
// nettoyage Mongo s'en sert.
func contractEnvs(stamp string) (tenancy.EnvID, tenancy.EnvID) {
	return tenancy.EnvID("A-" + stamp), tenancy.EnvID("B-" + stamp)
}

func journalContract(t *testing.T, j Journal, stamp string) {
	t.Helper()
	ctx := context.Background()
	envA, envB := contractEnvs(stamp)
	base := time.Date(2026, 9, 27, 11, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }

	if err := j.Append(ctx); err != nil {
		t.Fatalf("Append() without op error = %v", err)
	}
	first := Op{ID: stamp + "-1", Env: envA, User: "u-a", Session: "s-a", At: at(0),
		Kind: KindNote, Target: "n1", Label: "Courses", Field: "title", Action: Set,
		Before: `"Avant"`, After: `"Courses"`, BaseVer: 3, By: ByAssistant, Ref: "c1/r1"}
	ops := []Op{
		first,
		{ID: stamp + "-2", Env: envA, User: "u-a", Session: "s-a", At: at(1), Kind: KindNote, Target: "n1", Field: "body", Action: Set},
		{ID: stamp + "-3", Env: envA, User: "u-a", Session: "s-a", At: at(2), Kind: KindDocument, Target: "d1", Field: "tags", Action: Set},
		{ID: stamp + "-4", Env: envB, User: "u-b", Session: "s-b", At: at(3), Kind: KindNote, Target: "n9", Action: Create},
	}
	if err := j.Append(ctx, ops...); err != nil {
		t.Fatalf("Append() error = %v", err)
	}

	got, err := j.List(ctx, Query{Env: envA})
	if err != nil {
		t.Fatalf("List(A) error = %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("List(A) = %d ops, want 3 (the journal is partitioned by environment)", len(got))
	}
	if got[0].Target != "d1" || got[1].Field != "body" || got[2].Field != "title" {
		t.Errorf("List(A) order = %s/%s, %s/%s, %s/%s ; want most recent first",
			got[0].Target, got[0].Field, got[1].Target, got[1].Field, got[2].Target, got[2].Field)
	}
	for _, o := range got {
		if o.Env != envA {
			t.Errorf("op %s from %s listed in %s", o.ID, o.Env, envA)
		}
	}
	g := got[2]
	if g.ID != first.ID || g.Env != first.Env || g.User != first.User || g.Session != first.Session ||
		!g.At.Equal(first.At) || g.Kind != first.Kind || g.Target != first.Target || g.Label != first.Label ||
		g.Field != first.Field || g.Action != first.Action || g.Before != first.Before || g.After != first.After ||
		g.BaseVer != first.BaseVer || g.By != first.By || g.Ref != first.Ref {
		t.Errorf("op after round trip = %+v, want %+v", g, first)
	}

	count := func(q Query) int {
		t.Helper()
		ops, err := j.List(ctx, q)
		if err != nil {
			t.Fatalf("List(%+v) error = %v", q, err)
		}
		return len(ops)
	}
	for _, c := range []struct {
		name string
		q    Query
		want int
	}{
		{"entity history", Query{Env: envA, Kind: KindNote, Target: "n1"}, 2},
		{"user", Query{Env: envA, User: "u-a"}, 3},
		{"other user", Query{Env: envA, User: "u-z"}, 0},
		{"session", Query{Env: envA, Session: "s-a"}, 3},
		{"other session", Query{Env: envA, Session: "s-z"}, 0},
		{"user of B in A", Query{Env: envA, User: "u-b"}, 0},
		{"env B", Query{Env: envB}, 1},
	} {
		if n := count(c.q); n != c.want {
			t.Errorf("%s: List = %d ops, want %d", c.name, n, c.want)
		}
	}

	limited, err := j.List(ctx, Query{Env: envA, Limit: 2})
	if err != nil {
		t.Fatalf("List(limit 2) error = %v", err)
	}
	if len(limited) != 2 || limited[0].Target != "d1" || limited[1].Field != "body" {
		t.Errorf("List(limit 2) = %+v, want the two most recent", limited)
	}

	// Sans environnement, rien : le journal est cloisonné, une requête qui
	// oublie Env ne doit jamais rendre celui de tout le monde.
	if n := count(Query{}); n != 0 {
		t.Errorf("List without environment = %d ops, want 0 (Env is mandatory)", n)
	}
}

func changesetContract(t *testing.T, s ChangesetStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	envA, envB := contractEnvs(stamp)
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }

	if err := s.Stage(ctx); err != nil {
		t.Fatalf("Stage() without op error = %v", err)
	}
	held := Op{ID: stamp + "-0", Env: envA, User: "u", Session: "s", At: at(0), Kind: KindTask, Target: "t1",
		Action: Create, By: ByAssistant, Ref: "c1/r1", Hold: true}
	// Arrivée dans un ordre différent de l'ordre chronologique.
	staged := []Op{
		{ID: stamp + "-2", Env: envA, User: "u", Session: "s", At: at(2), Kind: KindTask, Target: "t1", Field: "done", Action: Set},
		held,
		{ID: stamp + "-1", Env: envA, User: "u", Session: "s", At: at(1), Kind: KindTask, Target: "t1", Field: "title", Action: Set},
		{ID: stamp + "-v", Env: envA, User: "v", Session: "sv", At: at(3), Kind: KindNote, Target: "n1", Action: Create},
		{ID: stamp + "-b", Env: envB, User: "u", Session: "sb", At: at(4), Kind: KindNote, Target: "n2", Action: Create},
	}
	if err := s.Stage(ctx, staged...); err != nil {
		t.Fatalf("Stage() error = %v", err)
	}

	pending := func(env tenancy.EnvID, user tenancy.UserID) []Op {
		t.Helper()
		ops, err := s.Pending(ctx, env, user)
		if err != nil {
			t.Fatalf("Pending(%s, %s) error = %v", env, user, err)
		}
		return ops
	}
	got := pending(envA, "u")
	if len(got) != 3 {
		t.Fatalf("Pending(A, u) = %d ops, want 3 (changeset scoped by environment and user)", len(got))
	}
	for i, want := range []string{stamp + "-0", stamp + "-1", stamp + "-2"} {
		if got[i].ID != want {
			t.Errorf("Pending(A, u)[%d] = %s, want %s (sorted by At ascending)", i, got[i].ID, want)
		}
	}
	if g := got[0]; g.By != ByAssistant || g.Ref != "c1/r1" || !g.Hold || !g.At.Equal(held.At) || g.Session != "s" {
		t.Errorf("assistant op after round trip = %+v, want origin kept", g)
	}
	if g := got[1]; g.By != "" || g.Ref != "" || g.Hold {
		t.Errorf("human op after round trip = %+v, want no origin", g)
	}

	// La portée fait partie du filtre de Drop.
	if err := s.Drop(ctx, envA, "v", stamp+"-1"); err != nil {
		t.Fatalf("Drop(other user) error = %v", err)
	}
	if n := len(pending(envA, "u")); n != 3 {
		t.Errorf("Drop by another user removed an op of u: %d left, want 3", n)
	}
	if err := s.Drop(ctx, envA, "u", stamp+"-1"); err != nil {
		t.Fatalf("Drop() error = %v", err)
	}
	got = pending(envA, "u")
	if len(got) != 2 || got[0].ID != stamp+"-0" || got[1].ID != stamp+"-2" {
		t.Errorf("after Drop, Pending(A, u) = %+v, want only -0 and -2", got)
	}

	if err := s.DropAll(ctx, envA, "u"); err != nil {
		t.Fatalf("DropAll() error = %v", err)
	}
	if n := len(pending(envA, "u")); n != 0 {
		t.Errorf("after DropAll, Pending(A, u) = %d ops, want 0", n)
	}
	if n := len(pending(envA, "v")); n != 1 {
		t.Errorf("DropAll(A, u) touched (A, v): %d ops, want 1", n)
	}
	if n := len(pending(envB, "u")); n != 1 {
		t.Errorf("DropAll(A, u) touched (B, u): %d ops, want 1", n)
	}
}

func TestFakeJournal_Contract(t *testing.T) {
	journalContract(t, NewFakeJournal(), "fake")
}

func TestFakeChangesetStore_Contract(t *testing.T) {
	changesetContract(t, NewFakeChangesetStore(), "fake")
}
