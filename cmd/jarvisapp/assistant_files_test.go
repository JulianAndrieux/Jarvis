package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// pageExporter : un convertisseur factice (aucun LibreOffice dans les
// tests) qui rend la source précédée de la cible.
type pageExporter struct{}

func (pageExporter) Export(ctx context.Context, src []byte, srcName, to, infilter string) ([]byte, error) {
	prefix := "PK "
	if to == "pdf" {
		prefix = "%PDF-1.4 "
	}
	return append([]byte(prefix), src...), nil
}

func TestAssistant_CreateFileShowsDownloadLink(t *testing.T) {
	s, svc, _ := newAssistantServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		if err := modelTool(ctx, req, "create_file", `{"format":"xlsx","filename":"Budget","columns":["Poste","Montant"],"rows":[["Loyer",1250.5]]}`); err != nil {
			return assistant.Reply{}, err
		}
		return assistant.Reply{Text: "Voici ton budget."}, nil
	})
	svc.Tools.Files = &filegen.Maker{Exporter: pageExporter{}}
	rec := do(s, http.MethodPost, "/assistant", url.Values{"text": {"Fais-moi un budget"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d", rec.Code)
	}
	path := rec.Header().Get("Location")
	svc.Wait()

	jobs, err := s.Jobs.List(context.Background(), webapp.ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, j := range jobs {
		if j.Generated {
			id = j.ID
		}
	}
	if id == "" {
		t.Fatalf("aucun document créé : %+v", jobs)
	}
	body := do(s, http.MethodGet, path, nil).Body.String()
	for _, want := range []string{`href="/documents/` + id + `/original"`, `href="/documents/` + id + `"`, "⬇ Télécharger", "Budget.xlsx"} {
		if !strings.Contains(body, want) {
			t.Errorf("conversation sans %q", want)
		}
	}
	orig := do(s, http.MethodGet, "/documents/"+id+"/original", nil)
	if orig.Code != http.StatusOK || !strings.Contains(orig.Header().Get("Content-Disposition"), "Budget.xlsx") || !strings.HasPrefix(orig.Body.String(), "PK ") {
		t.Fatalf("original = %d %q", orig.Code, orig.Header().Get("Content-Disposition"))
	}
	if lib := do(s, http.MethodGet, "/documents", nil).Body.String(); !strings.Contains(lib, "Budget.xlsx") {
		t.Error("le document n'apparaît pas dans Documents")
	}
}

func TestLocalDownload_OnlyDocumentPaths(t *testing.T) {
	for in, want := range map[string]string{
		"/documents/abc/original":      "/documents/abc/original",
		"":                             "",
		"https://evil.example/x":       "",
		"//evil.example/documents/":    "",
		"/documents/../admin":          "",
		"javascript:alert(1)":          "",
		"/documents/abc/original?x=\"": "",
	} {
		if got := localDownload(in); got != want {
			t.Errorf("localDownload(%q) = %q, veut %q", in, got, want)
		}
	}
}

func TestDocument_GeneratedShowsNotice(t *testing.T) {
	s, store := newTestServer(t, &blockingRunner{})
	now := time.Now()
	if _, err := store.Create(context.Background(), webapp.Job{ID: "gen1", Filename: "Budget.xlsx", Content: []byte("PK"),
		Status: webapp.StatusDone, Generated: true, Format: "sheet", CreatedAt: now, FinishedAt: now, Tags: []string{"assistant"}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/documents/gen1", "/documents/gen1/panel"} {
		body := do(s, http.MethodGet, path, nil).Body.String()
		if !strings.Contains(body, "Créé par l'assistant") {
			t.Errorf("%s sans la mention", path)
		}
		for _, bad := range []string{"Aucun type de document reconnu", "Traiter avec l&#39;IA", "Traiter avec l'IA"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contient %q", path, bad)
			}
		}
	}
	if lib := do(s, http.MethodGet, "/documents", nil).Body.String(); !strings.Contains(lib, "🤖 créé") {
		t.Error("la carte ne signale pas le fichier créé par l'assistant")
	}
	if frag := do(s, http.MethodGet, "/jobs/gen1", nil).Body.String(); !strings.Contains(frag, "Créé par l'assistant") || strings.Contains(frag, "Aucun type") {
		t.Errorf("suivi = %s", frag)
	}
}

func TestAssistantToolbox_FilesWired(t *testing.T) {
	jobs := webapp.NewJobManager(webapp.NewFakeStore(), nil)
	has := func(box *assistant.Toolbox) bool {
		for _, tool := range box.Tools(func(assistant.Step) {}) {
			if tool.Name == "create_file" {
				return true
			}
		}
		return false
	}
	if !has(assistantToolbox(nil, nil, jobs, nil, &filegen.Maker{Exporter: pageExporter{}})) {
		t.Error("create_file absent")
	}
	if has(assistantToolbox(nil, nil, jobs, nil, nil)) || has(assistantToolbox(nil, nil, nil, nil, &filegen.Maker{})) {
		t.Error("create_file offert sans fabrique ou sans documents")
	}
}
