package mail

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Archivage et « payé » en mode validation (audit SEC-12) : une action de
// l'assistant à valider est mise en attente dans le changeset, jamais
// écrite directement.

var holdNow = time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

type holdFixture struct {
	svc    *Service
	store  *FakeStore
	staged *changes.FakeChangesetStore
	scope  tenancy.Scope
	ctx    context.Context
}

func newHoldFixture(t *testing.T) *holdFixture {
	t.Helper()
	f := &holdFixture{store: NewFakeStore(), staged: changes.NewFakeChangesetStore(), scope: envScope("A")}
	f.svc = &Service{Store: f.store, Now: func() time.Time { return holdNow },
		Stager: &changes.Stager{Store: f.staged}}
	f.ctx = tenancy.WithScope(context.Background(), f.scope)
	if _, err := f.store.For(f.scope).Save(context.Background(), Mail{ID: "m1", Subject: "Facture Acme"}, nil); err != nil {
		t.Fatal(err)
	}
	return f
}

func held(ctx context.Context) context.Context {
	return changes.WithOrigin(ctx, changes.Origin{By: changes.ByAssistant, Ref: "c/r", Hold: true})
}

func (f *holdFixture) mail(t *testing.T) Mail {
	t.Helper()
	m, ok, err := f.store.For(f.scope).Get(context.Background(), "m1")
	if err != nil || !ok {
		t.Fatalf("Get = %v, %v", ok, err)
	}
	return m
}

