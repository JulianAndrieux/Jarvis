package projects

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func envScope(env tenancy.EnvID) tenancy.Scope {
	return tenancy.Scope{Env: env, User: "u", Session: "s", Role: tenancy.RoleMember}
}

var t0 = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func linkIDs(ls []Link) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.ID)
	}
	return out
}

// storeContract : FakeStore et MongoStore passent le même contrat. stamp
// rend les identifiants uniques (collections de test partagées).
func storeContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(envScope(tenancy.EnvID("C-" + stamp)))
	id := func(n string) string { return n + "-" + stamp }

	p := Project{ID: id("maison"), Name: "Maison", Description: "Travaux", Instructions: "Cite l'artisan.", CreatedAt: t0, UpdatedAt: t0, Version: 1}
	if err := s.CreateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetProject(ctx, p.ID)
	if err != nil || !ok {
		t.Fatalf("GetProject = %v, %v", ok, err)
	}
	if got.Name != "Maison" || got.Description != "Travaux" || got.Instructions != "Cite l'artisan." || got.Version < 1 || got.Env != tenancy.EnvID("C-"+stamp) || !got.CreatedAt.Equal(t0) {
		t.Errorf("GetProject = %+v", got)
	}
	if _, ok, err := s.GetProject(ctx, id("absent")); ok || err != nil {
		t.Errorf("GetProject(absent) = %v, %v", ok, err)
	}
	if err := s.CreateProject(ctx, Project{ID: id("assur"), Name: "assurances", CreatedAt: t0, Version: 1}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range list {
		names = append(names, x.Name)
	}
	if !reflect.DeepEqual(names, []string{"assurances", "Maison"}) {
		t.Errorf("ListProjects (par nom, sans casse) = %v", names)
	}

	later := t0.Add(time.Hour)
	if err := s.SetProjectText(ctx, p.ID, FieldInstructions, "Toujours le nom de l'artisan.", later); err != nil {
		t.Fatal(err)
	}
	got2, _, _ := s.GetProject(ctx, p.ID)
	if got2.Instructions != "Toujours le nom de l'artisan." || got2.Version <= got.Version || !got2.UpdatedAt.Equal(later) || got2.Name != "Maison" {
		t.Errorf("après SetProjectText : %+v", got2)
	}
	if err := s.SetProjectText(ctx, id("absent"), FieldName, "x", later); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetProjectText(absent) = %v", err)
	}
	if err := s.SetProjectText(ctx, p.ID, Field("inconnu"), "x", later); err == nil {
		t.Error("SetProjectText(champ inconnu) accepté")
	}

	l := Link{ProjectID: p.ID, Kind: KindNote, Target: "n1", Label: "Ma note", CreatedAt: t0}
	if err := s.AddLink(ctx, l); err != nil {
		t.Fatal(err)
	}
	if err := s.AddLink(ctx, l); !errors.Is(err, ErrLinkExists) {
		t.Errorf("AddLink(doublon) = %v", err)
	}
	if err := s.AddLink(ctx, Link{ProjectID: p.ID, Kind: KindFolder, Target: "f1", Label: "/Maison", CreatedAt: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddLink(ctx, Link{ProjectID: id("assur"), Kind: KindNote, Target: "n1", Label: "Ma note", CreatedAt: t0}); err != nil {
		t.Fatal(err)
	}
	links, err := s.ListLinks(ctx, LinkQuery{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{LinkID(p.ID, KindFolder, "f1"), LinkID(p.ID, KindNote, "n1")}; !reflect.DeepEqual(linkIDs(links), want) {
		t.Errorf("ListLinks(projet) = %v, veut %v (le plus récent d'abord)", linkIDs(links), want)
	}
	if links[1].Label != "Ma note" || links[1].Kind != KindNote || links[1].Target != "n1" || links[1].ProjectID != p.ID || links[1].Env != tenancy.EnvID("C-"+stamp) {
		t.Errorf("rattachement relu = %+v", links[1])
	}
	inverse, err := s.ListLinks(ctx, LinkQuery{Kind: KindNote, Target: "n1"})
	if err != nil || len(inverse) != 2 {
		t.Errorf("ListLinks(élément) = %v, %v (deux projets)", linkIDs(inverse), err)
	}

	if err := s.RemoveLink(ctx, p.ID, KindNote, "n1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveLink(ctx, p.ID, KindNote, "n1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RemoveLink(absent) = %v", err)
	}

	if err := s.DeleteProject(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.GetProject(ctx, p.ID); ok {
		t.Error("projet supprimé toujours là")
	}
	if l, _ := s.ListLinks(ctx, LinkQuery{ProjectID: p.ID}); len(l) != 0 {
		t.Errorf("rattachements du projet supprimé : %v", linkIDs(l))
	}
	if l, _ := s.ListLinks(ctx, LinkQuery{ProjectID: id("assur")}); len(l) != 1 {
		t.Errorf("les rattachements d'un autre projet ont disparu : %v", linkIDs(l))
	}
	if err := s.DeleteProject(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteProject(absent) = %v", err)
	}
	_ = s.DeleteProject(ctx, id("assur"))
}

func TestFakeStore_Contract(t *testing.T) { storeContract(t, NewFakeStore(), "fake") }

// Contrat d'isolation : les projets et rattachements d'un environnement
// sont invisibles et intouchables depuis un autre.
func storeIsolationContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	a := root.For(envScope(tenancy.EnvID("A-" + stamp)))
	b := root.For(envScope(tenancy.EnvID("B-" + stamp)))
	id := "iso-" + stamp
	if err := a.CreateProject(ctx, Project{ID: id, Name: "secret", CreatedAt: t0, Version: 1}); err != nil {
		t.Fatal(err)
	}
	if err := a.AddLink(ctx, Link{ProjectID: id, Kind: KindEmail, Target: "m1", CreatedAt: t0}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := b.GetProject(ctx, id); ok || err != nil {
		t.Errorf("B.GetProject = %v, %v", ok, err)
	}
	if l, err := b.ListProjects(ctx); err != nil || len(l) != 0 {
		t.Errorf("B.ListProjects = %d, %v", len(l), err)
	}
	if l, err := b.ListLinks(ctx, LinkQuery{ProjectID: id}); err != nil || len(l) != 0 {
		t.Errorf("B.ListLinks = %d, %v", len(l), err)
	}
	if l, err := b.ListLinks(ctx, LinkQuery{Kind: KindEmail, Target: "m1"}); err != nil || len(l) != 0 {
		t.Errorf("B.ListLinks(élément) = %d, %v", len(l), err)
	}
	if err := b.SetProjectText(ctx, id, FieldName, "x", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("B.SetProjectText = %v", err)
	}
	if err := b.RemoveLink(ctx, id, KindEmail, "m1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("B.RemoveLink = %v", err)
	}
	if err := b.DeleteProject(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("B.DeleteProject = %v", err)
	}
	// Le même identifiant dans un autre environnement : aucune collision.
	if err := b.CreateProject(ctx, Project{ID: id, Name: "de B", CreatedAt: t0, Version: 1}); err != nil {
		t.Errorf("B.CreateProject(même id) = %v", err)
	}
	if err := b.AddLink(ctx, Link{ProjectID: id, Kind: KindEmail, Target: "m1", CreatedAt: t0}); err != nil {
		t.Errorf("B.AddLink(même rattachement) = %v", err)
	}
	if got, ok, _ := a.GetProject(ctx, id); !ok || got.Name != "secret" {
		t.Errorf("A après les écritures de B = %+v, %v", got, ok)
	}
	if l, _ := a.ListLinks(ctx, LinkQuery{ProjectID: id}); len(l) != 1 {
		t.Errorf("rattachements de A = %d", len(l))
	}
	_ = b.DeleteProject(ctx, id)
	if l, _ := a.ListLinks(ctx, LinkQuery{ProjectID: id}); len(l) != 1 {
		t.Errorf("supprimer le projet de B a touché A : %d", len(l))
	}
	_ = a.DeleteProject(ctx, id)
}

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

func TestLinkID(t *testing.T) {
	if got := LinkID("p", KindNote, "n1"); got != "p/note/n1" {
		t.Errorf("LinkID = %q", got)
	}
}

func TestLinkQuery_Matches(t *testing.T) {
	l := Link{ProjectID: "p", Kind: KindNote, Target: "n1"}
	cases := []struct {
		q    LinkQuery
		want bool
	}{
		{LinkQuery{}, true},
		{LinkQuery{ProjectID: "p"}, true},
		{LinkQuery{ProjectID: "q"}, false},
		{LinkQuery{Kind: KindNote, Target: "n1"}, true},
		{LinkQuery{Kind: KindTask, Target: "n1"}, false},
		{LinkQuery{Target: "n2"}, false},
		{LinkQuery{ProjectID: "p", Kind: KindNote, Target: "n1"}, true},
	}
	for _, c := range cases {
		if got := c.q.Matches(l); got != c.want {
			t.Errorf("%+v.Matches = %v, veut %v", c.q, got, c.want)
		}
	}
}

func TestValidKind(t *testing.T) {
	for _, k := range []LinkKind{KindFolder, KindEmail, KindNote, KindTask} {
		if !ValidKind(k) {
			t.Errorf("%s refusé", k)
		}
	}
	if ValidKind("document") || ValidKind("") {
		t.Error("genre inconnu accepté")
	}
}
