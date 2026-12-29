package webapp

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// jobStoreIndexContract : ce que tout Store doit garantir pour l'import en
// masse (statut « indexé », mode indexation, pages à lire par OCR, filtres
// combinés au dossier). Passé par la fake et par MongoStore
// (-tags=integration) : une fake qui divergerait du vrai laisserait passer
// les bugs (jalon 23). Les jobs sont créés dans l'environnement
// "idx-<stamp>" : l'appelant nettoie.
func jobStoreIndexContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(tenancy.Scope{Env: tenancy.EnvID("idx-" + stamp), Role: tenancy.RoleOwner})
	now := time.Now().Truncate(time.Millisecond)

	mk := func(id, folderID string, status Status) Job {
		t.Helper()
		j := Job{
			ID: id + "-" + stamp, Filename: id + ".pdf", Content: []byte("%PDF " + id),
			Status: status, CreatedAt: now, FolderID: folderID, SourceHash: "h-" + id + "-" + stamp,
		}
		if status == StatusIndexed {
			j.IndexOnly = true
		}
		if _, err := s.Create(ctx, j); err != nil {
			t.Fatalf("Create(%s) : %v", id, err)
		}
		return j
	}

	main := Job{
		ID: "main-" + stamp, Filename: "main.pdf", Content: []byte("%PDF main"),
		Status: StatusIndexed, IndexOnly: true, OCRPages: 3, FolderID: "factures",
		SourceHash: "abc" + stamp, CreatedAt: now,
	}
	if _, err := s.Create(ctx, main); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(ctx, main.ID)
	if err != nil || !ok {
		t.Fatalf("Get : ok=%v err=%v", ok, err)
	}
	if got.Status != StatusIndexed || !got.IndexOnly || got.OCRPages != 3 || got.FolderID != "factures" {
		t.Fatalf("relu = %+v", got)
	}

	mk("sub", "factures-2024", StatusIndexed)
	mk("root", "", StatusIndexed)
	mk("other", "autre", StatusDone)
	mk("autre-indexe", "autre", StatusIndexed)

	ids := func(q ListQuery) []string {
		t.Helper()
		jobs, err := s.List(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, j := range jobs {
			out = append(out, j.Filename)
		}
		sort.Strings(out)
		n, err := s.Count(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if n != len(out) {
			t.Fatalf("Count(%+v) = %d, List en rend %d", q, n, len(out))
		}
		return out
	}
	eq := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s = %v, veut %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s = %v, veut %v", name, got, want)
			}
		}
	}

	eq("Status indexed", ids(ListQuery{Status: StatusIndexed}), "autre-indexe.pdf", "main.pdf", "root.pdf", "sub.pdf")
	// Le traitement IA d'un dossier : ses documents indexés, sous-dossiers
	// compris (Folders = le dossier et ses descendants).
	eq("Dossier + sous-dossier, indexés", ids(ListQuery{Status: StatusIndexed, FolderFilter: true, Folders: []string{"factures", "factures-2024"}}), "main.pdf", "sub.pdf")
	eq("Dossier + statut", ids(ListQuery{Status: StatusIndexed, FolderFilter: true, Folders: []string{"autre"}}), "autre-indexe.pdf")
	// L'attente du calme avant un déploiement ignore les indexations (elles
	// sont relancées au redémarrage) : ExcludeIndexOnly.
	eq("ExcludeIndexOnly", ids(ListQuery{ExcludeIndexOnly: true}), "other.pdf")

	// Update : le traitement IA remet le mode et les pages OCR à zéro ; le
	// dossier, qu'Update n'écrit jamais, ne bouge pas.
	got.Status, got.IndexOnly, got.OCRPages = StatusDone, false, 0
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _, err := s.Get(ctx, main.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != StatusDone || again.IndexOnly || again.OCRPages != 0 || again.FolderID != "factures" {
		t.Fatalf("après Update = %+v", again)
	}
	eq("Status indexed après Update", ids(ListQuery{Status: StatusIndexed}), "autre-indexe.pdf", "root.pdf", "sub.pdf")

	// Generated : fixé à la création (fichier créé par l'assistant), relu,
	// jamais effacé par Update.
	gen := Job{ID: "gen-" + stamp, Filename: "Budget.xlsx", Content: []byte("PK gen"), Status: StatusDone,
		Generated: true, CreatedAt: now, SourceHash: "gen-" + stamp}
	if _, err := s.Create(ctx, gen); err != nil {
		t.Fatal(err)
	}
	g, _, err := s.Get(ctx, gen.ID)
	if err != nil || !g.Generated {
		t.Fatalf("Generated relu = %+v (%v)", g, err)
	}
	g.Generated = false
	if err := s.Update(ctx, g); err != nil {
		t.Fatal(err)
	}
	if g, _, _ = s.Get(ctx, gen.ID); !g.Generated {
		t.Fatal("Generated effacé par Update")
	}
}

func TestFakeStore_IndexContract(t *testing.T) {
	jobStoreIndexContract(t, NewFakeStore(), "fake")
}
