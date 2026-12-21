package webapp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type folderFixture struct {
	m       *JobManager
	store   *FakeStore
	folders *FakeFolderStore
	journal *changes.FakeJournal
	runner  *tallyRunner
	ctx     context.Context
}

// tallyRunner compte les traitements lancés.
type tallyRunner struct {
	mu sync.Mutex
	n  int
}

func (r *tallyRunner) RunAuto(ctx context.Context, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
	r.mu.Lock()
	r.n++
	r.mu.Unlock()
	return pipeline.Result{}, nil
}

func (r *tallyRunner) RunWithType(ctx context.Context, docType, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
	return r.RunAuto(ctx, path, onProgress)
}

func (r *tallyRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

func newFolderFixture(t *testing.T) *folderFixture {
	t.Helper()
	store := NewFakeStore()
	folders := NewFakeFolderStore()
	journal := changes.NewFakeJournal()
	runner := &tallyRunner{}
	m := NewJobManager(store, runner)
	m.WorkDir = t.TempDir()
	m.Folders = folders
	m.Changes = &changes.Recorder{Journal: journal}
	scope := tenancy.Scope{Env: tenancy.Local, User: "moi", Session: "s1", Role: tenancy.RoleMember}
	m.DefaultScope = scope
	return &folderFixture{m: m, store: store, folders: folders, journal: journal, runner: runner,
		ctx: tenancy.WithScope(context.Background(), scope)}
}

func (f *folderFixture) ops(t *testing.T) []changes.Op {
	t.Helper()
	ops, err := f.journal.List(context.Background(), changes.Query{Env: tenancy.Local})
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func (f *folderFixture) doc(t *testing.T, id, folder string) {
	t.Helper()
	if _, err := f.store.Create(context.Background(), Job{ID: id, Filename: id + ".pdf", Status: StatusDone, CreatedAt: time.Now(), FolderID: folder}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateFolder_ImmediateAndJournaled(t *testing.T) {
	f := newFolderFixture(t)
	a, err := f.m.CreateFolder(f.ctx, "", " Factures ")
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "Factures" || a.ID == "" {
		t.Errorf("dossier = %+v", a)
	}
	if _, ok, _ := f.folders.GetFolder(context.Background(), a.ID); !ok {
		t.Error("la création doit être immédiate")
	}
	ops := f.ops(t)
	if len(ops) != 1 || ops[0].Kind != changes.KindFolder || ops[0].Action != changes.Create || ops[0].Label != "/Factures" {
		t.Errorf("journal = %+v", ops)
	}
	if _, err := f.m.CreateFolder(f.ctx, "", "factures"); !errors.Is(err, ErrFolderExists) {
		t.Errorf("doublon : err = %v", err)
	}
	if _, err := f.m.CreateFolder(f.ctx, "inconnu", "X"); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("parent inconnu : err = %v", err)
	}
	if _, err := f.m.CreateFolder(f.ctx, "", "a/b"); !errors.Is(err, ErrInvalidFolderName) {
		t.Errorf("nom invalide : err = %v", err)
	}
}

func TestEnsureFolderPath(t *testing.T) {
	f := newFolderFixture(t)
	id, err := f.m.EnsureFolderPath(f.ctx, "/A/B/C")
	if err != nil || id == "" {
		t.Fatalf("EnsureFolderPath = (%q, %v)", id, err)
	}
	again, _ := f.m.EnsureFolderPath(f.ctx, "a/b/c")
	if again != id {
		t.Errorf("second appel (casse différente) = %q, veut %q", again, id)
	}
	tree, _ := f.m.FolderTree(f.ctx)
	if tree.Path(id) != "/A/B/C" || len(tree.All()) != 3 {
		t.Errorf("arbre = %+v", tree.All())
	}
	if root, err := f.m.EnsureFolderPath(f.ctx, "/"); err != nil || root != "" {
		t.Errorf("racine = (%q, %v)", root, err)
	}

	// Concurrence : un seul dossier par niveau.
	var wg sync.WaitGroup
	got := make([]string, 10)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got[i], _ = f.m.EnsureFolderPath(f.ctx, "/X/Y")
		}(i)
	}
	wg.Wait()
	for _, g := range got {
		if g == "" || g != got[0] {
			t.Fatalf("identifiants = %v", got)
		}
	}
	all, _ := f.folders.ListFolders(context.Background())
	if len(all) != 5 {
		t.Errorf("%d dossiers, veut 5 (A, B, C, X, Y)", len(all))
	}
}

func TestRenameFolder_MovesSubfoldersAndDocuments(t *testing.T) {
	f := newFolderFixture(t)
	b, _ := f.m.EnsureFolderPath(f.ctx, "/A/B")
	tree, _ := f.m.FolderTree(f.ctx)
	a, _ := tree.Resolve("/A")
	f.doc(t, "dA", a)
	f.doc(t, "dB", b)
	before, _, _ := f.store.Get(context.Background(), "dB")

	if err := f.m.RenameFolder(f.ctx, a, "Z"); err != nil {
		t.Fatal(err)
	}
	tree, _ = f.m.FolderTree(f.ctx)
	if tree.Path(b) != "/Z/B" {
		t.Errorf("chemin de B = %q", tree.Path(b))
	}
	jobs, _ := f.m.List(f.ctx, ListQuery{FolderFilter: true, Folders: tree.Descendants(a)})
	if len(jobs) != 2 {
		t.Errorf("documents du sous-arbre de Z = %d, veut 2", len(jobs))
	}
	if after, _, _ := f.store.Get(context.Background(), "dB"); after.Version != before.Version {
		t.Error("renommer un dossier ne doit réécrire aucun document")
	}
	var found bool
	for _, op := range f.ops(t) {
		if op.Kind == changes.KindFolder && op.Field == "name" && op.Before == `"A"` && op.After == `"Z"` {
			found = true
		}
	}
	if !found {
		t.Errorf("journal = %+v", f.ops(t))
	}
	if err := f.m.RenameFolder(f.ctx, a, "Z"); err != nil {
		t.Errorf("renommer au même nom : %v", err)
	}
}

func TestMoveFolder(t *testing.T) {
	f := newFolderFixture(t)
	b, _ := f.m.EnsureFolderPath(f.ctx, "/A/B")
	c, _ := f.m.EnsureFolderPath(f.ctx, "/C")
	tree, _ := f.m.FolderTree(f.ctx)
	a, _ := tree.Resolve("/A")

	if err := f.m.MoveFolder(f.ctx, a, c); err != nil {
		t.Fatal(err)
	}
	tree, _ = f.m.FolderTree(f.ctx)
	if tree.Path(b) != "/C/A/B" {
		t.Errorf("chemin = %q", tree.Path(b))
	}
	if err := f.m.MoveFolder(f.ctx, a, b); !errors.Is(err, ErrFolderCycle) {
		t.Errorf("sous un descendant : err = %v", err)
	}
	if err := f.m.MoveFolder(f.ctx, a, a); !errors.Is(err, ErrFolderCycle) {
		t.Errorf("sous lui-même : err = %v", err)
	}
	other, _ := f.m.EnsureFolderPath(f.ctx, "/A")
	if err := f.m.MoveFolder(f.ctx, other, c); !errors.Is(err, ErrFolderExists) {
		t.Errorf("collision : err = %v", err)
	}
}

func TestDeleteFolder(t *testing.T) {
	f := newFolderFixture(t)
	empty, _ := f.m.EnsureFolderPath(f.ctx, "/Vide")
	if err := f.m.DeleteFolder(f.ctx, empty); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.folders.GetFolder(context.Background(), empty); ok {
		t.Error("dossier vide non supprimé")
	}

	full, _ := f.m.EnsureFolderPath(f.ctx, "/Plein/Sous")
	tree, _ := f.m.FolderTree(f.ctx)
	plein, _ := tree.Resolve("/Plein")
	f.doc(t, "d1", plein)
	err := f.m.DeleteFolder(f.ctx, plein)
	if !errors.Is(err, ErrFolderNotEmpty) || !strings.Contains(err.Error(), "1 document") || !strings.Contains(err.Error(), "1 sous-dossier") {
		t.Errorf("non vide : err = %v", err)
	}
	if _, ok, _ := f.folders.GetFolder(context.Background(), plein); !ok {
		t.Error("un dossier non vide ne doit jamais être supprimé")
	}
	_ = full
	if err := f.m.DeleteFolder(f.ctx, "inconnu"); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("inconnu : err = %v", err)
	}
}

