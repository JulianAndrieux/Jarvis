package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Assistant : déposer un fichier dans la conversation ».

// newAttachServer : un assistant qui relit les documents joints et se relance
// quand leur traitement est fini (comme le câblage de main).
func newAttachServer(t *testing.T, runner webapp.Runner, script func(ctx context.Context, req assistant.Request) (assistant.Reply, error)) (*Server, *assistant.Service, *webapp.FakeStore) {
	t.Helper()
	s, store := newTestServer(t, runner)
	s.Notes = &notes.Service{Store: notes.NewFakeStore()}
	svc := &assistant.Service{
		Store: assistant.NewFakeStore(), Runner: &scriptedModel{script: script},
		Tools: &assistant.Toolbox{Notes: s.Notes, Jobs: s.Jobs}, DefaultScope: tenancy.LocalScope(),
		Documents: s.Jobs, ResumeRetry: 10 * time.Millisecond,
	}
	s.Jobs.OnFinish = svc.DocumentFinished
	s.Assistant = svc
	t.Cleanup(svc.Wait)
	return s, svc, store
}

// callTool appelle un outil et rend sa sortie.
func callTool(ctx context.Context, req assistant.Request, name, args string) (string, error) {
	for _, tool := range req.Tools {
		if tool.Name == name {
			return tool.Call(ctx, json.RawMessage(args))
		}
	}
	return "", errors.New("outil absent : " + name)
}

// docIDIn : l'identifiant du premier document joint cité dans la demande.
func docIDIn(prompt string) string {
	_, rest, ok := strings.Cut(prompt, "id=")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, ",")
	return strings.TrimSpace(id)
}

func onlyJob(t *testing.T, store *webapp.FakeStore) webapp.Job {
	t.Helper()
	jobs, _ := store.List(context.Background(), webapp.ListQuery{})
	if len(jobs) != 1 {
		t.Fatalf("%d documents, veut 1", len(jobs))
	}
	return jobs[0]
}

func convOf(t *testing.T, svc *assistant.Service, location string) assistant.Conversation {
	t.Helper()
	id := strings.TrimPrefix(location, "/assistant/")
	c, ok, err := svc.Get(tenancy.WithScope(context.Background(), tenancy.LocalScope()), id)
	if err != nil || !ok {
		t.Fatalf("conversation %q : %v %v", id, ok, err)
	}
	return c
}

func countJobs(t *testing.T, store *webapp.FakeStore) int {
	t.Helper()
	n, err := store.Count(context.Background(), webapp.ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAssistantAttach_StartImportsTaggedDocument(t *testing.T) {
	var mu sync.Mutex
	var readOut string
	var readErr error
	s, svc, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		out, err := callTool(ctx, req, "read_document", fmt.Sprintf(`{"id":%q}`, docIDIn(req.Prompt)))
		mu.Lock()
		if readOut == "" {
			readOut, readErr = out, err
		}
		mu.Unlock()
		return assistant.Reply{Text: "Lu."}, nil
	})
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Que dit ce document ?"}},
		[]upload{{"file", "facture.pdf", "%PDF facture"}}))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/assistant/") {
		t.Fatalf("POST /assistant = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	job := onlyJob(t, store)
	if job.Filename != "facture.pdf" || !hasTag(job.Tags, "assistant") {
		t.Errorf("document créé = %q, tags %v", job.Filename, job.Tags)
	}
	c := convOf(t, svc, rec.Header().Get("Location"))
	if len(c.Messages) == 0 || len(c.Messages[0].Attachments) != 1 || c.Messages[0].Attachments[0].DocID != job.ID {
		t.Fatalf("question sans la référence du document : %+v", c.Messages)
	}
	mu.Lock()
	defer mu.Unlock()
	if readErr != nil || !strings.Contains(readOut, "facture.pdf") {
		t.Errorf("read_document sur le fichier joint : %v %s", readErr, readOut)
	}
}

// isProcessing : la sortie de read_document dit le document en traitement.
func isProcessing(out string) bool {
	var v struct {
		Processing bool `json:"processing"`
	}
	return json.Unmarshal([]byte(out), &v) == nil && v.Processing
}

func hasTag(tags []string, want string) bool {
	for _, tg := range tags {
		if tg == want {
			return true
		}
	}
	return false
}

