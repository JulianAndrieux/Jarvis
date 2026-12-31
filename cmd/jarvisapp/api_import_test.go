package main

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

type upload struct {
	field, name, content string
}

// multipartRequest : un formulaire multipart avec des champs simples
// (fields, dans l'ordre) et des fichiers.
func multipartRequest(t *testing.T, target string, fields [][2]string, files []upload) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		part, err := w.CreateFormFile(f.field, f.name)
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte(f.content))
	}
	w.Close()
	req := httptest.NewRequest(http.MethodPost, target, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func serveReq(s *Server, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	return rec
}

func folderOfJob(t *testing.T, s *Server, store *webapp.FakeStore, filename string) string {
	t.Helper()
	jobs, _ := store.List(context.Background(), webapp.ListQuery{})
	tree, _ := s.Jobs.FolderTree(context.Background())
	for _, j := range jobs {
		if j.Filename == filename {
			return tree.Path(j.FolderID)
		}
	}
	t.Fatalf("%s non importé", filename)
	return ""
}

func TestSubmit_WithDestinationFolder(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	rec := serveReq(s, multipartRequest(t, "/jobs", [][2]string{{"folder", "/Factures/2025"}},
		[]upload{{"file", "a.pdf", "%PDF a"}, {"file", "b.pdf", "%PDF b"}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	for _, name := range []string{"a.pdf", "b.pdf"} {
		if got := folderOfJob(t, s, store, name); got != "/Factures/2025" {
			t.Errorf("%s dans %q", name, got)
		}
	}
}

func TestSubmit_DirectoryUploadRecreatesSubfolders(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	rec := serveReq(s, multipartRequest(t, "/jobs",
		[][2]string{{"folder", "/Import"}, {"path", "Docs/a.pdf"}, {"path", "Docs/sub/b.pdf"}},
		[]upload{{"dirfile", "a.pdf", "%PDF a"}, {"dirfile", "b.pdf", "%PDF b"}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	if got := folderOfJob(t, s, store, "a.pdf"); got != "/Import/Docs" {
		t.Errorf("a.pdf dans %q", got)
	}
	if got := folderOfJob(t, s, store, "b.pdf"); got != "/Import/Docs/sub" {
		t.Errorf("b.pdf dans %q", got)
	}

	rec = serveReq(s, multipartRequest(t, "/jobs", [][2]string{{"path", "Docs/c.pdf"}},
		[]upload{{"dirfile", "c.pdf", "%PDF c"}, {"dirfile", "d.pdf", "%PDF d"}}))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("chemins en nombre différent : %d, veut 400", rec.Code)
	}

	rec = serveReq(s, multipartRequest(t, "/jobs", [][2]string{{"path", "../x.pdf"}},
		[]upload{{"dirfile", "x.pdf", "%PDF x"}}))
	if !strings.Contains(rec.Body.String(), "error-box") {
		t.Errorf("chemin avec .. : %s", rec.Body.String())
	}
}

func TestSubmit_DuplicateIsReported(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	serveReq(s, multipartRequest(t, "/jobs", [][2]string{{"folder", "/Factures"}}, []upload{{"file", "a.pdf", "%PDF a"}}))
	rec := serveReq(s, multipartRequest(t, "/jobs", nil, []upload{{"file", "copie.pdf", "%PDF a"}}))
	body := rec.Body.String()
	if !strings.Contains(body, "déjà présent") || !strings.Contains(body, "/Factures") {
		t.Errorf("le doublon doit être signalé avec son dossier : %s", body)
	}
	if n, _ := store.Count(context.Background(), webapp.ListQuery{}); n != 1 {
		t.Errorf("%d jobs, veut 1", n)
	}
}

type apiResult struct {
	File           string `json:"file"`
	Status         string `json:"status"`
	ID             string `json:"id"`
	Folder         string `json:"folder"`
	ExistingID     string `json:"existing_id"`
	ExistingFolder string `json:"existing_folder"`
	Error          string `json:"error"`
}

func TestAPIImport(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	req := multipartRequest(t, "/api/documents/import", [][2]string{{"folder", "/Windows/Docs"}, {"path", "Sous/a.pdf"}, {"path", "b.pdf"}},
		[]upload{{"file", "a.pdf", "%PDF a"}, {"file", "b.pdf", "%PDF b"}})
	rec := serveReq(s, req)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	var out struct{ Results []apiResult }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 2 || out.Results[0].Status != "imported" || out.Results[0].Folder != "/Windows/Docs/Sous" || out.Results[1].Folder != "/Windows/Docs" {
		t.Errorf("résultats = %+v", out.Results)
	}

	// Le même fichier une seconde fois : doublon.
	rec = serveReq(s, multipartRequest(t, "/api/documents/import", [][2]string{{"folder", "/Ailleurs"}}, []upload{{"file", "a.pdf", "%PDF a"}}))
	out.Results = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Results) != 1 || out.Results[0].Status != "duplicate" || out.Results[0].ExistingFolder != "/Windows/Docs/Sous" || out.Results[0].ExistingID == "" {
		t.Errorf("doublon = %+v", out.Results)
	}
	if n, _ := store.Count(context.Background(), webapp.ListQuery{}); n != 2 {
		t.Errorf("%d jobs, veut 2", n)
	}

	// Un autre site ne peut pas l'appeler depuis un navigateur.
	req = multipartRequest(t, "/api/documents/import", nil, []upload{{"file", "c.pdf", "%PDF c"}})
	req.Header.Set("Origin", "https://evil.example")
	if rec := serveReq(s, req); rec.Code != http.StatusForbidden {
		t.Errorf("origine étrangère : %d, veut 403", rec.Code)
	}

	// Aucun fichier.
	rec = serveReq(s, multipartRequest(t, "/api/documents/import", [][2]string{{"folder", "/X"}}, nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "error") {
		t.Errorf("sans fichier : %d %s", rec.Code, rec.Body.String())
	}
}

// Avec l'authentification active, l'API demande une session comme le
// reste de l'application.
func TestAPIImport_RequiresSession(t *testing.T) {
	s, _, _ := newAuthServer(t)
	rec := serveReq(s, multipartRequest(t, "/api/documents/import", nil, []upload{{"file", "a.pdf", "%PDF a"}}))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
		t.Errorf("sans session : %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestUploadPage_FolderFieldsAndScript(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	ensure(t, s, "/Factures/2025")
	body := do(s, http.MethodGet, "/import", nil).Body.String()
	for _, want := range []string{`name="folder"`, "webkitdirectory", `name="dirfile"`, "<datalist", "/Factures/2025", `id="dir-paths"`, "data-dir-paths", `src="/static/app.js"`} {
		if !strings.Contains(body, want) {
			t.Errorf("la page d'import ne contient pas %q", want)
		}
	}
	if !strings.Contains(appJS(t), "webkitRelativePath") {
		t.Error("app.js ne recopie pas le chemin relatif (webkitRelativePath)")
	}
}
