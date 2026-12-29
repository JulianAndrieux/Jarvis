package projects

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type csFixture struct {
	base    Store
	staged  *changes.FakeChangesetStore
	stager  *changes.Stager
	moi     *Service // édite à travers l'overlay
	autre   *Service // écrit directement dans la base
	commit  *changes.Committer
	ctxMoi  context.Context
	ctxAutr context.Context
	scope   tenancy.Scope
	p       Project
}

func newCS(t *testing.T) *csFixture {
	t.Helper()
	base := NewFakeStore()
	staged := changes.NewFakeChangesetStore()
	clock := func() time.Time { return t0 }
	scopeMoi := tenancy.Scope{Env: tenancy.Local, User: "moi", Session: "s-moi", Role: tenancy.RoleMember}
	scopeAutre := tenancy.Scope{Env: tenancy.Local, User: "autre", Session: "s-autre", Role: tenancy.RoleMember}
	f := &csFixture{
		base:    base,
		staged:  staged,
		commit:  &changes.Committer{Staged: staged, Appliers: []changes.Applier{Applier{Base: base}}},
		ctxMoi:  tenancy.WithScope(context.Background(), scopeMoi),
		ctxAutr: tenancy.WithScope(context.Background(), scopeAutre),
		scope:   scopeMoi,
	}
	f.stager = &changes.Stager{Store: staged, Now: clock}
	// Câblé comme l'application : c'est db(ctx) qui choisit l'overlay.
	f.moi = &Service{Store: base, Now: clock, Staged: staged, Stager: f.stager}
	f.autre = &Service{Store: base, Now: clock}
	// Créer un projet est une action immédiate, même avec un changeset.
	p, err := f.moi.Create(f.ctxMoi, "Maison", "Travaux", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := base.For(scopeMoi).GetProject(context.Background(), p.ID); !ok {
		t.Fatal("la création d'un projet n'est pas immédiate")
	}
	f.p = p
	return f
}

func (f *csFixture) pending(t *testing.T) []changes.Op {
	t.Helper()
	ops, err := f.staged.Pending(context.Background(), f.scope.Env, f.scope.User)
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func (f *csFixture) baseLinks(t *testing.T) []Link {
	t.Helper()
	l, err := f.base.For(f.scope).ListLinks(context.Background(), LinkQuery{ProjectID: f.p.ID})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestChangeset_RattachementInvisibleJusquAuCommit(t *testing.T) {
	f := newCS(t)
	if err := f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n1", "Ma note"); err != nil {
		t.Fatal(err)
	}
	if l := f.baseLinks(t); len(l) != 0 {
		t.Fatalf("la base a déjà le rattachement : %+v", l)
	}
	if l, _ := f.moi.Links(f.ctxMoi, f.p.ID); len(l) != 1 || l[0].Target != "n1" || l[0].Label != "Ma note" {
		t.Errorf("je ne vois pas mon rattachement : %+v", l)
	}
	if of, _ := f.moi.ProjectsOf(f.ctxMoi, KindNote, "n1"); len(of) != 1 {
		t.Errorf("ProjectsOf (moi) = %+v", of)
	}
	if l, _ := f.autre.Links(f.ctxAutr, f.p.ID); len(l) != 0 {
		t.Errorf("l'autre voit mon rattachement en attente : %+v", l)
	}
	ops := f.pending(t)
	if len(ops) != 1 || ops[0].Kind != changes.KindProjectLink || ops[0].Action != changes.Create || !strings.Contains(ops[0].Label, "Maison") {
		t.Fatalf("en attente = %+v", ops)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scope)
	if err != nil || len(res.Conflicts) != 0 || res.Applied != 1 {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if l := f.baseLinks(t); len(l) != 1 || l[0].Label != "Ma note" {
		t.Errorf("base après commit = %+v", l)
	}
	if ops := f.pending(t); len(ops) != 0 {
		t.Errorf("reste en attente : %+v", ops)
	}
}

func TestChangeset_DetacherEnAttente(t *testing.T) {
	f := newCS(t)
	if err := f.autre.Attach(f.ctxAutr, f.p.ID, KindEmail, "m1", "Devis"); err != nil {
		t.Fatal(err)
	}
	if err := f.moi.Detach(f.ctxMoi, f.p.ID, KindEmail, "m1"); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.moi.Links(f.ctxMoi, f.p.ID); len(l) != 0 {
		t.Errorf("détaché, je le vois encore : %+v", l)
	}
	if l, _ := f.autre.Links(f.ctxAutr, f.p.ID); len(l) != 1 {
		t.Errorf("l'autre ne le voit plus avant mon commit : %+v", l)
	}
	if res, err := f.commit.Commit(f.ctxMoi, f.scope); err != nil || len(res.Conflicts) != 0 {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if l := f.baseLinks(t); len(l) != 0 {
		t.Errorf("base après commit = %+v", l)
	}
}

func TestChangeset_DetacherPuisRattacher(t *testing.T) {
	f := newCS(t)
	_ = f.autre.Attach(f.ctxAutr, f.p.ID, KindTask, "t1", "Appeler")
	if err := f.moi.Detach(f.ctxMoi, f.p.ID, KindTask, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := f.moi.Attach(f.ctxMoi, f.p.ID, KindTask, "t1", "Appeler"); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.moi.Links(f.ctxMoi, f.p.ID); len(l) != 1 {
		t.Errorf("détaché puis rattaché : %+v", l)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scope)
	if err != nil || len(res.Conflicts) != 0 || res.Applied != 2 {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if l := f.baseLinks(t); len(l) != 1 {
		t.Errorf("base = %+v", l)
	}
}

func TestChangeset_RattachementDejaPresent_Refuse(t *testing.T) {
	f := newCS(t)
	_ = f.autre.Attach(f.ctxAutr, f.p.ID, KindNote, "n1", "x")
	if err := f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n1", "x"); err == nil || !strings.Contains(err.Error(), "déjà") {
		t.Errorf("doublon : %v", err)
	}
	if err := f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n2", "y"); err != nil {
		t.Fatal(err)
	}
	if err := f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n2", "y"); err == nil {
		t.Error("doublon d'un rattachement en attente accepté")
	}
	if ops := f.pending(t); len(ops) != 1 {
		t.Errorf("en attente = %d", len(ops))
	}
}

func TestChangeset_ProjetSupprimeEntreTemps_Conflit(t *testing.T) {
	f := newCS(t)
	_ = f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n1", "x")
	if err := f.autre.Delete(f.ctxAutr, f.p.ID); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scope)
	if err != nil || len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "supprimé") {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if ops := f.pending(t); len(ops) != 1 {
		t.Errorf("le conflit doit rester en attente : %+v", ops)
	}
	if l := f.baseLinks(t); len(l) != 0 {
		t.Errorf("rattachement écrit malgré le conflit : %+v", l)
	}
}

func TestChangeset_RattacheEntreTemps_Conflit(t *testing.T) {
	f := newCS(t)
	_ = f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n1", "x")
	if err := f.autre.Attach(f.ctxAutr, f.p.ID, KindNote, "n1", "x"); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scope)
	if err != nil || len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "déjà rattaché") {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if ops := f.pending(t); len(ops) != 1 {
		t.Errorf("le conflit doit rester en attente : %+v", ops)
	}
}

func TestChangeset_ConsignesParChamp(t *testing.T) {
	f := newCS(t)
	// Champs différents : les deux s'appliquent.
	if _, err := f.moi.Save(f.ctxMoi, f.p.ID, "Maison", "Travaux", "Cite l'artisan."); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := f.moi.Get(f.ctxMoi, f.p.ID); got.Instructions != "Cite l'artisan." {
		t.Errorf("je ne vois pas ma valeur en attente : %+v", got)
	}
	if got, _, _ := f.autre.Get(f.ctxAutr, f.p.ID); got.Instructions != "" {
		t.Errorf("l'autre voit ma valeur en attente : %+v", got)
	}
	if list, _ := f.moi.List(f.ctxMoi); len(list) != 1 || list[0].Instructions != "Cite l'artisan." {
		t.Errorf("List (moi) = %+v", list)
	}
	if _, err := f.autre.Save(f.ctxAutr, f.p.ID, "Maison", "Travaux 2027", ""); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scope)
	if err != nil || len(res.Conflicts) != 0 || res.Applied != 1 {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	got, _, _ := f.autre.Get(f.ctxAutr, f.p.ID)
	if got.Instructions != "Cite l'artisan." || got.Description != "Travaux 2027" {
		t.Errorf("après commit : %+v", got)
	}

	// Même champ : conflit, avec la valeur actuelle.
	if _, err := f.moi.Save(f.ctxMoi, f.p.ID, "Maison", "Travaux 2027", "Version moi"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.autre.Save(f.ctxAutr, f.p.ID, "Maison", "Travaux 2027", "Version autre"); err != nil {
		t.Fatal(err)
	}
	res, err = f.commit.Commit(f.ctxMoi, f.scope)
	if err != nil || len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "modifié entre-temps") || res.Conflicts[0].Current != `"Version autre"` {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if got, _, _ := f.autre.Get(f.ctxAutr, f.p.ID); got.Instructions != "Version autre" {
		t.Errorf("écrasé malgré le conflit : %+v", got)
	}
}

func TestChangeset_AutoCommit(t *testing.T) {
	f := newCS(t)
	f.stager.AutoCommit = f.commit
	if err := f.moi.Attach(f.ctxMoi, f.p.ID, KindNote, "n1", "x"); err != nil {
		t.Fatal(err)
	}
	if l := f.baseLinks(t); len(l) != 1 {
		t.Errorf("commit automatique : base = %+v", l)
	}
	// Une action à valider (mode validation de l'assistant) reste en attente.
	held := changes.WithOrigin(f.ctxMoi, changes.Origin{By: changes.ByAssistant, Hold: true})
	if err := f.moi.Attach(held, f.p.ID, KindNote, "n2", "y"); err != nil {
		t.Fatal(err)
	}
	if l := f.baseLinks(t); len(l) != 1 {
		t.Errorf("action à valider appliquée : %+v", l)
	}
	if ops := f.pending(t); len(ops) != 1 || !ops[0].Hold {
		t.Errorf("en attente = %+v", ops)
	}
}
