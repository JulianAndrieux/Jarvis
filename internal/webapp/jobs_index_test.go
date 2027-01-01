package webapp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
)

// --- Import en masse : « stocker et indexer », traitement IA à la demande ---

// fakeIndexer simule pipeline.Pipeline.Index : enregistre ses appels et
// rend le résultat prévu.
type fakeIndexer struct {
	result pipeline.Result
	err    error

	mu    sync.Mutex
	calls int
}

func (f *fakeIndexer) Index(ctx context.Context, path string) (pipeline.Result, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return f.result, f.err
}

func (f *fakeIndexer) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// orderRunner compte ses appels et note, dans l'ordre, le contenu du
// fichier reçu (donc quel document a été traité).
type orderRunner struct {
	result pipeline.Result
	mu     sync.Mutex
	order  []string
}

func (r *orderRunner) RunAuto(ctx context.Context, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
	b, _ := os.ReadFile(path)
	r.mu.Lock()
	r.order = append(r.order, string(b))
	r.mu.Unlock()
	return r.result, nil
}

func (r *orderRunner) RunWithType(ctx context.Context, docType, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
	return r.RunAuto(ctx, path, onProgress)
}

func (r *orderRunner) Order() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.order...)
}

// nativeIndex : un document de deux pages, la 1 avec du texte natif, la 2
// sans (scan).
func nativeIndex(text string) pipeline.Result {
	return pipeline.Result{
		Triage:     triage.Result{Pages: []triage.PageResult{{Page: 1, Usable: true}, {Page: 2, Usable: false}}},
		Pages:      []pipeline.PageContent{{Page: 1, Text: text, Source: pipeline.SourceNative}},
		SearchText: text,
	}
}

func newIndexManager(t *testing.T, store Store, runner Runner, idx *fakeIndexer) *JobManager {
	t.Helper()
	m := NewJobManager(store, runner)
	m.WorkDir = t.TempDir()
	m.Indexer = idx
	m.Folders = NewFakeFolderStore()
	return m
}

// folderPath : le chemin lisible du dossier d'un job.
func folderPath(t *testing.T, m *JobManager, folderID string) string {
	t.Helper()
	tree, err := m.FolderTree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return tree.Path(folderID)
}

func TestJobManager_SubmitIndexOnly_NoModelsNoGate(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{}
	idx := &fakeIndexer{result: nativeIndex("bonjour facture")}
	m := newIndexManager(t, store, runner, idx)
	g := gate.New(1)
	release := g.Acquire() // la file des modèles est tenue pendant tout le test
	defer release()
	m.Gate = g

	job, err := m.SubmitIndexOnly(context.Background(), "a.pdf", "Perso/Factures", []byte("%PDF a"))
	if err != nil {
		t.Fatal(err)
	}
	got := waitStatus(t, store, job.ID, StatusIndexed)
	if len(runner.Order()) != 0 {
		t.Fatal("le pipeline complet (modèles) a été appelé")
	}
	if idx.Calls() != 1 {
		t.Fatalf("Index appelé %d fois", idx.Calls())
	}
	if got.SearchText != "bonjour facture" || got.Result == nil || len(got.Result.Pages) != 1 || !got.IndexOnly || got.DocType != "" {
		t.Fatalf("job indexé = %+v", got)
	}
	// Le dossier de destination (modèle de dossiers de main), créé au besoin.
	if p := folderPath(t, m, got.FolderID); p != "/Perso/Factures" {
		t.Fatalf("dossier = %q, veut /Perso/Factures", p)
	}
	if g.Waiting() != 0 {
		t.Fatal("l'indexation a pris un rang dans la file des modèles")
	}
}