func (f *holdFixture) pending(t *testing.T) []changes.Op {
	t.Helper()
	ops, err := f.staged.Pending(context.Background(), f.scope.Env, f.scope.User)
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func checkHeldOp(t *testing.T, ops []changes.Op, field string) {
	t.Helper()
	if len(ops) != 1 {
		t.Fatalf("en attente = %+v, veut une opération", ops)
	}
	op := ops[0]
	if op.Kind != changes.KindEmail || op.Target != "m1" || op.Field != field || op.Action != changes.Set ||
		op.Before != "false" || op.After != "true" || !op.Hold || op.By != changes.ByAssistant ||
		op.Ref != "c/r" || op.Label != "Facture Acme" {
		t.Errorf("opération = %+v", op)
	}
}

func TestArchive_HeldByAssistant_StagesInsteadOfWriting(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.Archive(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	if f.mail(t).Archived {
		t.Error("l'email est archivé sans validation")
	}
	checkHeldOp(t, f.pending(t), "archived")
}

func TestMarkPaid_HeldByAssistant_StagesInsteadOfWriting(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.MarkPaid(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	if f.mail(t).Paid {
		t.Error("l'email est marqué payé sans validation")
	}
	checkHeldOp(t, f.pending(t), "paid")
}

// Sans origine à valider (l'interface, le mode « tout de suite »), rien ne
// change : écriture directe, rien en attente.
func TestArchive_NotHeld_WritesDirectly(t *testing.T) {
	for _, ctx := range []func(context.Context) context.Context{
		func(c context.Context) context.Context { return c },
		func(c context.Context) context.Context {
			return changes.WithOrigin(c, changes.Origin{By: changes.ByAssistant, Ref: "c/r"})
		},
	} {
		f := newHoldFixture(t)
		if err := f.svc.Archive(ctx(f.ctx), "m1"); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.MarkPaid(ctx(f.ctx), "m1"); err != nil {
			t.Fatal(err)
		}
		if m := f.mail(t); !m.Archived || !m.Paid {
			t.Errorf("email = archivé %v, payé %v, veut écrit directement", m.Archived, m.Paid)
		}
		if ops := f.pending(t); len(ops) != 0 {
			t.Errorf("en attente = %+v", ops)
		}
	}
}

func TestArchive_HeldWithoutStager_Refuses(t *testing.T) {
	f := newHoldFixture(t)
	f.svc.Stager = nil
	if err := f.svc.Archive(held(f.ctx), "m1"); !errors.Is(err, ErrHoldNeedsChangeset) {
		t.Errorf("Archive = %v, veut ErrHoldNeedsChangeset", err)
	}
	if err := f.svc.MarkPaid(held(f.ctx), "m1"); !errors.Is(err, ErrHoldNeedsChangeset) {
		t.Errorf("MarkPaid = %v, veut ErrHoldNeedsChangeset", err)
	}
	if m := f.mail(t); m.Archived || m.Paid {
		t.Errorf("email écrit : %+v", m)
	}
}

func TestArchive_HeldUnknownEmail(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.Archive(held(f.ctx), "inconnu"); err == nil {
		t.Error("Archive(inconnu) = nil")
	}
	if ops := f.pending(t); len(ops) != 0 {
		t.Errorf("en attente = %+v", ops)
	}
}

// --- Applier ---

func (f *holdFixture) commit(t *testing.T) changes.CommitResult {
	t.Helper()
	c := &changes.Committer{Staged: f.staged, Appliers: []changes.Applier{Applier{Base: f.store, Now: func() time.Time { return holdNow }}}}
	res, err := c.Commit(context.Background(), f.scope)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestApplier_AppliesArchivedAndPaid(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.Archive(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.MarkPaid(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	res := f.commit(t)
	if res.Applied != 2 || len(res.Conflicts) != 0 {
		t.Fatalf("commit = %+v", res)
	}
	m := f.mail(t)
	if !m.Archived || !m.ArchivedAt.Equal(holdNow) || !m.Paid || !m.PaidAt.Equal(holdNow) {
		t.Errorf("email = %+v", m)
	}
	if ops := f.pending(t); len(ops) != 0 {
		t.Errorf("restent = %+v", ops)
	}
}

func TestApplier_EmailDeleted_Conflict(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.Archive(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	f.store = NewFakeStore() // l'email a disparu
	res := f.commit(t)
	if res.Applied != 0 || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != "email supprimé entre-temps" {
		t.Errorf("commit = %+v", res)
	}
	if ops := f.pending(t); len(ops) != 1 {
		t.Errorf("en attente = %+v, veut l'opération gardée", ops)
	}
}

func TestApplier_FieldChanged_Conflict(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.Archive(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Archive(f.ctx, "m1"); err != nil { // archivé à la main entre-temps
		t.Fatal(err)
	}
	res := f.commit(t)
	if res.Applied != 0 || len(res.Conflicts) != 1 ||
		res.Conflicts[0].Reason != "ce champ a été modifié entre-temps" || res.Conflicts[0].Current != "true" {
		t.Errorf("commit = %+v", res)
	}
}

func TestApplier_UnknownField_Conflict(t *testing.T) {
	f := newHoldFixture(t)
	if err := f.svc.Stager.Stage(f.ctx, changes.Op{Kind: changes.KindEmail, Target: "m1", Field: "subject",
		Action: changes.Set, Before: `"Facture Acme"`, After: `"x"`}); err != nil {
		t.Fatal(err)
	}
	res := f.commit(t)
	if res.Applied != 0 || len(res.Conflicts) != 1 {
		t.Errorf("commit = %+v", res)
	}
	if f.mail(t).Subject != "Facture Acme" {
		t.Error("champ inconnu écrit")
	}
}

// Une opération de l'environnement A n'atteint pas l'email de même
// identifiant dans B.
func TestApplier_Isolation(t *testing.T) {
	f := newHoldFixture(t)
	b := envScope("B")
	if _, err := f.store.For(b).Save(context.Background(), Mail{ID: "m1", Subject: "Autre"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Archive(held(f.ctx), "m1"); err != nil {
		t.Fatal(err)
	}
	f.commit(t)
	if !f.mail(t).Archived {
		t.Error("l'email de A n'est pas archivé")
	}
	if m, _, _ := f.store.For(b).Get(context.Background(), "m1"); m.Archived {
		t.Error("l'email de B est archivé")
	}
}
