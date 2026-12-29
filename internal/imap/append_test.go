package imap

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestClient_ListFindsAttributes(t *testing.T) {
	conn := fakeServer(t, "* OK ready", []step{
		{expect: `LIST "" "*"`, reply: []string{
			"* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n",
			"* LIST (\\HasNoChildren \\Drafts) \"/\" \"[Gmail]/Drafts\"\r\n",
			"* LIST (\\Noselect) NIL \"Racine\"\r\n",
			"* LIST (\\HasNoChildren) \"/\" {11}\r\nDossier \"x\"\r\n",
			"$T OK LIST completed\r\n",
		}},
	})
	c, err := NewClient(conn)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.List("", "*")
	if err != nil {
		t.Fatalf("List : %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("List = %+v, want 4 entries", got)
	}
	want := []struct {
		name, delim string
		drafts      bool
	}{{"INBOX", "/", false}, {"[Gmail]/Drafts", "/", true}, {"Racine", "", false}, {`Dossier "x"`, "/", false}}
	for i, w := range want {
		e := got[i]
		if e.Name != w.name || e.Delimiter != w.delim || e.Has(`\drafts`) != w.drafts {
			t.Errorf("entry %d = %+v, want %+v", i, e, w)
		}
	}
	if !got[2].Has(`\NOSELECT`) {
		t.Errorf("attributes = %v, want \\Noselect (case-insensitive)", got[2].Attributes)
	}
}

func TestClient_AppendSendsLiteralWithDraftFlag(t *testing.T) {
	msg := "From: moi@gmail.com\r\nSubject: Re: Devis\r\n\r\nBonjour\r\n"
	date := time.Date(2026, 12, 29, 10, 0, 0, 0, time.FixedZone("CET", 3600))
	conn := fakeServerLit(t, "* OK ready", []litStep{{
		step: step{
			expect: fmt.Sprintf(`APPEND "[Gmail]/Drafts" (\Draft) "29-Dec-2026 10:00:00 +0100" {%d}`, len(msg)),
			reply:  []string{"+ Ready for literal data\r\n"},
		},
		literal: len(msg), body: msg,
		after: []string{"$T OK [APPENDUID 1 42] APPEND completed\r\n"},
	}})
	c, err := NewClient(conn)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Append("[Gmail]/Drafts", []string{`\Draft`}, date, []byte(msg)); err != nil {
		t.Fatalf("Append : %v", err)
	}
}

// Refus avant la demande de suite : le littéral n'est jamais envoyé (le
// faux serveur signale toute donnée de trop).
func TestClient_AppendRefusedBeforeContinuation(t *testing.T) {
	msg := "Subject: x\r\n\r\ny\r\n"
	conn := fakeServer(t, "* OK ready", []step{{
		expect: fmt.Sprintf(`APPEND "Drafts" (\Draft) "29-Dec-2026 10:00:00 +0000" {%d}`, len(msg)),
		reply:  []string{"$T NO [OVERQUOTA] Quota dépassé\r\n"},
	}})
	c, _ := NewClient(conn)
	err := c.Append("Drafts", []string{`\Draft`}, time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), []byte(msg))
	if err == nil || !strings.Contains(err.Error(), "Quota dépassé") {
		t.Errorf("Append = %v, want the server's refusal", err)
	}
}

func TestClient_AppendRefusedAfterLiteral(t *testing.T) {
	msg := "Subject: x\r\n\r\ny\r\n"
	conn := fakeServerLit(t, "* OK ready", []litStep{{
		step: step{
			expect: fmt.Sprintf(`APPEND "Drafts" (\Draft) "29-Dec-2026 10:00:00 +0000" {%d}`, len(msg)),
			reply:  []string{"+ go ahead\r\n"},
		},
		literal: len(msg), body: msg,
		after: []string{"$T NO [TRYCREATE] Boîte inconnue\r\n"},
	}})
	c, _ := NewClient(conn)
	err := c.Append("Drafts", []string{`\Draft`}, time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), []byte(msg))
	if err == nil || !strings.Contains(err.Error(), "Boîte inconnue") {
		t.Errorf("Append = %v, want the server's refusal", err)
	}
}

// Arguments dangereux refusés avant tout envoi (le serveur n'attend rien).
func TestClient_AppendRejectsUnsafeArgs(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		box   string
		flags []string
		msg   []byte
	}{
		{"retour à la ligne dans le dossier", "Drafts\r\nA9 DELETE INBOX", []string{`\Draft`}, []byte("x")},
		{"flag invalide", "Drafts", []string{`\Draft) (\Seen`}, []byte("x")},
		{"flag sans barre", "Drafts", []string{"Draft"}, []byte("x")},
		{"message vide", "Drafts", []string{`\Draft`}, nil},
		{"message trop gros", "Drafts", []string{`\Draft`}, make([]byte, maxAppend+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewClient(fakeServer(t, "* OK ready", nil))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Append(tc.box, tc.flags, now, tc.msg); err == nil {
				t.Error("Append accepted an unsafe argument")
			}
		})
	}
}

// Garde : la boîte de réception ne s'ouvre qu'en EXAMINE (lecture seule),
// et le client ne sait ni modifier des flags, ni supprimer, ni envoyer —
// sa seule écriture est l'APPEND d'un brouillon.
func TestClient_HasNoSelectMethod(t *testing.T) {
	typ := reflect.TypeOf(&Client{})
	for i := 0; i < typ.NumMethod(); i++ {
		name := strings.ToLower(typ.Method(i).Name)
		for _, bad := range []string{"select", "store", "send", "smtp", "expunge", "delete", "copy", "move"} {
			if strings.Contains(name, bad) {
				t.Errorf("imap.Client has method %s: the mailbox must stay read-only (only APPEND of a draft is allowed)", typ.Method(i).Name)
			}
		}
	}
}
