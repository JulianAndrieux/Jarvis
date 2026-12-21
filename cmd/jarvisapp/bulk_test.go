package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// --- Import en masse : « stocker et indexer », traitement IA à la demande ---

// countRunner compte les traitements complets (modèles).
type countRunner struct {
	mu    sync.Mutex
	calls int
}

func (r *countRunner) RunAuto(ctx context.Context, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return pipeline.Result{DocType: "facture"}, nil
}

func (r *countRunner) RunWithType(ctx context.Context, docType, path string, onProgress pipeline.ProgressFunc) (pipeline.Result, error) {
	return r.RunAuto(ctx, path, onProgress)
}

func (r *countRunner) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

type stubIndexer struct{}

func (stubIndexer) Index(ctx context.Context, path string) (pipeline.Result, error) {
	return pipeline.Result{
		Triage:     triage.Result{Pages: []triage.PageResult{{Page: 1, Usable: true}}},
		Pages:      []pipeline.PageContent{{Page: 1, Text: "texte natif", Source: pipeline.SourceNative}},
		SearchText: "texte natif",
	}, nil
}

type namedFile struct {
	name    string
	content []byte
}

func multipartUploadMany(t *testing.T, fields map[string]string, files ...namedFile) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		part, err := w.CreateFormFile("file", f.name)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(f.content)
	}
	w.Close()
	return &body, w.FormDataContentType()
}

func postUpload(t *testing.T, s *Server, htmx bool, fields map[string]string, files ...namedFile) *httptest.ResponseRecorder {
	t.Helper()
	body, ct := multipartUploadMany(t, fields, files...)
	req := httptest.NewRequest(http.MethodPost, "/jobs", body)
	req.Header.Set("Content-Type", ct)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	return rec
}

func newBulkServer(t *testing.T) (*Server, *webapp.FakeStore, *countRunner) {
	t.Helper()
	runner := &countRunner{}
	s, store := newTestServer(t, runner)
	s.Jobs.Indexer = stubIndexer{}
	return s, store, runner
}

func waitIndexed(t *testing.T, store *webapp.FakeStore, n int) []webapp.Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		jobs, _ := store.List(context.Background(), webapp.ListQuery{Status: webapp.StatusIndexed})
		if len(jobs) >= n {
			return jobs
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d documents indexés, veut %d", len(jobs), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestSubmitFiles_IndexMode_StoresWithoutModels(t *testing.T) {
	s, store, runner := newBulkServer(t)
	rec := postUpload(t, s, true, map[string]string{"mode": "index", "folder": "/OneDrive/Factures"},
		namedFile{"a.pdf", []byte("%PDF a")}, namedFile{"b.pdf", []byte("%PDF b")})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d : %s", rec.Code, rec.Body.String())
	}
	for _, name := range []string{"a.pdf", "b.pdf"} {
		if !strings.Contains(rec.Body.String(), name) {
			t.Errorf("pas de carte pour %s", name)
		}
	}
	waitIndexed(t, store, 2)
	for _, name := range []string{"a.pdf", "b.pdf"} {
		if got := folderOfJob(t, s, store, name); got != "/OneDrive/Factures" {
			t.Errorf("%s dans %q", name, got)
		}
	}
	if runner.Calls() != 0 {
		t.Fatalf("les modèles ont été appelés %d fois", runner.Calls())
	}
}

func TestSubmitFiles_IndexMode_DuplicateShownNotFailed(t *testing.T) {
	s, store, _ := newBulkServer(t)
	rec := postUpload(t, s, true, map[string]string{"mode": "index"},
		namedFile{"a.pdf", []byte("%PDF same")}, namedFile{"copie.pdf", []byte("%PDF same")})
	body := rec.Body.String()
	if !strings.Contains(body, "déjà présent") || strings.Contains(body, "error-box") {
		t.Fatalf("réponse : %s", body)
	}
	jobs := waitIndexed(t, store, 1)
	if !strings.Contains(body, `href="/documents/`+jobs[0].ID+`"`) {
		t.Fatalf("pas de lien vers le document existant : %s", body)
	}
	if n, _ := store.Count(context.Background(), webapp.ListQuery{}); n != 1 {
		t.Fatalf("%d documents, veut 1", n)
	}
}

