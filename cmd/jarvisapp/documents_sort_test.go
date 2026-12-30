package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
)

// Ticket « Utilise Claude pour trier les documents » : le bouton de
// Documents ouvre une conversation de tri de l'assistant.

func newSortServer(t *testing.T) (*Server, *assistant.Service) {
	t.Helper()
	s, svc, _ := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	return s, svc
}

func TestDocumentsSort_OpensConversation(t *testing.T) {
	s, svc := newSortServer(t)
	id, err := s.Jobs.EnsureFolderPath(context.Background(), "/Factures")
	if err != nil {
		t.Fatal(err)
	}
	rec := do(s, http.MethodPost, "/documents/sort", url.Values{"folder": {id}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("réponse = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	conv := convOf(t, svc, rec.Header().Get("Location"))
	q := conv.Messages[0].Text
	for _, want := range []string{"/Factures", "list_documents", "create_folder", "file_document", "find_duplicate_documents", "delete_duplicate_document", "100"} {
		if !strings.Contains(q, want) {
			t.Errorf("question sans %q : %s", want, q)
		}
	}
	if conv.Title != "Tri de /Factures" {
		t.Errorf("titre = %q", conv.Title)
	}
}

func TestDocumentsSort_Root(t *testing.T) {
	s, svc := newSortServer(t)
	rec := do(s, http.MethodPost, "/documents/sort", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("réponse = %d", rec.Code)
	}
	svc.Wait()
	q := convOf(t, svc, rec.Header().Get("Location")).Messages[0].Text
	if !strings.Contains(q, "non rangés") || !strings.Contains(q, "direct_only") {
		t.Errorf("question = %s", q)
	}
}

func TestDocumentsSort_UnknownFolderOrDisabled(t *testing.T) {
	s, svc := newSortServer(t)
	if rec := do(s, http.MethodPost, "/documents/sort", url.Values{"folder": {"absent"}}); rec.Code != http.StatusNotFound {
		t.Errorf("dossier inconnu = %d", rec.Code)
	}
	if list, _ := svc.List(context.Background()); len(list) != 0 {
		t.Errorf("%d conversations créées", len(list))
	}
	s.Assistant = nil
	if rec := do(s, http.MethodPost, "/documents/sort", nil); rec.Code != http.StatusNotFound {
		t.Errorf("assistant désactivé = %d", rec.Code)
	}
}

func TestDocumentsSort_CrossSiteRefused(t *testing.T) {
	s, svc := newSortServer(t)
	req := httptest.NewRequest(http.MethodPost, "/documents/sort", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if rec := serveReq(s, req); rec.Code != http.StatusForbidden {
		t.Errorf("inter-site = %d", rec.Code)
	}
	if list, _ := svc.List(context.Background()); len(list) != 0 {
		t.Errorf("%d conversations créées", len(list))
	}
}

func TestDocuments_SortButton(t *testing.T) {
	s, _ := newSortServer(t)
	id, err := s.Jobs.EnsureFolderPath(context.Background(), "/Fac<tures>")
	if err != nil {
		t.Fatal(err)
	}
	body := do(s, http.MethodGet, "/documents?folder="+id, nil).Body.String()
	if !strings.Contains(body, `action="/documents/sort"`) || !strings.Contains(body, `name="folder" value="`+id+`"`) || !strings.Contains(body, "Trier avec l'assistant") {
		t.Errorf("bouton de tri absent")
	}
	if !strings.Contains(body, "Anthropic") {
		t.Error("la confirmation ne dit pas où part le contenu")
	}
	if strings.Contains(body, "Fac<tures>") {
		t.Error("chemin non échappé")
	}
	s.Assistant = nil
	if body := do(s, http.MethodGet, "/documents", nil).Body.String(); strings.Contains(body, `action="/documents/sort"`) {
		t.Error("bouton de tri sans assistant")
	}
}

func TestSortQuestion(t *testing.T) {
	q := sortQuestion("/Impôts")
	if first, _, _ := strings.Cut(q, "\n"); first != "Tri de /Impôts" {
		t.Errorf("première ligne = %q", first)
	}
	if first, _, _ := strings.Cut(sortQuestion("/"), "\n"); first != "Tri des documents non rangés" {
		t.Errorf("racine : %q", first)
	}
}