func TestAssistantAttach_InProgressThenRelaunch(t *testing.T) {
	proceed := make(chan struct{})
	var mu sync.Mutex
	var outputs []string
	s, svc, store := newAttachServer(t, &blockingRunner{proceed: proceed}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		id := docIDIn(req.Prompt[strings.LastIndex(req.Prompt, "Fichiers joints"):])
		out, err := callTool(ctx, req, "read_document", fmt.Sprintf(`{"id":%q}`, id))
		if err != nil {
			return assistant.Reply{}, err
		}
		mu.Lock()
		outputs = append(outputs, out)
		mu.Unlock()
		return assistant.Reply{Text: "Réponse."}, nil
	})
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Résume"}},
		[]upload{{"file", "scan.pdf", "%PDF scan"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d %s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	// La première réponse : le document est encore en traitement.
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(outputs)
		mu.Unlock()
		if n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	firstOK := len(outputs) > 0 && isProcessing(outputs[0])
	mu.Unlock()
	close(proceed)
	if !firstOK {
		t.Fatalf("première lecture sans processing: true : %v", outputs)
	}

	var c assistant.Conversation
	for deadline = time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		svc.Wait()
		c = convOf(t, svc, loc)
		if len(c.Messages) >= 4 && !c.Running {
			break
		}
	}
	if len(c.Messages) != 4 || !c.Messages[2].Auto || !strings.Contains(c.Messages[2].Text, "scan.pdf") {
		t.Fatalf("relance attendue (4 messages, le 3e automatique) : %+v", c.Messages)
	}
	if a := c.Messages[2].Attachments; len(a) != 1 || a[0].DocID != onlyJob(t, store).ID || a[0].Status != string(webapp.StatusDone) {
		t.Errorf("pièce jointe de la relance : %+v", a)
	}
	mu.Lock()
	if len(outputs) != 2 || isProcessing(outputs[1]) {
		t.Errorf("seconde lecture : %v", outputs)
	}
	mu.Unlock()
	if body := do(s, http.MethodGet, loc, nil).Body.String(); !strings.Contains(body, "Relance automatique") {
		t.Error("la page ne montre pas la relance automatique")
	}
}

func TestAssistantAttach_AskInConversation(t *testing.T) {
	s, svc, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	rec := do(s, http.MethodPost, "/assistant", url.Values{"text": {"Bonjour"}})
	loc := rec.Header().Get("Location")
	svc.Wait()
	rec = serveReq(s, multipartRequest(t, loc+"/messages", [][2]string{{"text", "Et ce fichier ?"}},
		[]upload{{"file", "devis.pdf", "%PDF devis"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST messages = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	job := onlyJob(t, store)
	c := convOf(t, svc, loc)
	if len(c.Messages) < 3 || len(c.Messages[2].Attachments) != 1 || c.Messages[2].Attachments[0].DocID != job.ID {
		t.Fatalf("3e message sans pièce jointe : %+v", c.Messages)
	}
}

func TestAssistantAttach_DuplicateReferencesExisting(t *testing.T) {
	s, svc, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	serveReq(s, multipartRequest(t, "/jobs", nil, []upload{{"file", "a.pdf", "%PDF a"}}))
	waitJobsSettled(t, store)
	first := onlyJob(t, store)
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Lis"}}, []upload{{"file", "copie.pdf", "%PDF a"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	if n := countJobs(t, store); n != 1 {
		t.Errorf("%d documents, veut 1 (doublon non réimporté)", n)
	}
	c := convOf(t, svc, rec.Header().Get("Location"))
	a := c.Messages[0].Attachments
	if len(a) != 1 || a[0].DocID != first.ID || !a[0].Duplicate {
		t.Fatalf("pièce jointe du doublon : %+v", a)
	}
	if j := onlyJob(t, store); hasTag(j.Tags, "assistant") {
		t.Error("un document existant ne doit pas être tagué en silence")
	}
	if body := do(s, http.MethodGet, rec.Header().Get("Location"), nil).Body.String(); !strings.Contains(body, "déjà présent") {
		t.Error("la carte ne dit pas « déjà présent »")
	}
}

func TestAssistantAttach_FolderFromForm(t *testing.T) {
	s, svc, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Lis"}, {"folder", "/Factures"}},
		[]upload{{"file", "f.pdf", "%PDF f"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	if got := folderOfJob(t, s, store, "f.pdf"); got != "/Factures" {
		t.Errorf("document dans %q, veut /Factures", got)
	}
	body := do(s, http.MethodGet, "/assistant?folder=/Factures", nil).Body.String()
	if !strings.Contains(body, `name="folder" value="/Factures"`) {
		t.Error("le dossier courant n'est pas repris dans le formulaire")
	}
}

func TestAssistantAttach_TooManyFiles(t *testing.T) {
	s, _, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	var files []upload
	for i := 0; i < assistant.MaxAttachments+1; i++ {
		files = append(files, upload{"file", fmt.Sprintf("f%d.pdf", i), fmt.Sprintf("%%PDF %d", i)})
	}
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Ma question"}}, files))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("6 fichiers = %d, veut 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Ma question") {
		t.Error("la saisie n'est pas rendue")
	}
	if n := countJobs(t, store); n != 0 {
		t.Errorf("%d documents créés, veut 0", n)
	}
}

func TestAssistantAttach_UnknownConversationImportsNothing(t *testing.T) {
	s, _, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	rec := serveReq(s, multipartRequest(t, "/assistant/inconnue/messages", [][2]string{{"text", "?"}}, []upload{{"file", "x.pdf", "%PDF x"}}))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("conversation inconnue = %d, veut 404", rec.Code)
	}
	if n := countJobs(t, store); n != 0 {
		t.Errorf("%d documents créés, veut 0", n)
	}
}

func TestAssistantAttach_EmptyTextWithFile(t *testing.T) {
	s, svc, _ := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", ""}}, []upload{{"file", "seul.pdf", "%PDF seul"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("fichier sans texte = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	c := convOf(t, svc, rec.Header().Get("Location"))
	if c.Messages[0].Text != assistant.DefaultAttachmentQuestion || c.Title != "seul.pdf" {
		t.Errorf("question %q, titre %q", c.Messages[0].Text, c.Title)
	}
	// Sans fichier, une question vide reste refusée.
	if rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", " "}}, nil)); rec.Code != http.StatusBadRequest {
		t.Errorf("question vide sans fichier = %d, veut 400", rec.Code)
	}
}

func TestAssistantAttach_CardShownEscaped(t *testing.T) {
	s, svc, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	rec := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Lis"}}, []upload{{"file", "a<b>.pdf", "%PDF ab"}}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d %s", rec.Code, rec.Body.String())
	}
	svc.Wait()
	waitJobsSettled(t, store)
	job := onlyJob(t, store)
	loc := rec.Header().Get("Location")
	body := do(s, http.MethodGet, loc, nil).Body.String()
	if strings.Contains(body, "a<b>.pdf") || !strings.Contains(body, "a&lt;b&gt;.pdf") {
		t.Error("nom du fichier non échappé")
	}
	if !strings.Contains(body, `href="/documents/`+job.ID+`"`) || !strings.Contains(body, "pdf") {
		t.Error("carte sans lien vers la fiche ni format")
	}
	if err := s.Jobs.Delete(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	body = do(s, http.MethodGet, loc, nil).Body.String()
	if strings.Contains(body, `href="/documents/`+job.ID+`"`) || !strings.Contains(body, "supprimé") {
		t.Error("document supprimé : la carte doit le dire, sans lien")
	}
}

func TestAssistantPage_FormsAreMultipartWithFileInput(t *testing.T) {
	s, svc, _ := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	loc := do(s, http.MethodPost, "/assistant", url.Values{"text": {"Bonjour"}}).Header().Get("Location")
	svc.Wait()
	for _, path := range []string{"/assistant", loc} {
		body := do(s, http.MethodGet, path, nil).Body.String()
		for _, want := range []string{`enctype="multipart/form-data"`, `type="file"`, `name="file"`, "multiple"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s sans %q", path, want)
			}
		}
	}
}

