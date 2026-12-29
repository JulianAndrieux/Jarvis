package changes

import (
	"context"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func TestOrigin_AllerRetourParLeContexte(t *testing.T) {
	o := Origin{By: ByAssistant, Ref: "c1/r1", Hold: true}
	got, ok := OriginFrom(WithOrigin(context.Background(), o))
	if !ok || got != o {
		t.Fatalf("OriginFrom = %+v, %v", got, ok)
	}
	if _, ok := OriginFrom(context.Background()); ok {
		t.Error("un contexte nu ne porte pas d'origine")
	}
}

func TestStager_RenseigneLOrigineDepuisLeContexte(t *testing.T) {
	store := NewFakeChangesetStore()
	s := &Stager{Store: store}
	ctx := WithOrigin(localCtx(), Origin{By: ByAssistant, Ref: "c1/r1", Hold: true})
	if err := s.Stage(ctx, titleOp()); err != nil {
		t.Fatal(err)
	}
	if err := s.Stage(localCtx(), titleOp()); err != nil {
		t.Fatal(err)
	}
	ops := pendingOf(t, store)
	if len(ops) != 2 {
		t.Fatalf("%d opérations", len(ops))
	}
	if o := ops[0]; o.By != ByAssistant || o.Ref != "c1/r1" || !o.Hold {
		t.Errorf("opération de l'assistant = %+v", o)
	}
	if o := ops[1]; o.By != "" || o.Ref != "" || o.Hold {
		t.Errorf("opération humaine = %+v", o)
	}
}

func TestRecorder_GardeLOrigine(t *testing.T) {
	j := NewFakeJournal()
	r := &Recorder{Journal: j}
	ctx := WithOrigin(localCtx(), Origin{By: ByAssistant, Ref: "c1/r1", Hold: true})
	r.Record(ctx, titleOp())
	sc := tenancy.LocalScope()
	got, err := j.List(context.Background(), Query{Env: sc.Env})
	if err != nil || len(got) != 1 {
		t.Fatalf("journal = %+v, %v", got, err)
	}
	if got[0].By != ByAssistant || got[0].Ref != "c1/r1" || got[0].Hold {
		t.Errorf("journalisée = %+v (le journal n'a pas d'état en attente)", got[0])
	}
}

// multiApplier : applique tout (ou rend tout en conflit), pour les notes
// et les tâches.
type multiApplier struct{ fakeApplier }

func (a *multiApplier) Kinds() []Kind { return []Kind{KindNote, KindTask} }

func opOn(kind Kind, target string, action Action, hold bool) Op {
	return Op{Kind: kind, Target: target, Field: "title", Action: action, Hold: hold, By: ByAssistant,
		Before: JSON("a"), After: JSON("b")}
}

// stageRaw enregistre des opérations telles quelles (l'origine comprise).
func stageRaw(t *testing.T, s *Stager, ops ...Op) {
	t.Helper()
	for _, o := range ops {
		ctx := localCtx()
		if o.By != "" {
			ctx = WithOrigin(ctx, Origin{By: o.By, Ref: o.Ref, Hold: o.Hold})
		}
		if err := s.Stage(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCommitter_Commit_ValideAussiLesActionsAValider(t *testing.T) {
	store := NewFakeChangesetStore()
	app := &multiApplier{}
	stageRaw(t, &Stager{Store: store}, opOn(KindNote, "n1", Set, true), opOn(KindTask, "t1", Create, true))
	res, err := (&Committer{Staged: store, Appliers: []Applier{app}}).Commit(localCtx(), tenancy.LocalScope())
	if err != nil || res.Applied != 2 {
		t.Fatalf("Commit = %+v, %v", res, err)
	}
	if len(pendingOf(t, store)) != 0 {
		t.Error("le commit manuel valide tout, les actions à valider comprises")
	}
}

func TestCommitter_CommitOps_AppliqueLaSelectionEtCeQuiLaPrecede(t *testing.T) {
	store := NewFakeChangesetStore()
	app := &multiApplier{}
	stageRaw(t, &Stager{Store: store},
		opOn(KindTask, "A", Create, true), opOn(KindTask, "A", Set, true), opOn(KindTask, "A", Set, true),
		opOn(KindNote, "B", Set, true))
	ops := pendingOf(t, store)
	c := &Committer{Staged: store, Appliers: []Applier{app}}
	res, err := c.CommitOps(localCtx(), tenancy.LocalScope(), ops[1].ID)
	if err != nil || res.Applied != 2 {
		t.Fatalf("CommitOps = %+v, %v", res, err)
	}
	left := pendingOf(t, store)
	if len(left) != 2 || left[0].ID != ops[2].ID || left[1].ID != ops[3].ID {
		t.Errorf("restent = %+v, veut le dernier Set de A et B", left)
	}
	res, err = c.CommitOps(localCtx(), tenancy.LocalScope(), "inconnue")
	if err != nil || res.Applied != 0 {
		t.Errorf("CommitOps(inconnue) = %+v, %v", res, err)
	}
	if len(pendingOf(t, store)) != 2 {
		t.Error("une opération inconnue ne valide rien")
	}
}

func TestCommitter_CommitOps_ConflitResteEnAttente(t *testing.T) {
	store := NewFakeChangesetStore()
	app := &multiApplier{fakeApplier{conflict: true}}
	stageRaw(t, &Stager{Store: store}, opOn(KindNote, "n1", Set, true))
	ops := pendingOf(t, store)
	res, err := (&Committer{Staged: store, Appliers: []Applier{app}}).CommitOps(localCtx(), tenancy.LocalScope(), ops[0].ID)
	if err != nil || res.Applied != 0 || len(res.Conflicts) != 1 {
		t.Fatalf("CommitOps = %+v, %v", res, err)
	}
	if len(pendingOf(t, store)) != 1 {
		t.Error("un conflit reste en attente")
	}
}

func TestDiscard_UneCreationEmporteLaSuite(t *testing.T) {
	store := NewFakeChangesetStore()
	stageRaw(t, &Stager{Store: store}, opOn(KindTask, "A", Create, true), opOn(KindTask, "A", Set, true), opOn(KindNote, "B", Set, true))
	ops := pendingOf(t, store)
	sc := tenancy.LocalScope()
	n, err := Discard(context.Background(), store, sc.Env, sc.User, ops[0].ID)
	if err != nil || n != 2 {
		t.Fatalf("Discard = %d, %v", n, err)
	}
	left := pendingOf(t, store)
	if len(left) != 1 || left[0].Target != "B" {
		t.Errorf("restent = %+v", left)
	}
}

func TestDiscard_UneModificationSeule(t *testing.T) {
	store := NewFakeChangesetStore()
	stageRaw(t, &Stager{Store: store}, opOn(KindTask, "A", Set, true), opOn(KindTask, "A", Set, true))
	ops := pendingOf(t, store)
	sc := tenancy.LocalScope()
	n, err := Discard(context.Background(), store, sc.Env, sc.User, ops[0].ID)
	if err != nil || n != 1 {
		t.Fatalf("Discard = %d, %v", n, err)
	}
	if left := pendingOf(t, store); len(left) != 1 || left[0].ID != ops[1].ID {
		t.Errorf("restent = %+v", left)
	}
}

func TestDiscard_Inconnue(t *testing.T) {
	store := NewFakeChangesetStore()
	sc := tenancy.LocalScope()
	if n, err := Discard(context.Background(), store, sc.Env, sc.User, "x"); n != 0 || err != nil {
		t.Errorf("Discard(inconnue) = %d, %v", n, err)
	}
}

func TestDiscard_CloisonneParUser(t *testing.T) {
	store := NewFakeChangesetStore()
	stageRaw(t, &Stager{Store: store}, opOn(KindTask, "A", Create, true))
	ops := pendingOf(t, store)
	sc := tenancy.LocalScope()
	if n, err := Discard(context.Background(), store, sc.Env, "bob", ops[0].ID); n != 0 || err != nil {
		t.Errorf("Discard par un autre user = %d, %v", n, err)
	}
	if len(pendingOf(t, store)) != 1 {
		t.Error("l'opération d'un autre a été retirée")
	}
}