func TestJobManager_SubmitIndexOnly_TextIsSearchable(t *testing.T) {
	store := NewFakeStore()
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("quittance de loyer")})
	job, _ := m.SubmitIndexOnly(context.Background(), "a.pdf", "", []byte("%PDF a"))
	waitStatus(t, store, job.ID, StatusIndexed)
	jobs, err := m.List(context.Background(), ListQuery{Search: "quittance"})
	if err != nil || len(jobs) != 1 || jobs[0].ID != job.ID {
		t.Fatalf("recherche : %v %v", jobs, err)
	}
}

func TestJobManager_SubmitIndexOnly_ScanMarkedForOCR(t *testing.T) {
	store := NewFakeStore()
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	job, _ := m.SubmitIndexOnly(context.Background(), "a.pdf", "", []byte("%PDF a"))
	got := waitStatus(t, store, job.ID, StatusIndexed)
	if got.OCRPages != 1 {
		t.Fatalf("OCRPages = %d, veut 1", got.OCRPages)
	}
}

func TestJobManager_SubmitIndexOnly_ConvertsWithIndexConverter(t *testing.T) {
	store := NewFakeStore()
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	normal := &fakeConverter{rendition: formats.Rendition{PDF: []byte("%PDF normal")}}
	bulk := &fakeConverter{rendition: formats.Rendition{PDF: []byte("%PDF bulk")}}
	m.Converter, m.IndexConverter = normal, bulk
	m.Renderer = &fakeThumbRenderer{png: []byte("png")}

	job, err := m.SubmitIndexOnly(context.Background(), "a.docx", "", []byte("PK docx"))
	if err != nil {
		t.Fatal(err)
	}
	got := waitStatus(t, store, job.ID, StatusIndexed)
	if bulk.Calls() != 1 || normal.Calls() != 0 {
		t.Fatalf("conversions : masse=%d normale=%d", bulk.Calls(), normal.Calls())
	}
	if pdf, ok, _ := store.ReadFile(context.Background(), job.ID, FileRendition); !ok || string(pdf) != "%PDF bulk" {
		t.Fatalf("version PDF = %q", pdf)
	}
	if string(got.Thumbnail) != "png" {
		t.Fatalf("miniature = %q", got.Thumbnail)
	}
}

// blockingConverter bloque jusqu'à proceed et compte les conversions
// simultanées.
type blockingConverter struct {
	proceed chan struct{}
	mu      sync.Mutex
	cur     int
	max     int
}

func (c *blockingConverter) Convert(ctx context.Context, f formats.Format, src string) (formats.Rendition, error) {
	c.mu.Lock()
	c.cur++
	if c.cur > c.max {
		c.max = c.cur
	}
	c.mu.Unlock()
	<-c.proceed
	c.mu.Lock()
	c.cur--
	c.mu.Unlock()
	return formats.Rendition{PDF: []byte("%PDF")}, nil
}

func (c *blockingConverter) Max() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.max
}

func TestJobManager_IndexQueue_BoundedAndSeparate(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{}
	m := newIndexManager(t, store, runner, &fakeIndexer{result: nativeIndex("x")})
	bulk := &blockingConverter{proceed: make(chan struct{})}
	m.IndexConverter = bulk
	m.Converter = &fakeConverter{rendition: formats.Rendition{PDF: []byte("%PDF n")}}
	m.IndexConcurrency = 1

	var ids []string
	for i := 0; i < 3; i++ {
		j, err := m.SubmitIndexOnly(context.Background(), fmt.Sprintf("%d.docx", i), "", []byte(fmt.Sprintf("PK %d", i)))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, j.ID)
	}
	time.Sleep(50 * time.Millisecond)

	// Un document importé à la main n'attend pas l'import en masse.
	normal, err := m.Submit(context.Background(), "main.docx", []byte("PK main"))
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, store, normal.ID, StatusDone)

	running, pending := 0, 0
	for _, id := range ids {
		j, _, _ := store.Get(context.Background(), id)
		switch j.Status {
		case StatusRunning:
			running++
		case StatusPending:
			pending++
		}
	}
	if running != 1 || pending != 2 {
		t.Fatalf("en cours=%d en attente=%d, veut 1/2", running, pending)
	}
	close(bulk.proceed)
	for _, id := range ids {
		waitStatus(t, store, id, StatusIndexed)
	}
	if bulk.Max() != 1 {
		t.Fatalf("conversions simultanées = %d, veut 1", bulk.Max())
	}
}