func TestDocuments_AssistantLinkWithCurrentFolder(t *testing.T) {
	s, _, _ := newAttachServer(t, &blockingRunner{}, nil)
	id, err := s.Jobs.EnsureFolderPath(context.Background(), "/Factures")
	if err != nil {
		t.Fatal(err)
	}
	body := do(s, http.MethodGet, "/documents?folder="+id, nil).Body.String()
	if !strings.Contains(body, `href="/assistant?folder=%2FFactures"`) {
		t.Errorf("lien vers l'assistant avec le dossier absent")
	}
	s.Assistant = nil
	if body := do(s, http.MethodGet, "/documents", nil).Body.String(); strings.Contains(body, `href="/assistant?folder=`) || strings.Contains(body, "Demander à l'assistant") {
		t.Error("lien vers l'assistant alors qu'il est désactivé")
	}
}

func TestAssistantAttach_CrossSiteRefused(t *testing.T) {
	s, _, store := newAttachServer(t, &blockingRunner{}, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	for _, path := range []string{"/assistant", "/assistant/x/messages"} {
		req := multipartRequest(t, path, [][2]string{{"text", "?"}}, []upload{{"file", "x.pdf", "%PDF x"}})
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		if rec := serveReq(s, req); rec.Code != http.StatusForbidden {
			t.Errorf("%s inter-site = %d, veut 403", path, rec.Code)
		}
	}
	if n := countJobs(t, store); n != 0 {
		t.Errorf("%d documents créés, veut 0", n)
	}
}

func TestAssistantAttach_RequiresSession(t *testing.T) {
	s, _, _ := newAuthServer(t)
	store := webapp.NewFakeStore()
	s.Jobs = webapp.NewJobManager(store, &blockingRunner{})
	s.Jobs.WorkDir = t.TempDir()
	s.Assistant = &assistant.Service{Store: assistant.NewFakeStore(), Runner: &scriptedModel{}, DefaultScope: tenancy.LocalScope()}
	for _, path := range []string{"/assistant", "/assistant/x/messages"} {
		rec := serveReq(s, multipartRequest(t, path, [][2]string{{"text", "?"}}, []upload{{"file", "x.pdf", "%PDF x"}}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("%s sans session = %d %q, veut /login", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if n := countJobs(t, store); n != 0 {
		t.Errorf("%d documents créés, veut 0", n)
	}
}
