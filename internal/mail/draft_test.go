package mail

import (
	"bytes"
	"context"
	"errors"
	netmail "net/mail"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/imap"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

var draftNow = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

// draftService : une boîte configurée, un email de Paul (m1), un faux
// dossier Brouillons.
func draftService(t *testing.T) (*Service, *FakeStore, *FakeDrafts) {
	t.Helper()
	store := NewFakeStore()
	fd := NewFakeDrafts()
	s := &Service{
		Store: store, Syncer: &Syncer{Store: store},
		ConfigPath:    filepath.Join(t.TempDir(), "mail.json"),
		Key:           testKey,
		Now:           func() time.Time { return draftNow },
		ConnectDrafts: fd.Connect,
	}
	if err := SaveConfigKey(s.ConfigPath, cfg, testKey); err != nil {
		t.Fatal(err)
	}
	m := Mail{
		ID: "m1", Account: cfg.User, Mailbox: "INBOX", UID: 1, MessageID: "<c@x>", References: "<a@x>",
		From: Address{Name: "Paul Durand", Email: "paul@example.org"}, Subject: "Devis toiture",
		Date: draftNow.Add(-24 * time.Hour), Text: "Pouvez-vous confirmer jeudi ?",
	}
	if _, err := store.Save(context.Background(), m, nil); err != nil {
		t.Fatal(err)
	}
	return s, store, fd
}

func TestPrepareReply_AppendsToDraftsFolder(t *testing.T) {
	s, store, fd := draftService(t)
	ctx := context.Background()
	d, err := s.PrepareReply(ctx, "m1", "Bonjour Paul,\nJeudi me convient.", Draft{Instruction: "accepte", By: "assistant", Ref: "c1/r1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fd.Calls(), "|"); got != "CONNECT|LIST|APPEND|LOGOUT" {
		t.Errorf("calls = %s", got)
	}
	app := fd.Appended()
	if len(app) != 1 || app[0].Mailbox != "[Gmail]/Drafts" || strings.Join(app[0].Flags, " ") != `\Draft` || !app[0].Date.Equal(draftNow) {
		t.Fatalf("appended = %+v", app)
	}
	msg, err := netmail.ReadMessage(bytes.NewReader(app[0].Msg))
	if err != nil {
		t.Fatal(err)
	}
	to, _ := netmail.ParseAddress(msg.Header.Get("To"))
	from, _ := netmail.ParseAddress(msg.Header.Get("From"))
	if to.Address != "paul@example.org" || from.Address != cfg.User || msg.Header.Get("In-Reply-To") != "<c@x>" ||
		msg.Header.Get("Subject") != "Re: Devis toiture" || msg.Header.Get("Message-Id") != d.MessageID {
		t.Errorf("headers = %v", msg.Header)
	}
	if d.ID == "" || !d.InMailbox || d.Mailbox != "[Gmail]/Drafts" || d.Error != "" || d.Text != "Bonjour Paul,\nJeudi me convient." ||
		d.Instruction != "accepte" || d.By != "assistant" || d.Ref != "c1/r1" || d.To.Email != "paul@example.org" ||
		d.Subject != "Re: Devis toiture" || !d.CreatedAt.Equal(draftNow) {
		t.Errorf("draft = %+v", d)
	}
	m, _, _ := store.Get(ctx, "m1")
	if len(m.Drafts) != 1 || m.Drafts[0] != d {
		t.Errorf("stored drafts = %+v", m.Drafts)
	}
}

func TestPrepareReply_NoDraftsFolder(t *testing.T) {
	s, store, fd := draftService(t)
	fd.SetEntries([]imap.ListEntry{{Name: "INBOX"}, {Name: "Brouillons"}}) // pas d'attribut \Drafts
	d, err := s.PrepareReply(context.Background(), "m1", "Réponse", Draft{})
	if err == nil || !strings.Contains(err.Error(), "Brouillons introuvable") {
		t.Errorf("err = %v", err)
	}
	if len(fd.Appended()) != 0 {
		t.Error("APPEND without a \\Drafts folder: Jarvis must never guess a name")
	}
	m, _, _ := store.Get(context.Background(), "m1")
	if d.ID == "" || d.InMailbox || d.Error == "" || len(m.Drafts) != 1 || m.Drafts[0].Text != "Réponse" {
		t.Errorf("draft = %+v, stored %+v", d, m.Drafts)
	}
}

func TestPrepareReply_AppendFailsKeepsText(t *testing.T) {
	s, store, fd := draftService(t)
	fd.FailAppend(errors.New("NO [OVERQUOTA] quota"))
	d, err := s.PrepareReply(context.Background(), "m1", "Mon texte", Draft{})
	if err == nil || !strings.Contains(err.Error(), "OVERQUOTA") {
		t.Errorf("err = %v", err)
	}
	m, _, _ := store.Get(context.Background(), "m1")
	if len(m.Drafts) != 1 || m.Drafts[0].Text != "Mon texte" || m.Drafts[0].InMailbox || !strings.Contains(m.Drafts[0].Error, "OVERQUOTA") || d.ID != m.Drafts[0].ID {
		t.Errorf("stored = %+v", m.Drafts)
	}
	if got := strings.Join(fd.Calls(), "|"); got != "CONNECT|LIST|APPEND|LOGOUT" {
		t.Errorf("calls = %s (the session must be closed)", got)
	}
}

func TestPrepareReply_ConnectFails(t *testing.T) {
	s, store, fd := draftService(t)
	fd.FailConnect(errors.New("connexion refusée"))
	if _, err := s.PrepareReply(context.Background(), "m1", "Mon texte", Draft{}); err == nil {
		t.Error("PrepareReply = nil")
	}
	m, _, _ := store.Get(context.Background(), "m1")
	if len(m.Drafts) != 1 || m.Drafts[0].Text != "Mon texte" || !strings.Contains(m.Drafts[0].Error, "connexion refusée") {
		t.Errorf("stored = %+v", m.Drafts)
	}
}

func TestPrepareReply_Refusals(t *testing.T) {
	cases := map[string]func(*Service, *FakeStore) (id, text string){
		"email inconnu": func(*Service, *FakeStore) (string, string) { return "absent", "ok" },
		"boîte non configurée": func(s *Service, _ *FakeStore) (string, string) {
			s.ConfigPath = ""
			return "m1", "ok"
		},
		"brouillons indisponibles": func(s *Service, _ *FakeStore) (string, string) {
			s.ConnectDrafts = nil
			return "m1", "ok"
		},
		"expéditeur automatique": func(_ *Service, st *FakeStore) (string, string) {
			st.Save(context.Background(), Mail{ID: "auto", From: Address{Email: "no-reply@banque.fr"}, Subject: "x"}, nil)
			return "auto", "ok"
		},
		"texte vide": func(*Service, *FakeStore) (string, string) { return "m1", "  " },
		"objet piégé": func(_ *Service, st *FakeStore) (string, string) {
			st.Save(context.Background(), Mail{ID: "trap", From: Address{Email: "paul@example.org"}, Subject: "x\r\nBcc: pirate@x"}, nil)
			return "trap", "ok"
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			s, store, fd := draftService(t)
			connectorUsed := s.ConnectDrafts != nil
			id, text := setup(s, store)
			if _, err := s.PrepareReply(context.Background(), id, text, Draft{}); err == nil {
				t.Error("PrepareReply accepted")
			}
			if connectorUsed && len(fd.Calls()) != 0 {
				t.Errorf("calls = %v, want no connection", fd.Calls())
			}
			if m, ok, _ := store.Get(context.Background(), id); ok && len(m.Drafts) != 0 {
				t.Errorf("a refusal stored a draft: %+v", m.Drafts)
			}
		})
	}
}

func TestPrepareReply_ScopedToEnv(t *testing.T) {
	s, _, fd := draftService(t)
	ctx := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "B", User: "u", Role: tenancy.RoleOwner})
	if _, err := s.PrepareReply(ctx, "m1", "ok", Draft{}); err == nil {
		t.Error("PrepareReply reached an email of another environment")
	}
	if len(fd.Calls()) != 0 {
		t.Errorf("calls = %v", fd.Calls())
	}
}

func TestFindDrafts(t *testing.T) {
	entries := []imap.ListEntry{
		{Name: "INBOX"},
		{Name: "[Gmail]/Brouillons", Attributes: []string{`\HasNoChildren`, `\DRAFTS`}},
		{Name: "Autre", Attributes: []string{`\Drafts`}},
	}
	if box, ok := FindDrafts(entries); !ok || box != "[Gmail]/Brouillons" {
		t.Errorf("FindDrafts = %q, %v", box, ok)
	}
	if _, ok := FindDrafts(entries[:1]); ok {
		t.Error("FindDrafts found a folder without \\Drafts")
	}
}