func TestJobManager_SubmitIndexOnly_DoesNotKeepContentInMemory(t *testing.T) {
	store := NewFakeStore()
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	var queued []Job
	var mu sync.Mutex
	m.onIndexQueued = func(j Job) {
		mu.Lock()
		queued = append(queued, j)
		mu.Unlock()
	}
	job, _ := m.SubmitIndexOnly(context.Background(), "a.pdf", "", []byte("%PDF a"))
	waitStatus(t, store, job.ID, StatusIndexed)
	mu.Lock()
	defer mu.Unlock()
	if len(queued) != 1 || queued[0].Content != nil {
		t.Fatalf("job mis en file avec son contenu : %d", len(queued))
	}
}

func TestJobManager_SubmitIndexOnly_DuplicateIgnored(t *testing.T) {
	store := NewFakeStore()
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	ctx := context.Background()
	first, err := m.SubmitIndexOnly(ctx, "a.pdf", "", []byte("%PDF same"))
	if err != nil {
		t.Fatal(err)
	}
	again, err := m.SubmitIndexOnly(ctx, "copie.pdf", "Autre", []byte("%PDF same"))
	if !errors.Is(err, ErrDuplicate) || again.ID != first.ID {
		t.Fatalf("doublon : %v, %s", err, again.ID)
	}
	if n, _ := m.Count(ctx, ListQuery{}); n != 1 {
		t.Fatalf("%d jobs, veut 1", n)
	}
	// Le même contenu dans un autre environnement n'est pas un doublon.
	other := tenancy.WithScope(ctx, tenancy.Scope{Env: "B", Role: tenancy.RoleOwner})
	if _, err := m.SubmitIndexOnly(other, "a.pdf", "", []byte("%PDF same")); err != nil {
		t.Fatalf("autre environnement : %v", err)
	}
	waitStatus(t, store, first.ID, StatusIndexed)
}

// quotaStore simule une base Atlas pleine. Il implémente For : sans lui,
// l'embedding rendrait la fake nue dès que JobManager demande la vue de
// sa portée, et le test ne testerait plus rien.
type quotaCtl struct {
	mu         sync.Mutex
	failCreate bool
	failWrite  bool
	creates    int
}

type quotaStore struct {
	Store
	ctl *quotaCtl
}

func (s quotaStore) For(scope tenancy.Scope) Store {
	return quotaStore{Store: s.Store.For(scope), ctl: s.ctl}
}

func (s quotaStore) Create(ctx context.Context, job Job) (Job, error) {
	s.ctl.mu.Lock()
	s.ctl.creates++
	fail := s.ctl.failCreate
	s.ctl.mu.Unlock()
	if fail {
		return Job{}, fmt.Errorf("webapp: mongo create %s: %w", job.ID, ErrStorageFull)
	}
	return s.Store.Create(ctx, job)
}

func (s quotaStore) WriteFile(ctx context.Context, id string, name FileName, data []byte) error {
	s.ctl.mu.Lock()
	fail := s.ctl.failWrite
	s.ctl.mu.Unlock()
	if fail {
		return fmt.Errorf("webapp: mongo write: %w", ErrStorageFull)
	}
	return s.Store.WriteFile(ctx, id, name, data)
}