// Vide dans ma vue (je viens d'en sortir le document, en attente) mais pas
// en base : la suppression est refusée — elle serait immédiate, et
// laisserait le document de la base dans un dossier qui n'existe plus.
func TestDeleteFolder_RefusedWhenOnlyEmptyInMyView(t *testing.T) {
	f, folders := newFolderCS(t)
	seedFolder(t, folders, f.scopeA, "f1", "", "Factures")
	if _, err := f.base.For(f.scopeA).Create(context.Background(), Job{ID: "d1", Filename: "a.pdf", CreatedAt: time.Now(), FolderID: "f1"}); err != nil {
		t.Fatal(err)
	}
	if err := f.moi.SetFolder(f.ctxMoi, "d1", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.moi.DeleteFolder(f.ctxMoi, "f1"); !errors.Is(err, ErrFolderNotEmpty) {
		t.Errorf("err = %v, veut ErrFolderNotEmpty", err)
	}
}

func TestSetFolder_ValidatesAndJournals(t *testing.T) {
	f := newFolderFixture(t)
	a, _ := f.m.EnsureFolderPath(f.ctx, "/A")
	f.doc(t, "d1", "")
	if err := f.m.SetFolder(f.ctx, "d1", "inconnu"); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("dossier inconnu : err = %v", err)
	}
	if err := f.m.SetFolder(f.ctx, "absent", a); err == nil {
		t.Error("document inconnu : pas d'erreur")
	}
	if err := f.m.SetFolder(f.ctx, "d1", a); err != nil {
		t.Fatal(err)
	}
	if j, _, _ := f.store.Get(context.Background(), "d1"); j.FolderID != a {
		t.Errorf("FolderID = %q", j.FolderID)
	}
	n := len(f.ops(t))
	var op changes.Op
	for _, o := range f.ops(t) {
		if o.Kind == changes.KindDocument {
			op = o
		}
	}
	if op.Field != "dossier" || op.Before != `"/"` || op.After != `"/A"` {
		t.Errorf("journal = %+v, veut dossier : / → /A", op)
	}
	if err := f.m.SetFolder(f.ctx, "d1", a); err != nil || len(f.ops(t)) != n {
		t.Errorf("même dossier : err=%v, %d ops (veut %d)", err, len(f.ops(t)), n)
	}
}

