package webapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

var longText = strings.Repeat("Contrat d'assurance habitation, article premier. ", 6)

func TestSameContent(t *testing.T) {
	base := Job{ID: "a", Filename: "Facture.PDF", Size: 1200, SourceHash: "h1", SearchText: longText}
	for _, c := range []struct {
		name string
		b    Job
		want DuplicateReason
		ok   bool
	}{
		{"même hash", Job{ID: "b", Filename: "x.pdf", SourceHash: "h1"}, ReasonHash, true},
		{"nom sans casse et taille, empreinte manquante", Job{ID: "b", Filename: "facture.pdf", Size: 1200}, ReasonNameSize, true},
		// Deux empreintes connues et différentes : les octets diffèrent,
		// jamais un doublon (deux IMG_0001.JPG, deux classeurs du même
		// modèle, un contrat signé et son brouillon).
		{"nom et taille, empreintes différentes", Job{ID: "b", Filename: "facture.pdf", Size: 1200, SourceHash: "h2"}, "", false},
		{"même texte, empreintes différentes", Job{ID: "b", Filename: "Facture.PDF", Size: 1200, SourceHash: "h2", SearchText: longText}, "", false},
		{"taille différente", Job{ID: "b", Filename: "facture.pdf", Size: 1201}, "", false},
		// Le texte seul n'est jamais une preuve.
		{"même texte seulement", Job{ID: "b", Filename: "autre.pdf", Size: 9, SearchText: "  " + strings.ToUpper(longText) + "\n"}, "", false},
		{"texte court", Job{ID: "b", Filename: "autre.pdf", SearchText: "Bonjour"}, "", false},
		{"même identifiant", Job{ID: "a", Filename: "Facture.PDF", Size: 1200, SourceHash: "h1"}, "", false},
	} {
		got, ok := SameContent(base, c.b)
		if got != c.want || ok != c.ok {
			t.Errorf("%s : (%q, %v), veut (%q, %v)", c.name, got, ok, c.want, c.ok)
		}
	}
	// Hash vide des deux côtés, taille nulle : jamais un doublon.
	if _, ok := SameContent(Job{ID: "a", Filename: "x.pdf"}, Job{ID: "b", Filename: "x.pdf"}); ok {
		t.Error("taille 0 et hash vide : doublon")
	}
	short := Job{ID: "a", SearchText: "court"}
	if _, ok := SameContent(short, Job{ID: "b", SearchText: "court"}); ok {
		t.Error("texte court : doublon")
	}
	// Noms composés et décomposés (é = e + accent).
	if _, ok := SameContent(Job{ID: "a", Filename: "R\u00e9sum\u00e9.pdf", Size: 3}, Job{ID: "b", Filename: "Re\u0301sume\u0301.PDF", Size: 3}); !ok {
		t.Error("noms NFC/NFD non rapprochés")
	}
	// Une seule empreinte connue : le nom et la taille décident.
	if r, ok := SameContent(Job{ID: "a", Filename: "x.pdf", Size: 3, SourceHash: "h"}, Job{ID: "b", Filename: "X.pdf", Size: 3}); !ok || r != ReasonNameSize {
		t.Errorf("empreinte d'un seul côté : (%q, %v)", r, ok)
	}
}