func TestJobManager_SubmitIndexOnly_StorageFull_StopsAndPauses(t *testing.T) {
	ctl := &quotaCtl{failCreate: true}
	store := quotaStore{Store: NewFakeStore(), ctl: ctl}
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	ctx := context.Background()

	if _, err := m.SubmitIndexOnly(ctx, "a.pdf", "", []byte("%PDF a")); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("err = %v, veut ErrStorageFull", err)
	}
	ctl.mu.Lock()
	ctl.failCreate = false
	ctl.mu.Unlock()

	// Pendant la pause : refusé sans même essayer d'écrire.
	if _, err := m.SubmitIndexOnly(ctx, "b.pdf", "", []byte("%PDF b")); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("pendant la pause : err = %v", err)
	}
	ctl.mu.Lock()
	if ctl.creates != 1 {
		t.Fatalf("Create appelé %d fois, veut 1", ctl.creates)
	}
	ctl.mu.Unlock()

	now = now.Add(StorageFullPause + time.Second)
	job, err := m.SubmitIndexOnly(ctx, "c.pdf", "", []byte("%PDF c"))
	if err != nil {
		t.Fatalf("après la pause : %v", err)
	}
	// Attendre la fin de l'indexation : sinon elle écrit encore son
	// fichier temporaire pendant le nettoyage de t.TempDir (échec
	// intermittent sous charge).
	waitForStatus(t, m, job.ID, StatusIndexed)
}

