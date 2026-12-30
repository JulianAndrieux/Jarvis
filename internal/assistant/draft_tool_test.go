package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	netmail "net/mail"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// draftReady configure une boîte et un faux dossier Brouillons sur svc.
func draftReady(t *testing.T, svc *mail.Service) *mail.FakeDrafts {
	t.Helper()
	svc.Key = secretbox.Key{9, 8, 7, 6, 5, 4, 3, 2, 1}
	svc.ConfigPath = filepath.Join(t.TempDir(), "mail.json")
	if err := mail.SaveConfigKey(svc.ConfigPath, mail.Config{Host: "imap.gmail.com:993", User: "moi@gmail.com", Password: "secret"}, svc.Key); err != nil {
		t.Fatal(err)
	}
	fd := mail.NewFakeDrafts()
	svc.ConnectDrafts = fd.Connect
	return fd
}

func TestTool_DraftEmailReply(t *testing.T) {
	f := newFixture(t)
	fd := draftReady(t, f.box.Mail)
	ctx := changes.WithOrigin(context.Background(), changes.Origin{By: changes.ByAssistant, Ref: "c1/r1"})
	text, err := f.tools["draft_email_reply"].Call(ctx, json.RawMessage(`{"id":"m2","text":"Bonjour Paul, jeudi convient."}`))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out["in_mailbox"] != true || out["sent"] != false || out["to"] != "paul@example.org" ||
		out["subject"] != "Re: Devis toiture" || out["mailbox"] != "[Gmail]/Drafts" || out["draft_id"] == "" {
		t.Errorf("résultat = %v", out)
	}
	last := f.steps[len(f.steps)-1]
	if !last.Action || last.Failed || last.Link != "/emails/m2" || !strings.Contains(last.Summary, "Brouillon") {
		t.Errorf("étape = %+v", last)
	}
	app := fd.Appended()
	if len(app) != 1 {
		t.Fatalf("APPEND = %d", len(app))
	}
	msg, _ := netmail.ReadMessage(bytes.NewReader(app[0].Msg))
	if to, _ := netmail.ParseAddress(msg.Header.Get("To")); to == nil || to.Address != "paul@example.org" {
		t.Errorf("To = %q", msg.Header.Get("To"))
	}
	m, _, _ := f.mails.Get(context.Background(), "m2")
	if len(m.Drafts) != 1 || m.Drafts[0].By != changes.ByAssistant || m.Drafts[0].Ref != "c1/r1" || !m.Drafts[0].InMailbox {
		t.Errorf("brouillons = %+v", m.Drafts)
	}
}

func TestTool_DraftEmailReply_Errors(t *testing.T) {
	f := newFixture(t)
	fd := draftReady(t, f.box.Mail)
	if _, err := f.mails.Save(context.Background(), mail.Mail{ID: "auto", From: mail.Address{Email: "no-reply@banque.example"}, Subject: "Relevé"}, nil); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]string{
		"inconnu":                           `{"id":"absent","text":"ok"}`,
		"texte vide":                        `{"id":"m2","text":"  "}`,
		"destinataire choisi par le modèle": `{"id":"m2","text":"ok","to":"pirate@example.org"}`,
		"cc":                                `{"id":"m2","text":"ok","cc":"pirate@example.org"}`,
		"automatique":                       `{"id":"auto","text":"ok"}`,
	} {
		if _, err := f.call(t, "draft_email_reply", a); err == nil {
			t.Errorf("%s : l'outil a réussi", name)
		}
	}
	if len(fd.Appended()) != 0 {
		t.Errorf("APPEND = %d, veut 0", len(fd.Appended()))
	}
}

// Un dépôt qui échoue le dit, et le brouillon reste dans Jarvis.
func TestTool_DraftEmailReply_KeptWhenNotDeposited(t *testing.T) {
	f := newFixture(t)
	fd := draftReady(t, f.box.Mail)
	fd.SetEntries(nil)
	_, err := f.call(t, "draft_email_reply", `{"id":"m2","text":"Réponse"}`)
	if err == nil || !strings.Contains(err.Error(), "gardé dans Jarvis") {
		t.Errorf("err = %v", err)
	}
	if m, _, _ := f.mails.Get(context.Background(), "m2"); len(m.Drafts) != 1 || m.Drafts[0].Text != "Réponse" {
		t.Errorf("brouillons = %+v", m.Drafts)
	}
}

func TestValidationNotice_MentionsDirectTools(t *testing.T) {
	for _, d := range (&Toolbox{Mail: &mail.Service{}, Jobs: &webapp.JobManager{}, Files: &filegen.Maker{}}).defs() {
		if d.direct && !strings.Contains(ValidationNotice, d.name) {
			t.Errorf("ValidationNotice ne cite pas l'outil direct %s", d.name)
		}
	}
	if !strings.Contains(DefaultInstructions, "draft_email_reply") {
		t.Error("les consignes par défaut ne parlent pas des brouillons")
	}
	if !strings.Contains(DefaultInstructions, "create_file") {
		t.Error("les consignes par défaut ne parlent pas des fichiers créés")
	}
}