func TestMergeDuplicateGroups(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	j := func(id string, d int) Job {
		return Job{ID: id, CreatedAt: t0.Add(time.Duration(d) * time.Hour), Result: &pipeline.Result{}, Thumbnail: []byte("png"), SearchText: "lourd"}
	}
	hash := []DuplicateGroup{
		{Reason: ReasonHash, Key: "h1", Jobs: []Job{j("b", 2), j("a", 1)}},
		{Reason: ReasonHash, Key: "h2", Jobs: []Job{j("solo", 3)}},
	}
	name := []DuplicateGroup{
		{Reason: ReasonNameSize, Key: "f.pdf|10", Jobs: []Job{j("a", 1), j("b", 2)}}, // compris dans h1
		{Reason: ReasonNameSize, Key: "g.pdf|10", Jobs: []Job{j("d", 5), j("c", 4)}},
	}
	groups, more := mergeDuplicateGroups(hash, name, 10)
	if more || len(groups) != 2 {
		t.Fatalf("groupes = %+v, more = %v", groups, more)
	}
	if groups[0].Key != "h1" || groups[0].Jobs[0].ID != "a" || groups[0].Jobs[1].ID != "b" {
		t.Errorf("premier groupe = %+v (le plus ancien d'abord)", groups[0])
	}
	if groups[1].Key != "g.pdf|10" || groups[1].Jobs[0].ID != "c" {
		t.Errorf("second groupe = %+v", groups[1])
	}
	for _, g := range groups {
		for _, m := range g.Jobs {
			if m.Result != nil || m.Thumbnail != nil || m.SearchText != "" {
				t.Errorf("champ lourd gardé : %+v", m)
			}
		}
	}
	groups, more = mergeDuplicateGroups(hash, name, 1)
	if !more || len(groups) != 1 {
		t.Errorf("limite 1 : %d groupes, more = %v", len(groups), more)
	}
}