// testClock : horloge réglable, lue par les goroutines d'indexation.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestJobManager_StorageFullDuringIndexing_JobLeftPending(t *testing.T) {
	ctl := &quotaCtl{}
	fake := NewFakeStore()
	store := quotaStore{Store: fake, ctl: ctl}
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	clock := &testClock{t: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
	m.now = clock.Now
	m.storagePoll = 2 * time.Millisecond
	bulk := &blockingConverter{proceed: make(chan struct{})}
	m.IndexConverter = bulk
	m.IndexConcurrency = 1
	ctx := context.Background()

	first, _ := m.SubmitIndexOnly(ctx, "a.docx", "", []byte("PK a"))
	second, _ := m.SubmitIndexOnly(ctx, "b.docx", "", []byte("PK b"))
	time.Sleep(30 * time.Millisecond)
	ctl.mu.Lock()
	ctl.failWrite = true // la version PDF du job en cours ne peut pas être écrite
	ctl.mu.Unlock()
	close(bulk.proceed)

	// La file ne garantit pas l'ordre : un des deux échoue, l'autre attend.
	deadline := time.Now().Add(2 * time.Second)
	var a, b Job
	for time.Now().Before(deadline) {
		a, _, _ = fake.Get(ctx, first.ID)
		b, _, _ = fake.Get(ctx, second.ID)
		if a.Status == StatusFailed || b.Status == StatusFailed {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	failed, waiting := a, b
	if b.Status == StatusFailed {
		failed, waiting = b, a
	}
	if failed.Status != StatusFailed || failed.Err != StorageFullMessage {
		t.Fatalf("job en échec = %s %q", failed.Status, failed.Err)
	}
	time.Sleep(50 * time.Millisecond)
	if j, _, _ := fake.Get(ctx, waiting.ID); j.Status != StatusPending || j.Err != "" {
		t.Fatalf("le job suivant = %s %q, veut pending sans erreur", j.Status, j.Err)
	}

	// La pause finie (et de l'espace libéré), le job en attente reprend de
	// lui-même — sans redémarrage.
	ctl.mu.Lock()
	ctl.failWrite = false
	ctl.mu.Unlock()
	clock.Advance(StorageFullPause + time.Second)
	waitStatus(t, fake, waiting.ID, StatusIndexed)

	// Et relancer l'import reprend le fichier en échec, au lieu de le
	// prendre pour un doublon (StorageFullMessage le promet).
	content := []byte("PK a")
	if failed.ID == second.ID {
		content = []byte("PK b")
	}
	again, err := m.SubmitIndexOnly(ctx, failed.Filename, "", content)
	if err != nil || again.ID != failed.ID {
		t.Fatalf("relance du fichier en échec : %s, %v (veut %s, nil)", again.ID, err, failed.ID)
	}
	if got := waitStatus(t, fake, failed.ID, StatusIndexed); got.Err != "" {
		t.Fatalf("erreur restée sur le job repris : %q", got.Err)
	}
	if n, _ := m.Count(ctx, ListQuery{}); n != 2 {
		t.Fatalf("%d jobs, veut 2 (aucun nouveau job créé)", n)
	}
}

// Un job d'indexation resté en attente sans goroutine pour le reprendre
// (redémarrage dans un autre environnement que celui par défaut, par
// exemple) est repris quand on relance l'import ; un job déjà en file dans
// ce processus reste un doublon, sans seconde indexation.
func TestJobManager_SubmitIndexOnly_RelaunchRequeuesStrandedPendingJob(t *testing.T) {
	store := NewFakeStore()
	idx := &fakeIndexer{result: nativeIndex("x")}
	m := newIndexManager(t, store, &orderRunner{}, idx)
	ctx := context.Background()
	content := []byte("%PDF stranded")
	h := fmt.Sprintf("%x", sha256.Sum256(content))
	if _, err := store.Create(ctx, Job{ID: "stranded", Filename: "a.pdf", Content: content,
		Status: StatusPending, IndexOnly: true, SourceHash: h, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, err := m.SubmitIndexOnly(ctx, "a.pdf", "", content)
	if err != nil || got.ID != "stranded" {
		t.Fatalf("relance : %s, %v", got.ID, err)
	}
	waitStatus(t, store, "stranded", StatusIndexed)

	// En file dans ce processus : doublon.
	bulk := &blockingConverter{proceed: make(chan struct{})}
	m.IndexConverter = bulk
	first, err := m.SubmitIndexOnly(ctx, "b.docx", "", []byte("PK b"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SubmitIndexOnly(ctx, "b.docx", "", []byte("PK b")); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("job en file : err = %v, veut ErrDuplicate", err)
	}
	close(bulk.proceed)
	waitStatus(t, store, first.ID, StatusIndexed)
	if idx.Calls() != 2 {
		t.Fatalf("Index appelé %d fois, veut 2", idx.Calls())
	}
}

// Le traitement IA à la demande vise un document indexé (ou un traitement
// en échec, à retenter) — jamais un document déjà traité : pour celui-là,
// la ré-extraction (changer le type) existe déjà.
func TestJobManager_ProcessWithAI_RefusesAlreadyProcessed(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{}
	m := newIndexManager(t, store, runner, &fakeIndexer{})
	indexed(t, store, "done", "", StatusDone)
	if err := m.ProcessWithAI(context.Background(), "done"); !errors.Is(err, ErrNotIndexed) {
		t.Fatalf("document traité : err = %v, veut ErrNotIndexed", err)
	}
	if j, _, _ := store.Get(context.Background(), "done"); j.Status != StatusDone {
		t.Fatalf("statut = %s, veut done intact", j.Status)
	}
	indexed(t, store, "failed", "", StatusFailed)
	if err := m.ProcessWithAI(context.Background(), "failed"); err != nil {
		t.Fatalf("traitement en échec à retenter : %v", err)
	}
	waitStatus(t, store, "failed", StatusDone)
}

func TestJobManager_RecoverOrphaned_RequeuesIndexOnlyJobs(t *testing.T) {
	store := NewFakeStore()
	ctx := context.Background()
	for i := 0; i < 250; i++ {
		store.Create(ctx, Job{ID: fmt.Sprintf("idx-%d", i), Filename: "a.pdf", Content: []byte("%PDF"), Status: StatusPending, IndexOnly: true, CreatedAt: time.Now()})
	}
	store.Create(ctx, Job{ID: "running-idx", Filename: "a.pdf", Content: []byte("%PDF"), Status: StatusRunning, IndexOnly: true, CreatedAt: time.Now()})
	store.Create(ctx, Job{ID: "normal", Filename: "a.pdf", Content: []byte("%PDF"), Status: StatusPending, CreatedAt: time.Now()})

	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	m.IndexConcurrency = 2
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, store, "normal", StatusFailed)
	waitStatus(t, store, "running-idx", StatusIndexed)
	for i := 0; i < 250; i++ {
		waitStatus(t, store, fmt.Sprintf("idx-%d", i), StatusIndexed)
	}
}

// updateRecorder enregistre les Update qui remettent un job en attente.
// Il implémente For (sinon la fake nue serait rendue par JobManager).
type updateRecorder struct {
	Store
	mu      *sync.Mutex
	pending *[]string
}

func (s updateRecorder) For(scope tenancy.Scope) Store {
	return updateRecorder{Store: s.Store.For(scope), mu: s.mu, pending: s.pending}
}

func (s updateRecorder) Update(ctx context.Context, job Job) error {
	if job.Status == StatusPending {
		s.mu.Lock()
		*s.pending = append(*s.pending, job.ID)
		s.mu.Unlock()
	}
	return s.Store.Update(ctx, job)
}

// Au redémarrage pendant un import en masse, des milliers d'indexations
// attendent : RecoverOrphaned (appelé avant que le serveur écoute) ne doit
// pas écrire dans Atlas pour chacune — elles sont déjà « pending ». Seules
// celles qui étaient en cours sont remises en attente.
func TestJobManager_RecoverOrphaned_NoWritePerPendingIndexJob(t *testing.T) {
	fake := NewFakeStore()
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		fake.Create(ctx, Job{ID: fmt.Sprintf("idx-%d", i), Filename: "a.pdf", Content: []byte("%PDF"), Status: StatusPending, IndexOnly: true, CreatedAt: time.Now()})
	}
	fake.Create(ctx, Job{ID: "running-idx", Filename: "a.pdf", Content: []byte("%PDF"), Status: StatusRunning, IndexOnly: true, CreatedAt: time.Now()})
	var mu sync.Mutex
	var requeued []string
	store := updateRecorder{Store: fake, mu: &mu, pending: &requeued}

	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{result: nativeIndex("x")})
	if _, err := m.RecoverOrphaned(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		waitStatus(t, fake, fmt.Sprintf("idx-%d", i), StatusIndexed)
	}
	waitStatus(t, fake, "running-idx", StatusIndexed)
	mu.Lock()
	defer mu.Unlock()
	if len(requeued) != 1 || requeued[0] != "running-idx" {
		t.Fatalf("jobs remis en attente par Update = %v, veut [running-idx] seulement", requeued)
	}
}

// indexed crée un document indexé (version PDF comprise) prêt pour le
// traitement IA, dans le dossier folderID ("" : la racine).
func indexed(t *testing.T, store *FakeStore, id, folderID string, status Status) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.Create(ctx, Job{ID: id, Filename: id + ".docx", Format: string(formats.Word), Content: []byte("PK " + id),
		Status: status, IndexOnly: status == StatusIndexed, OCRPages: 2, FolderID: folderID, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteFile(ctx, id, FileRendition, []byte("%PDF "+id)); err != nil {
		t.Fatal(err)
	}
}

func TestJobManager_ProcessWithAI_RunsFullPipeline(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{result: pipeline.Result{DocType: "facture"}}
	m := newIndexManager(t, store, runner, &fakeIndexer{})
	conv := &fakeConverter{}
	m.Converter = conv
	indexed(t, store, "a", "", StatusIndexed)

	if err := m.ProcessWithAI(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	got := waitStatus(t, store, "a", StatusDone)
	if got.DocType != "facture" || got.IndexOnly || got.OCRPages != 0 {
		t.Fatalf("après traitement IA = %+v", got)
	}
	if o := runner.Order(); len(o) != 1 || o[0] != "%PDF a" {
		t.Fatalf("pipeline : %v", o)
	}
	if conv.Calls() != 0 {
		t.Fatal("la version PDF a été reconvertie")
	}
}

func TestJobManager_ProcessWithAI_LowPriority_NormalSubmitAfterGoesFirst(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{}
	m := newIndexManager(t, store, runner, &fakeIndexer{})
	g := gate.New(1)
	m.Gate = g
	indexed(t, store, "a", "", StatusIndexed)
	release := g.Acquire()

	if err := m.ProcessWithAI(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	waitWaiting(t, g, 1)
	b, err := m.Submit(context.Background(), "b.pdf", []byte("%PDF b"))
	if err != nil {
		t.Fatal(err)
	}
	waitWaiting(t, g, 2)
	release()
	waitStatus(t, store, "a", StatusDone)
	waitStatus(t, store, b.ID, StatusDone)
	if o := runner.Order(); len(o) != 2 || o[0] != "%PDF b" || o[1] != "%PDF a" {
		t.Fatalf("ordre = %v, veut [b a]", o)
	}
}

func waitWaiting(t *testing.T, g *gate.Gate, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for g.Waiting() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d en file, veut %d", g.Waiting(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestJobManager_ProcessWithAI_RefusedWhileRunningOrUnknown(t *testing.T) {
	store := NewFakeStore()
	m := newIndexManager(t, store, &orderRunner{}, &fakeIndexer{})
	indexed(t, store, "p", "", StatusPending)
	indexed(t, store, "r", "", StatusRunning)
	for _, id := range []string{"p", "r"} {
		if err := m.ProcessWithAI(context.Background(), id); !errors.Is(err, ErrBusy) {
			t.Errorf("%s : err = %v, veut ErrBusy", id, err)
		}
	}
	if err := m.ProcessWithAI(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("inconnu : err = %v, veut ErrNotFound", err)
	}
}

func TestJobManager_ProcessFolderWithAI_QueuesIndexedDocsOfFolderOnly(t *testing.T) {
	store := NewFakeStore()
	runner := &orderRunner{}
	m := newIndexManager(t, store, runner, &fakeIndexer{})
	ctx := context.Background()
	mkdir := func(path string) string {
		t.Helper()
		id, err := m.EnsureFolderPath(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	factures, sub2024, autre := mkdir("/Perso/Factures"), mkdir("/Perso/Factures/2024"), mkdir("/Autre")
	for _, id := range []string{"f1", "f2", "f3"} {
		indexed(t, store, id, factures, StatusIndexed)
	}
	indexed(t, store, "sub", sub2024, StatusIndexed)
	indexed(t, store, "other", autre, StatusIndexed)
	indexed(t, store, "root", "", StatusIndexed)
	indexed(t, store, "done", factures, StatusDone)

	if n, err := m.CountFolderForAI(ctx, factures); err != nil || n != 4 {
		t.Fatalf("CountFolderForAI = %d, %v", n, err)
	}
	n, err := m.ProcessFolderWithAI(ctx, factures)
	if err != nil || n != 4 {
		t.Fatalf("ProcessFolderWithAI = %d, %v", n, err)
	}
	for _, id := range []string{"f1", "f2", "f3", "sub"} {
		waitStatus(t, store, id, StatusDone)
	}
	if len(runner.Order()) != 4 {
		t.Fatalf("RunAuto appelé %d fois", len(runner.Order()))
	}
	for _, id := range []string{"other", "root"} {
		if j, _, _ := store.Get(ctx, id); j.Status != StatusIndexed {
			t.Fatalf("%s, hors du dossier, a été traité", id)
		}
	}
}

// La racine (toute la bibliothèque) et un dossier inconnu sont refusés.
func TestJobManager_ProcessFolderWithAI_EmptyFolderRefused(t *testing.T) {
	m := newIndexManager(t, NewFakeStore(), &orderRunner{}, &fakeIndexer{})
	for _, f := range []string{"", "inconnu"} {
		if _, err := m.ProcessFolderWithAI(context.Background(), f); err == nil {
			t.Errorf("dossier %q accepté", f)
		}
	}
}