func TestMoveDocuments(t *testing.T) {
	f := newFolderFixture(t)
	a, _ := f.m.EnsureFolderPath(f.ctx, "/A")
	f.doc(t, "d1", "")
	f.doc(t, "d2", "")
	n, err := f.m.MoveDocuments(f.ctx, []string{"d1", "absent", "d2"}, a)
	if n != 2 || err == nil || !strings.Contains(err.Error(), "absent") {
		t.Errorf("MoveDocuments = (%d, %v)", n, err)
	}
}

func TestSubmitFile(t *testing.T) {
	f := newFolderFixture(t)
	res, err := f.m.SubmitFile(f.ctx, Submission{Filename: "a.pdf", Content: []byte("%PDF a"), Folder: "/X/Y"})
	if err != nil || res.Duplicate {
		t.Fatalf("SubmitFile = (%+v, %v)", res, err)
	}
	tree, _ := f.m.FolderTree(f.ctx)
	y, ok := tree.Resolve("/X/Y")
	if !ok || res.Job.FolderID != y || res.Path != "/X/Y" {
		t.Errorf("dossier = %q (chemin %q), veut %q", res.Job.FolderID, res.Path, y)
	}
	if stored, _, _ := f.store.Get(context.Background(), res.Job.ID); stored.FolderID != y {
		t.Errorf("FolderID en base = %q : il doit être posé dès la création", stored.FolderID)
	}
	if res.Job.Content != nil {
		t.Error("le job rendu ne doit pas garder le contenu en mémoire")
	}
	waitForStatus(t, f.m, res.Job.ID, StatusDone)

	dup, err := f.m.SubmitFile(f.ctx, Submission{Filename: "copie.pdf", Content: []byte("%PDF a"), Folder: "/Ailleurs"})
	if err != nil || !dup.Duplicate || dup.Job.ID != res.Job.ID || dup.Path != "/X/Y" {
		t.Errorf("doublon = (%+v, %v)", dup, err)
	}
	if n, _ := f.store.Count(context.Background(), ListQuery{}); n != 1 {
		t.Errorf("%d jobs, veut 1", n)
	}
	if _, ok := tree.Resolve("/Ailleurs"); ok {
		t.Error("un doublon ne doit pas créer son dossier de destination")
	}
	time.Sleep(10 * time.Millisecond)
	if f.runner.count() != 1 {
		t.Errorf("%d traitements, veut 1", f.runner.count())
	}

	// Autre environnement : importé.
	otherCtx := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "autre", User: "u", Session: "s", Role: tenancy.RoleMember})
	if r, err := f.m.SubmitFile(otherCtx, Submission{Filename: "a.pdf", Content: []byte("%PDF a")}); err != nil || r.Duplicate {
		t.Errorf("autre environnement = (%+v, %v)", r, err)
	}

	// Deux soumissions simultanées du même contenu : un seul job.
	var wg sync.WaitGroup
	results := make([]SubmitResult, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = f.m.SubmitFile(f.ctx, Submission{Filename: "b.pdf", Content: []byte("%PDF b")})
		}(i)
	}
	wg.Wait()
	if results[0].Duplicate == results[1].Duplicate {
		t.Errorf("concurrence : %+v / %+v, veut un import et un doublon", results[0].Duplicate, results[1].Duplicate)
	}
	// Laisser finir les traitements avant le nettoyage du dossier de travail.
	for _, r := range results {
		if !r.Duplicate {
			waitForStatus(t, f.m, r.Job.ID, StatusDone)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.runner.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
}

func TestSubmit_DoesNotKeepContentInJob(t *testing.T) {
	f := newFolderFixture(t)
	job, err := f.m.SubmitWithTags(f.ctx, "a.pdf", []byte("%PDF"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if job.Content != nil {
		t.Error("Content gardé en mémoire jusqu'au tour du job")
	}
	waitForStatus(t, f.m, job.ID, StatusDone)
}
