package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Brouillons de réponse préparés par l'assistant (jamais envoyés).

func newDraftServer(t *testing.T) (*Server, *assistant.Service, *mail.FakeStore) {
	t.Helper()
	s, store, _ := newMailServer(t)
	s.Mail.ConnectDrafts = mail.NewFakeDrafts().Connect
	svc := &assistant.Service{
		Store: assistant.NewFakeStore(),
		Runner: &scriptedModel{script: func(context.Context, assistant.Request) (assistant.Reply, error) {
			return assistant.Reply{Text: "ok"}, nil
		}},
		Tools: &assistant.Toolbox{Mail: s.Mail}, DefaultScope: tenancy.LocalScope(),
	}
	s.Assistant = svc
	t.Cleanup(svc.Wait)
	return s, svc, store
}

func conversationAt(t *testing.T, svc *assistant.Service, rec *httptest.ResponseRecorder) assistant.Conversation {
	t.Helper()
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/assistant/") {
		t.Fatalf("réponse = %d %q", rec.Code, loc)
	}
	svc.Wait()
	conv, ok, err := svc.Get(context.Background(), strings.TrimPrefix(loc, "/assistant/"))
	if err != nil || !ok {
		t.Fatalf("conversation %s : %v, %v", loc, ok, err)
	}
	return conv
}

func TestEmailDraft_StartsAssistantConversation(t *testing.T) {
	s, svc, _ := newDraftServer(t)
	rec := do(s, http.MethodPost, "/emails/m-alice/draft", url.Values{"instruction": {"Accepte samedi"}})
	conv := conversationAt(t, svc, rec)
	q := conv.Messages[0].Text
	for _, want := range []string{"m-alice", "draft_email_reply", "read_email", "Accepte samedi", "Dîner samedi ?", "alice@example.com"} {
		if !strings.Contains(q, want) {
			t.Errorf("question sans %q : %s", want, q)
		}
	}
	if !strings.HasPrefix(conv.Title, "Réponse à") {
		t.Errorf("titre = %q", conv.Title)
	}
}

func TestEmailDraft_WithoutInstruction(t *testing.T) {
	s, svc, _ := newDraftServer(t)
	conv := conversationAt(t, svc, do(s, http.MethodPost, "/emails/m-alice/draft", nil))
	if !strings.Contains(conv.Messages[0].Text, "propose une réponse adaptée") {
		t.Errorf("question = %s", conv.Messages[0].Text)
	}
}

func TestDraftQuestion_BoundsInstruction(t *testing.T) {
	m := mail.Mail{ID: "x", Subject: "Objet", From: mail.Address{Email: "a@b.c"}}
	q := draftQuestion(m, strings.Repeat("é", 5000))
	if strings.Contains(q, strings.Repeat("é", 2001)) || !strings.Contains(q, strings.Repeat("é", 2000)) {
		t.Error("consigne non bornée à 2000 caractères")
	}
	if first, _, _ := strings.Cut(q, "\n"); first != "Réponse à « Objet »" {
		t.Errorf("première ligne = %q", first)
	}
}

func TestEmailDraft_UnknownOrDisabled(t *testing.T) {
	s, svc, _ := newDraftServer(t)
	if rec := do(s, http.MethodPost, "/emails/absent/draft", nil); rec.Code != http.StatusNotFound {
		t.Errorf("email inconnu = %d", rec.Code)
	}
	if list, _ := svc.List(context.Background()); len(list) != 0 {
		t.Errorf("%d conversations créées, veut 0", len(list))
	}
	s.Assistant = nil
	if rec := do(s, http.MethodPost, "/emails/m-alice/draft", nil); rec.Code != http.StatusNotFound {
		t.Errorf("sans assistant = %d", rec.Code)
	}
}

func TestEmailDraft_CrossSiteRefused(t *testing.T) {
	s, svc, _ := newDraftServer(t)
	req := httptest.NewRequest(http.MethodPost, "/emails/m-alice/draft", strings.NewReader("instruction=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if rec := serveReq(s, req); rec.Code != http.StatusForbidden {
		t.Errorf("inter-site = %d, veut 403", rec.Code)
	}
	if list, _ := svc.List(context.Background()); len(list) != 0 {
		t.Errorf("%d conversations créées, veut 0", len(list))
	}
}

func TestEmailPage_ShowsDrafts(t *testing.T) {
	s, _, store := newDraftServer(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	store.AddDraft(ctx, "m-alice", mail.Draft{ID: "d1", Text: "Oui pour samedi <script>alert(1)</script>", To: mail.Address{Email: "alice@example.com"},
		Subject: "Re: Dîner samedi ?", Mailbox: "[Gmail]/Drafts", InMailbox: true, By: "assistant", CreatedAt: at})
	store.AddDraft(ctx, "m-alice", mail.Draft{ID: "d2", Text: "Second essai", Error: "dossier Brouillons introuvable", CreatedAt: at.Add(time.Hour)})
	body := do(s, http.MethodGet, "/emails/m-alice", nil).Body.String()
	for _, want := range []string{
		"Brouillons de réponse", "29/12/2026 10:00", "29/12/2026 11:00", "[Gmail]/Drafts",
		"dossier Brouillons introuvable", "Oui pour samedi &lt;script&gt;", "Second essai",
		`action="/emails/m-alice/draft"`, `name="instruction"`, "ne l'envoie jamais",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche sans %q", want)
		}
	}
	if strings.Contains(body, "<script>alert(1)") {
		t.Error("texte du brouillon non échappé")
	}
	// Du plus récent au plus ancien.
	if strings.Index(body, "Second essai") > strings.Index(body, "Oui pour samedi") {
		t.Error("brouillons pas du plus récent au plus ancien")
	}
}

func TestEmailPage_NoDraftButtonForAutomatedSender(t *testing.T) {
	s, _, store := newDraftServer(t)
	store.Save(context.Background(), mail.Mail{ID: "m-auto", From: mail.Address{Email: "no-reply@banque.fr"}, Subject: "Relevé", Date: time.Now()}, nil)
	if body := do(s, http.MethodGet, "/emails/m-auto", nil).Body.String(); strings.Contains(body, `/emails/m-auto/draft`) {
		t.Error("bouton de réponse offert pour un expéditeur automatique")
	}
	if body := do(s, http.MethodGet, "/emails/m-alice", nil).Body.String(); !strings.Contains(body, `/emails/m-alice/draft`) {
		t.Error("bouton de réponse absent")
	}
	s.Assistant = nil
	if body := do(s, http.MethodGet, "/emails/m-alice", nil).Body.String(); strings.Contains(body, `/emails/m-alice/draft`) {
		t.Error("bouton de réponse offert sans assistant")
	}
}