func TestSubmitFiles_IndexMode_InvalidFolderRefused(t *testing.T) {
	s, store, _ := newBulkServer(t)
	rec := postUpload(t, s, true, map[string]string{"mode": "index", "folder": "/a/../b"}, namedFile{"a.pdf", []byte("%PDF")})
	if !strings.Contains(rec.Body.String(), "error-box") {
		t.Fatalf("dossier invalide accepté : %s", rec.Body.String())
	}
	if n, _ := store.Count(context.Background(), webapp.ListQuery{}); n != 0 {
		t.Fatalf("%d documents, veut 0", n)
	}
}

// L'import du PC passe par l'API : « mode=index » y est accepté, avec le
// dossier et les chemins relatifs du jalon 56.
func TestAPIImport_IndexMode(t *testing.T) {
	s, store, runner := newBulkServer(t)
	rec := serveReq(s, multipartRequest(t, "/api/documents/import",
		[][2]string{{"mode", "index"}, {"folder", "/PC/OneDrive"}, {"path", "Factures/a.pdf"}},
		[]upload{{"file", "a.pdf", "%PDF a"}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	waitIndexed(t, store, 1)
	if got := folderOfJob(t, s, store, "a.pdf"); got != "/PC/OneDrive/Factures" {
		t.Errorf("a.pdf dans %q", got)
	}
	if runner.Calls() != 0 {
		t.Fatalf("les modèles ont été appelés %d fois", runner.Calls())
	}
}

func TestAPIImport_StorageFull_StopsOnce(t *testing.T) {
	fake := webapp.NewFakeStore()
	jobs := webapp.NewJobManager(fullStore{Store: fake, ctl: &fullCtl{failFrom: 2}}, &countRunner{})
	jobs.Indexer = stubIndexer{}
	s := &Server{Jobs: jobs, Registry: doctype.NewDefaultRegistry()}
	rec := serveReq(s, multipartRequest(t, "/api/documents/import", [][2]string{{"mode", "index"}},
		[]upload{{"file", "1.pdf", "%PDF 1"}, {"file", "2.pdf", "%PDF 2"}, {"file", "3.pdf", "%PDF 3"}}))
	if rec.Code != http.StatusInsufficientStorage {
		t.Fatalf("status = %d, veut 507 : %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Error   string
		Results []apiResult
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Error != webapp.StorageFullMessage {
		t.Errorf("message = %q", out.Error)
	}
	if len(out.Results) != 3 || out.Results[0].Status != "imported" || out.Results[1].Status != "not_imported" || out.Results[2].Status != "not_imported" {
		t.Errorf("résultats = %+v", out.Results)
	}
}

// fullStore simule Atlas plein à partir de la création n° failFrom. Il
// implémente For, sinon JobManager retomberait sur la fake nue.
type fullCtl struct {
	mu       sync.Mutex
	creates  int
	failFrom int
}

type fullStore struct {
	webapp.Store
	ctl *fullCtl
}

func (s fullStore) For(scope tenancy.Scope) webapp.Store {
	return fullStore{Store: s.Store.For(scope), ctl: s.ctl}
}

func (s fullStore) Create(ctx context.Context, job webapp.Job) (webapp.Job, error) {
	s.ctl.mu.Lock()
	s.ctl.creates++
	fail := s.ctl.creates >= s.ctl.failFrom
	s.ctl.mu.Unlock()
	if fail {
		return webapp.Job{}, fmt.Errorf("webapp: mongo create %s: %w : (AtlasError) you are over your space quota", job.ID, webapp.ErrStorageFull)
	}
	return s.Store.Create(ctx, job)
}

func TestSubmitFiles_StorageFull_StopsOnce(t *testing.T) {
	for _, htmx := range []bool{false, true} {
		fake := webapp.NewFakeStore()
		jobs := webapp.NewJobManager(fullStore{Store: fake, ctl: &fullCtl{failFrom: 2}}, &countRunner{})
		// Le fichier importé avant l'erreur de quota reste en attente pendant
		// la pause (repris au redémarrage) : rien à attendre à la fin du
		// test, et WorkDir laissé au répertoire temporaire du système.
		jobs.Indexer = stubIndexer{}
		s := &Server{Jobs: jobs, Registry: doctype.NewDefaultRegistry()}

		rec := postUpload(t, s, htmx, map[string]string{"mode": "index"},
			namedFile{"1.pdf", []byte("%PDF 1")}, namedFile{"2.pdf", []byte("%PDF 2")},
			namedFile{"3.pdf", []byte("%PDF 3")}, namedFile{"4.pdf", []byte("%PDF 4")})
		body := rec.Body.String()
		want := http.StatusInsufficientStorage
		if htmx {
			want = http.StatusOK
		}
		if rec.Code != want {
			t.Errorf("htmx=%v : status = %d, veut %d", htmx, rec.Code, want)
		}
		if strings.Count(body, "Espace MongoDB Atlas plein") != 1 || strings.Count(body, "error-box") != 1 {
			t.Errorf("htmx=%v : message attendu une seule fois : %s", htmx, body)
		}
		if !strings.Contains(body, "1 fichier(s) importé(s), 3 non importé(s)") {
			t.Errorf("htmx=%v : compteurs absents : %s", htmx, body)
		}
		if n, _ := fake.Count(context.Background(), webapp.ListQuery{}); n != 1 {
			t.Errorf("htmx=%v : %d documents, veut 1", htmx, n)
		}
	}
}

func TestUploadPage_HasIndexCheckboxAndFolder(t *testing.T) {
	s, _, _ := newBulkServer(t)
	body := get(t, s, "/import").Body.String()
	if !strings.Contains(body, `name="mode"`) || !strings.Contains(body, `value="index"`) || !strings.Contains(body, `name="folder"`) {
		t.Fatalf("case « stocker et indexer » ou champ dossier absent")
	}
}

func seedIndexed(t *testing.T, store *webapp.FakeStore, id, folderID string, ocr int) {
	t.Helper()
	seedJob(t, store, webapp.Job{ID: id, Filename: id + ".pdf", Content: []byte("%PDF " + id),
		Status: webapp.StatusIndexed, IndexOnly: true, OCRPages: ocr, FolderID: folderID,
		Result: &pipeline.Result{SearchText: "x"}}, nil)
}

func TestDocuments_StatusFilterIndexed(t *testing.T) {
	s, store, _ := newBulkServer(t)
	seedIndexed(t, store, "idx", "", 0)
	seedDoneJob(t, store, webapp.Job{ID: "fini", Filename: "fini.pdf", Content: []byte("%PDF")})

	body := get(t, s, "/documents?status=indexed").Body.String()
	if !strings.Contains(body, "idx.pdf") || strings.Contains(body, "fini.pdf") {
		t.Fatalf("filtre « indexés » : %s", body)
	}
	if !strings.Contains(body, "Indexés") {
		t.Fatal("puce « Indexés » absente")
	}
	if all := get(t, s, "/documents?status=bogus").Body.String(); !strings.Contains(all, "fini.pdf") || !strings.Contains(all, "idx.pdf") {
		t.Fatal("un statut inconnu doit être ignoré")
	}
	if !strings.Contains(get(t, s, "/documents").Body.String(), "Indexé") {
		t.Fatal("la carte d'un document indexé n'affiche pas « Indexé »")
	}
}

func TestDocumentPanel_IndexedShowsOCRNoticeAndAIButton(t *testing.T) {
	s, store, _ := newBulkServer(t)
	seedIndexed(t, store, "scan", "", 2)
	seedIndexed(t, store, "natif", "", 0)
	seedDoneJob(t, store, webapp.Job{ID: "fini", Filename: "fini.pdf", Content: []byte("%PDF")})

	scan := get(t, s, "/documents/scan/panel").Body.String()
	if !strings.Contains(scan, "2 page(s) à lire par OCR — lance le traitement IA") || !strings.Contains(scan, `hx-post="/documents/scan/ai"`) {
		t.Fatalf("volet d'un scan indexé : %s", scan)
	}
	if strings.Contains(scan, "Aucun type de document reconnu") {
		t.Fatal("un document indexé n'est pas un échec de classification")
	}
	natif := get(t, s, "/documents/natif/panel").Body.String()
	if strings.Contains(natif, "à lire par OCR") || !strings.Contains(natif, `hx-post="/documents/natif/ai"`) {
		t.Fatalf("volet d'un document natif indexé : %s", natif)
	}
	if strings.Contains(get(t, s, "/documents/fini/panel").Body.String(), "/ai\"") {
		t.Fatal("un document traité ne propose pas « Traiter avec l'IA »")
	}
}

func post(t *testing.T, s *Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	return rec
}

func TestDocumentAI_LaunchesProcessing(t *testing.T) {
	s, store, runner := newBulkServer(t)
	seedIndexed(t, store, "a", "", 1)
	rec := post(t, s, "/documents/a/ai", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="doc-panel"`) {
		t.Fatalf("status = %d : %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for runner.Calls() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("RunAuto jamais appelé")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if rec := post(t, s, "/documents/nope/ai", nil); rec.Code != http.StatusNotFound {
		t.Errorf("inconnu : status = %d", rec.Code)
	}
	seedJob(t, store, webapp.Job{ID: "busy", Filename: "busy.pdf", Content: []byte("%PDF"), Status: webapp.StatusRunning}, nil)
	if rec := post(t, s, "/documents/busy/ai", nil); rec.Code != http.StatusConflict {
		t.Errorf("en cours : status = %d", rec.Code)
	}
	store.Update(context.Background(), webapp.Job{ID: "busy", Filename: "busy.pdf", Status: webapp.StatusDone})
	// Déjà traité : refusé (la ré-extraction passe par le changement de type).
	if rec := post(t, s, "/documents/busy/ai", nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "déjà traité") {
		t.Errorf("déjà traité : status = %d : %s", rec.Code, rec.Body.String())
	}
}

func TestDocumentsFolder_AIButtonWithCountAndConfirm(t *testing.T) {
	s, store, _ := newBulkServer(t)
	factures, sub, autre, vide := ensure(t, s, "/Perso/Factures"), ensure(t, s, "/Perso/Factures/2024"), ensure(t, s, "/Autre"), ensure(t, s, "/Vide")
	for _, id := range []string{"f1", "f2", "f3"} {
		seedIndexed(t, store, id, factures, 0)
	}
	seedIndexed(t, store, "sub", sub, 0)
	seedIndexed(t, store, "other", autre, 0)

	body := get(t, s, "/documents?folder="+factures).Body.String()
	if !strings.Contains(body, "4 documents") || !strings.Contains(body, `hx-post="/documents/ai"`) || !strings.Contains(body, `value="`+factures+`"`) {
		t.Fatalf("bouton du dossier : %s", body)
	}
	if strings.Contains(body, "other.pdf") {
		t.Fatal("un document d'un autre dossier est listé")
	}
	if strings.Contains(get(t, s, "/documents?folder="+vide).Body.String(), `hx-post="/documents/ai"`) {
		t.Fatal("bouton affiché pour un dossier sans document indexé")
	}
	if strings.Contains(get(t, s, "/documents").Body.String(), `hx-post="/documents/ai"`) {
		t.Fatal("bouton affiché à la racine (toute la bibliothèque)")
	}
}

func TestDocumentsFolderAI_QueuesAll(t *testing.T) {
	s, store, runner := newBulkServer(t)
	factures := ensure(t, s, "/Perso/Factures")
	for _, id := range []string{"f1", "f2", "f3", "f4"} {
		seedIndexed(t, store, id, factures, 0)
	}
	rec := post(t, s, "/documents/ai", url.Values{"folder": {factures}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "4 documents mis en file (priorité basse)") {
		t.Fatalf("status = %d : %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for runner.Calls() < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("RunAuto appelé %d fois, veut 4", runner.Calls())
		}
		time.Sleep(2 * time.Millisecond)
	}
	if rec := post(t, s, "/documents/ai", url.Values{"folder": {""}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("racine : status = %d", rec.Code)
	}
	if rec := post(t, s, "/documents/ai", url.Values{"folder": {"inconnu"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("dossier inconnu : status = %d", rec.Code)
	}
}
