package notify

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func userScope(env, user string) tenancy.Scope {
	return tenancy.Scope{Env: tenancy.EnvID(env), User: tenancy.UserID(user), Session: "s", Role: tenancy.RoleMember}
}

func ownerScope(env string) tenancy.Scope {
	return tenancy.Scope{Env: tenancy.EnvID(env), User: "owner", Session: "s", Role: tenancy.RoleOwner}
}

func ids(evs []Event) []string {
	out := []string{}
	for _, e := range evs {
		out = append(out, e.Title)
	}
	return out
}

// storeContract : FakeStore et MongoStore passent le même contrat. stamp
// rend les identifiants uniques (collection de test partagée).
func storeContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	env := "env-" + stamp
	s := root.For(userScope(env, "alice"))
	// Dans le passé : l'événement daté de maintenant vient après les autres.
	base := time.Now().UTC().Add(-time.Hour)

	e, err := s.Add(ctx, Event{User: "alice", Kind: KindDocumentDone, Title: "t0", Link: "/documents/1", At: base})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID == "" || e.Env != tenancy.EnvID(env) || !e.At.Equal(base.Truncate(time.Millisecond)) {
		t.Fatalf("Add = %+v", e)
	}
	for i, title := range []string{"t1", "t2", "t3"} {
		if _, err := s.Add(ctx, Event{User: "alice", Kind: KindDocumentDone, Title: title, At: base.Add(time.Duration(i+1) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	// Sans date : maintenant.
	before := time.Now().Add(-time.Second)
	now, err := s.Add(ctx, Event{User: "alice", Kind: KindAssistantReply, Title: "now"})
	if err != nil || now.At.Before(before) {
		t.Fatalf("Add sans date = %+v, %v", now, err)
	}

	got, err := s.Since(ctx, base.Add(time.Minute).Truncate(time.Millisecond), 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"t1", "t2", "t3", "now"}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("Since(t1) = %v, veut %v", ids(got), want)
	}
	got, _ = s.Since(ctx, base.Add(time.Minute).Add(time.Millisecond), 0)
	if want := []string{"t2", "t3", "now"}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("Since(t1+1ms) = %v, veut %v", ids(got), want)
	}
	got, _ = s.Since(ctx, base.Add(-time.Hour), 2)
	if want := []string{"t0", "t1"}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("Since limité = %v, veut %v (les plus anciens d'abord)", ids(got), want)
	}
	got, _ = s.Recent(ctx, 2)
	if want := []string{"now", "t3"}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("Recent = %v, veut %v", ids(got), want)
	}

	if _, ok, err := s.Settings(ctx); ok || err != nil {
		t.Fatalf("Settings(absent) = %v, %v", ok, err)
	}
	at := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	if err := s.SetSettings(ctx, Settings{Disabled: []Category{CatDocuments}, SeenAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	st, ok, err := s.Settings(ctx)
	if err != nil || !ok || !reflect.DeepEqual(st.Disabled, []Category{CatDocuments}) || !st.SeenAt.Equal(at) ||
		st.Env != tenancy.EnvID(env) || st.User != "alice" {
		t.Fatalf("Settings = %+v, %v, %v", st, ok, err)
	}
}

// storeIsolationContract : les événements et réglages d'un user ne se
// voient ni d'un autre user ni d'un autre environnement.
func storeIsolationContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	e1, e2 := "e1-"+stamp, "e2-"+stamp
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	add := func(sc tenancy.Scope, e Event) {
		e.At = at
		if _, err := root.For(sc).Add(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	add(tenancy.System(tenancy.EnvID(e1)), Event{User: "alice", Kind: KindDocumentDone, Title: "alice"})
	add(tenancy.System(tenancy.EnvID(e1)), Event{Kind: KindDocumentDone, Title: "tous"})
	add(tenancy.System(tenancy.EnvID(e1)), Event{OwnerOnly: true, Kind: KindTicketDeployed, Title: "owner"})

	see := func(sc tenancy.Scope) []string {
		got, err := root.For(sc).Since(ctx, at.Add(-time.Minute), 0)
		if err != nil {
			t.Fatal(err)
		}
		r, err := root.For(sc).Recent(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(r) != len(got) {
			t.Errorf("Recent et Since divergent pour %+v : %v / %v", sc, ids(r), ids(got))
		}
		return ids(got)
	}
	if got := see(userScope(e1, "alice")); !reflect.DeepEqual(got, []string{"alice", "tous"}) &&
		!reflect.DeepEqual(got, []string{"tous", "alice"}) {
		t.Errorf("alice dans e1 voit %v", got)
	}
	if got := see(userScope(e1, "bob")); !reflect.DeepEqual(got, []string{"tous"}) {
		t.Errorf("bob dans e1 voit %v", got)
	}
	if got := see(userScope(e2, "alice")); len(got) != 0 {
		t.Errorf("alice dans e2 voit %v", got)
	}
	for _, g := range see(tenancy.System(tenancy.EnvID(e1))) {
		if g == "alice" {
			t.Errorf("une portée de fond voit l'événement d'alice")
		}
	}
	owner := see(ownerScope(e1))
	found := false
	for _, g := range owner {
		found = found || g == "owner"
		if g == "alice" {
			t.Errorf("le propriétaire voit l'événement d'alice")
		}
	}
	if !found {
		t.Errorf("le propriétaire ne voit pas l'événement réservé : %v", owner)
	}

	if err := root.For(userScope(e1, "alice")).SetSettings(ctx, Settings{Disabled: []Category{CatTickets}}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := root.For(userScope(e1, "bob")).Settings(ctx); ok {
		t.Error("bob voit les réglages d'alice")
	}
	if _, ok, _ := root.For(userScope(e2, "alice")).Settings(ctx); ok {
		t.Error("alice dans e2 voit ses réglages de e1")
	}
}

func TestFakeStore_Contract(t *testing.T)  { storeContract(t, NewFakeStore(), "fake") }
func TestFakeStore_Isolation(t *testing.T) { storeIsolationContract(t, NewFakeStore(), "fake") }

// Norme (cf. jalons 43-44) : aucune méthode du Store ne travaille sans
// environnement.
func TestStore_RefusesEveryMethodWithoutScope(t *testing.T) {
	v := reflect.ValueOf(NewFakeStore().For(tenancy.Scope{}))
	ctx := reflect.ValueOf(context.Background())
	checked := 0
	for i := 0; i < v.NumMethod(); i++ {
		if v.Type().Method(i).Name == "For" {
			continue
		}
		m := v.Method(i)
		args := []reflect.Value{ctx}
		for a := 1; a < m.Type().NumIn(); a++ {
			args = append(args, reflect.Zero(m.Type().In(a)))
		}
		var got error
		for _, out := range m.Call(args) {
			if err, ok := out.Interface().(error); ok && err != nil {
				got = err
			}
		}
		if !errors.Is(got, tenancy.ErrNoEnv) {
			t.Errorf("%s sans portée : err = %v, veut tenancy.ErrNoEnv", v.Type().Method(i).Name, got)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("aucune méthode vérifiée")
	}
}