// duplicatesContract : ce que tout Store garantit pour la recherche de
// doublons. Passé par la fake et par MongoStore (-tags=integration). Les
// jobs sont créés dans l'environnement "dup-<stamp>" : l'appelant nettoie.
func duplicatesContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(tenancy.Scope{Env: tenancy.EnvID("dup-" + stamp), Role: tenancy.RoleOwner})
	other := root.For(tenancy.Scope{Env: tenancy.EnvID("dupB-" + stamp), Role: tenancy.RoleOwner})
	now := time.Now().Truncate(time.Millisecond)
	mk := func(st Store, id, name string, size int64, hash string, age int) {
		t.Helper()
		if _, err := st.Create(ctx, Job{ID: id + "-" + stamp, Filename: name, Size: size, SourceHash: hash,
			Status: StatusDone, CreatedAt: now.Add(-time.Duration(age) * time.Hour), Thumbnail: []byte("png"),
			Result: &pipeline.Result{SearchText: "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	mk(s, "h-new", "copie.pdf", 10, "H-"+stamp, 1)
	mk(s, "h-old", "original.pdf", 10, "H-"+stamp, 5)
	mk(s, "n-a", "Releve.pdf", 77, "N1-"+stamp, 3)
	mk(s, "n-b", "releve.PDF", 77, "", 2) // importé sans empreinte
	// Même nom et taille, empreintes connues et différentes : pas des
	// doublons (deux IMG_0001.JPG).
	mk(s, "i-a", "IMG_0001.JPG", 88, "I1-"+stamp, 8)
	mk(s, "i-b", "img_0001.jpg", 88, "I2-"+stamp, 9)
	mk(s, "seul", "seul.pdf", 5, "S-"+stamp, 4)
	mk(s, "vide", "vide.pdf", 0, "", 6)
	mk(s, "vide2", "vide.pdf", 0, "", 7)
	// Même hash dans un autre environnement : pas un doublon.
	mk(other, "ailleurs", "copie.pdf", 10, "H-"+stamp, 0)

	groups, more, err := s.Duplicates(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if more || len(groups) != 2 {
		t.Fatalf("groupes = %+v (more = %v), veut 2", groups, more)
	}
	byReason := map[DuplicateReason]DuplicateGroup{}
	for _, g := range groups {
		byReason[g.Reason] = g
		for _, m := range g.Jobs {
			if m.Thumbnail != nil || m.Result != nil {
				t.Errorf("champ lourd chargé : %+v", m)
			}
		}
	}
	h := byReason[ReasonHash]
	if len(h.Jobs) != 2 || h.Jobs[0].ID != "h-old-"+stamp || h.Jobs[1].ID != "h-new-"+stamp {
		t.Errorf("groupe par hash = %+v (le plus ancien d'abord)", h.Jobs)
	}
	n := byReason[ReasonNameSize]
	if len(n.Jobs) != 2 || n.Jobs[0].ID != "n-a-"+stamp || n.Jobs[1].ID != "n-b-"+stamp {
		t.Errorf("groupe par nom et taille = %+v", n.Jobs)
	}
	if groups, more, err := s.Duplicates(ctx, 1); err != nil || len(groups) != 1 || !more {
		t.Errorf("limite 1 : %d groupes, more = %v, err = %v", len(groups), more, err)
	}
	if groups, _, err := other.Duplicates(ctx, 0); err != nil || len(groups) != 0 {
		t.Errorf("autre environnement : %+v, %v", groups, err)
	}
}

func TestFakeStore_DuplicatesContract(t *testing.T) {
	duplicatesContract(t, NewFakeStore(), "fake")
}

// Un doublon que je supprime (en attente) ne forme plus de groupe pour moi ;
// un autre user le voit toujours.
func TestOverlay_Duplicates_IgnoresMyPendingDeletes(t *testing.T) {
	f := newDocCS(t)
	for _, id := range []string{"d1", "d2"} {
		if _, err := f.base.For(f.scopeA).Create(context.Background(), Job{ID: id, Filename: "f.pdf", Size: 4, SourceHash: "H", Status: StatusDone, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.moi.Delete(f.ctxMoi, "d2"); err != nil {
		t.Fatal(err)
	}
	if groups, _, err := f.moi.Duplicates(f.ctxMoi, 0); err != nil || len(groups) != 0 {
		t.Errorf("moi : %+v, %v", groups, err)
	}
	if groups, _, err := f.moi.Duplicates(f.ctxAutr, 0); err != nil || len(groups) != 1 {
		t.Errorf("autre : %+v, %v", groups, err)
	}
}

// dupFixture : deux documents, doublons par hash, dans un environnement
// avec changeset (commit automatique des modifications humaines).
func dupFixture(t *testing.T) *docCS {
	t.Helper()
	f := newDocCS(t)
	ctx := context.Background()
	for _, j := range []Job{
		{ID: "keep", Filename: "contrat.pdf", Size: 10, SourceHash: "H", Status: StatusDone, CreatedAt: time.Now().Add(-time.Hour), SearchText: longText},
		{ID: "copy", Filename: "contrat (1).pdf", Size: 10, SourceHash: "H", Status: StatusDone, CreatedAt: time.Now(), SearchText: longText},
		{ID: "other", Filename: "autre.pdf", Size: 99, SourceHash: "Z", Status: StatusDone, CreatedAt: time.Now()},
	} {
		if _, err := f.base.For(f.scopeM).Create(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func pendingOps(t *testing.T, f *docCS) []changes.Op {
	t.Helper()
	ops, err := f.staged.Pending(context.Background(), f.scopeM.Env, f.scopeM.User)
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func TestJobManager_DeleteDuplicate_Stages(t *testing.T) {
	f := dupFixture(t)
	reason, err := f.moi.DeleteDuplicate(f.ctxMoi, "copy", "keep")
	if err != nil || reason != ReasonHash {
		t.Fatalf("DeleteDuplicate = %q, %v", reason, err)
	}
	ops := pendingOps(t, f)
	if len(ops) != 1 || ops[0].Kind != changes.KindDocument || ops[0].Action != changes.Delete || ops[0].Target != "copy" {
		t.Fatalf("en attente = %+v", ops)
	}
	if _, ok, _ := f.moi.Get(f.ctxMoi, "copy"); ok {
		t.Error("le doublon est encore visible pour moi")
	}
	if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "copy"); !ok {
		t.Error("le doublon a disparu de la base avant le commit")
	}
}

func TestJobManager_DeleteDuplicate_Refusals(t *testing.T) {
	for _, c := range []struct {
		name     string
		prepare  func(t *testing.T, f *docCS)
		id, keep string
		want     error
		text     string
	}{
		{name: "pas un doublon", id: "other", keep: "keep", want: ErrNotDuplicate},
		{name: "même identifiant", id: "keep", keep: "keep", want: ErrNotDuplicate},
		{name: "à garder introuvable", id: "copy", keep: "absent", text: "introuvable"},
		{name: "à supprimer introuvable", id: "absent", keep: "keep", text: "introuvable"},
		{name: "à garder supprimé en attente", id: "copy", keep: "keep", text: "introuvable",
			prepare: func(t *testing.T, f *docCS) {
				if err := f.moi.Delete(f.ctxMoi, "keep"); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "en traitement", id: "copy", keep: "keep", text: "traitement",
			prepare: func(t *testing.T, f *docCS) {
				_ = f.base.For(f.scopeM).Update(context.Background(), Job{ID: "copy", Filename: "contrat (1).pdf", Status: StatusRunning, CreatedAt: time.Now()})
			}},
		{name: "commentaire perdu", id: "copy", keep: "keep", text: "commentaire",
			prepare: func(t *testing.T, f *docCS) {
				_ = f.base.For(f.scopeM).SetComment(context.Background(), "copy", "à garder")
			}},
		{name: "tag perdu", id: "copy", keep: "keep", text: "tag",
			prepare: func(t *testing.T, f *docCS) {
				_ = f.base.For(f.scopeM).SetTags(context.Background(), "copy", []string{"impôts"})
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := dupFixture(t)
			if c.prepare != nil {
				c.prepare(t, f)
			}
			before := len(pendingOps(t, f))
			_, err := f.moi.DeleteDuplicate(f.ctxMoi, c.id, c.keep)
			if err == nil {
				t.Fatal("accepté")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("err = %v, veut %v", err, c.want)
			}
			if c.text != "" && !strings.Contains(err.Error(), c.text) {
				t.Errorf("err = %v, veut %q", err, c.text)
			}
			if after := len(pendingOps(t, f)); after != before {
				t.Errorf("opérations en attente : %d -> %d", before, after)
			}
		})
	}
}

// Les tags et le commentaire du doublon qui existent aussi sur le document
// gardé ne sont pas perdus : la suppression est acceptée.
func TestJobManager_DeleteDuplicate_SharedTagsAccepted(t *testing.T) {
	f := dupFixture(t)
	ctx := context.Background()
	_ = f.base.For(f.scopeM).SetTags(ctx, "copy", []string{"Assurance"})
	_ = f.base.For(f.scopeM).SetTags(ctx, "keep", []string{"assurance", "2026"})
	if _, err := f.moi.DeleteDuplicate(f.ctxMoi, "copy", "keep"); err != nil {
		t.Fatal(err)
	}
}

// Même texte, ou même nom et taille, mais empreintes connues et
// différentes : jamais supprimé (le document gardé n'est pas choisi par
// Jarvis, une version signée pourrait partir).
func TestJobManager_DeleteDuplicate_RefusesDifferentHashes(t *testing.T) {
	f := dupFixture(t)
	ctx := context.Background()
	for _, j := range []Job{
		{ID: "scan", Filename: "scan.pdf", Size: 500, SourceHash: "S", Status: StatusDone, CreatedAt: time.Now(), SearchText: longText},
		{ID: "signe", Filename: "contrat.pdf", Size: 10, SourceHash: "SIGNE", Status: StatusDone, CreatedAt: time.Now(), SearchText: longText},
	} {
		if _, err := f.base.For(f.scopeM).Create(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"scan", "signe"} {
		if _, err := f.moi.DeleteDuplicate(f.ctxMoi, id, "keep"); !errors.Is(err, ErrNotDuplicate) {
			t.Errorf("%s : err = %v", id, err)
		}
	}
	if n := len(pendingOps(t, f)); n != 0 {
		t.Errorf("%d opération(s) en attente", n)
	}
}

// Le contrôle est refait à la validation : si le document à garder a
// disparu entre-temps, valider ne supprime pas la dernière copie.
func TestJobManager_DeleteDuplicate_CommitRechecksKeep(t *testing.T) {
	f := dupFixture(t)
	if _, err := f.moi.DeleteDuplicate(f.ctxMoi, "copy", "keep"); err != nil {
		t.Fatal(err)
	}
	// Un autre user supprime le document gardé, et c'est commité.
	if err := f.base.For(f.scopeA).Delete(context.Background(), "keep"); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != 0 || len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "à garder") {
		t.Errorf("commit = %+v", res)
	}
	if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "copy"); !ok {
		t.Error("la dernière copie a été supprimée")
	}
}

// Un tag ou un commentaire posé sur le doublon après la mise en attente
// n'est pas perdu : la validation devient un conflit.
func TestJobManager_DeleteDuplicate_CommitRechecksLoss(t *testing.T) {
	for name, mutate := range map[string]func(Store) error{
		"tag":         func(s Store) error { return s.SetTags(context.Background(), "copy", []string{"signé"}) },
		"commentaire": func(s Store) error { return s.SetComment(context.Background(), "copy", "original") },
	} {
		t.Run(name, func(t *testing.T) {
			f := dupFixture(t)
			if _, err := f.moi.DeleteDuplicate(f.ctxMoi, "copy", "keep"); err != nil {
				t.Fatal(err)
			}
			if err := mutate(f.base.For(f.scopeA)); err != nil {
				t.Fatal(err)
			}
			res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
			if err != nil {
				t.Fatal(err)
			}
			if res.Applied != 0 || len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, name) {
				t.Errorf("commit = %+v", res)
			}
			if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "copy"); !ok {
				t.Error("supprimé malgré la perte")
			}
		})
	}
}

// Toujours un doublon au commit : la suppression s'applique.
func TestJobManager_DeleteDuplicate_CommitApplies(t *testing.T) {
	f := dupFixture(t)
	if _, err := f.moi.DeleteDuplicate(f.ctxMoi, "copy", "keep"); err != nil {
		t.Fatal(err)
	}
	res, err := f.commit.Commit(f.ctxMoi, f.scopeM)
	if err != nil || res.Applied != 1 || len(res.Conflicts) != 0 {
		t.Fatalf("commit = %+v, %v", res, err)
	}
	if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "copy"); ok {
		t.Error("doublon toujours en base")
	}
	if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "keep"); !ok {
		t.Error("document gardé supprimé")
	}
}

func TestJobManager_DeleteDuplicate_WithoutChangeset(t *testing.T) {
	f := dupFixture(t)
	m := NewJobManager(f.base, &fakeRunner{})
	m.DefaultScope = f.scopeM
	if _, err := m.DeleteDuplicate(f.ctxMoi, "copy", "keep"); !errors.Is(err, ErrDeleteNeedsChangeset) {
		t.Errorf("err = %v", err)
	}
	if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "copy"); !ok {
		t.Error("supprimé sans changeset")
	}
}

func TestJobManager_DeleteDuplicate_BackgroundScope(t *testing.T) {
	f := dupFixture(t)
	bg := tenancy.WithScope(context.Background(), tenancy.System(f.scopeM.Env))
	if _, err := f.moi.DeleteDuplicate(bg, "copy", "keep"); !errors.Is(err, ErrDeleteNeedsChangeset) {
		t.Errorf("err = %v", err)
	}
	if _, ok, _ := f.base.For(f.scopeM).Get(context.Background(), "copy"); !ok {
		t.Error("supprimé par une portée de fond")
	}
}

func TestJobManager_Duplicates(t *testing.T) {
	f := dupFixture(t)
	groups, more, err := f.moi.Duplicates(f.ctxMoi, 0)
	if err != nil || more || len(groups) != 1 || groups[0].Jobs[0].ID != "keep" {
		t.Errorf("Duplicates = %+v, %v, %v", groups, more, err)
	}
}
