package webapp

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// jobStoreIndexContract : ce que tout Store doit garantir pour l'import en
// masse (statut « indexé », mode indexation, pages à lire par OCR,
// dossier, hash). Passé par la fake et par MongoStore (-tags=integration) :
// une fake qui divergerait du vrai laisserait passer les bugs (jalon 23).
// Les jobs sont créés dans l'environnement "idx-<stamp>" : l'appelant
// nettoie.
func jobStoreIndexContract(t *testing.T, root Store, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(tenancy.Scope{Env: tenancy.EnvID("idx-" + stamp), Role: tenancy.RoleOwner})
	now := time.Now().Truncate(time.Millisecond)

	mk := func(id, folder string, status Status, hash string) Job {
		t.Helper()
		j := Job{
			ID: id + "-" + stamp, Filename: id + ".pdf", Content: []byte("%PDF " + id),
			Status: status, CreatedAt: now, Folder: folder, SourceHash: hash,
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
		Status: StatusIndexed, IndexOnly: true, OCRPages: 3, Folder: "OneDrive/Factures",
		SourceHash: "abc" + stamp, CreatedAt: now,
	}
	if _, err := s.Create(ctx, main); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(ctx, main.ID)
	if err != nil || !ok {
		t.Fatalf("Get : ok=%v err=%v", ok, err)
	}
	if got.Status != StatusIndexed || !got.IndexOnly || got.OCRPages != 3 || got.Folder != "OneDrive/Factures" || got.SourceHash != main.SourceHash {
		t.Fatalf("relu = %+v", got)
	}

	mk("root", "OneDrive", StatusIndexed, "h-root-"+stamp)
	mk("lookalike", "OneDriveX/a", StatusIndexed, "h-x-"+stamp)
	mk("other", "Autre", StatusDone, "h-o-"+stamp)
	mk("dot", "axb/c", StatusIndexed, "h-d-"+stamp)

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

	eq("Status indexed", ids(ListQuery{Status: StatusIndexed}), "dot.pdf", "lookalike.pdf", "main.pdf", "root.pdf")
	eq("SourceHash", ids(ListQuery{SourceHash: main.SourceHash}), "main.pdf")
	eq("SourceHash inconnu", ids(ListQuery{SourceHash: "nope" + stamp}))
	eq("Folder OneDrive", ids(ListQuery{Folder: "OneDrive"}), "main.pdf", "root.pdf")
	eq("Folder a.b (regex échappée)", ids(ListQuery{Folder: "a.b"}))
	eq("Folder + statut", ids(ListQuery{Folder: "Autre", Status: StatusIndexed}))
	// L'attente du calme avant un déploiement ignore les indexations (elles
	// sont relancées au redémarrage) : ExcludeIndexOnly.
	eq("ExcludeIndexOnly", ids(ListQuery{ExcludeIndexOnly: true}), "other.pdf")

	// Update : le traitement IA remet le mode et les pages OCR à zéro ; le
	// dossier, fixé à la création, ne bouge pas.
	got.Status, got.IndexOnly, got.OCRPages = StatusDone, false, 0
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _, err := s.Get(ctx, main.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != StatusDone || again.IndexOnly || again.OCRPages != 0 || again.Folder != "OneDrive/Factures" {
		t.Fatalf("après Update = %+v", again)
	}
	eq("Status indexed après Update", ids(ListQuery{Status: StatusIndexed}), "dot.pdf", "lookalike.pdf", "root.pdf")
}

func TestFakeStore_IndexContract(t *testing.T) {
	jobStoreIndexContract(t, NewFakeStore(), "fake")
}

func TestNormalizeFolder(t *testing.T) {
	for in, want := range map[string]string{
		`OneDrive\Factures\2024\`: "OneDrive/Factures/2024",
		"/a//b/./c/":              "a/b/c",
		"":                        "",
		"  Perso / Factures ":     "Perso/Factures",
	} {
		got, err := NormalizeFolder(in)
		if err != nil || got != want {
			t.Errorf("NormalizeFolder(%q) = %q, %v ; veut %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"a/../b", "..", `a\..\b`} {
		if _, err := NormalizeFolder(bad); err == nil {
			t.Errorf("NormalizeFolder(%q) : veut une erreur", bad)
		}
	}
}
