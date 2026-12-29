package mail

import (
	"bytes"
	"fmt"
	"mime"
	netmail "net/mail"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/email"
)

func TestReplySubject(t *testing.T) {
	cases := map[string]string{
		"Devis":       "Re: Devis",
		"Re: Devis":   "Re: Devis",
		"RE: Devis":   "RE: Devis",
		"re : Devis":  "re : Devis",
		"":            "Re: (sans objet)",
		"   ":         "Re: (sans objet)",
		"Réunion":     "Re: Réunion",
		"Reunion":     "Re: Reunion",
		"Fwd: Devis":  "Re: Fwd: Devis",
		"  Re:Devis ": "Re:Devis",
	}
	for in, want := range cases {
		if got := ReplySubject(in); got != want {
			t.Errorf("ReplySubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReplyReferences(t *testing.T) {
	cases := []struct{ refs, id, want string }{
		{"<a@x> <b@x>", "<c@x>", "<a@x> <b@x> <c@x>"},
		{"", "<c@x>", "<c@x>"},
		{"<a@x>", "", "<a@x>"},
		{"", "", ""},
		{"<a@x> <c@x>", "<c@x>", "<a@x> <c@x>"},
		{"<a@x>  \t <a@x>", "<b@x>", "<a@x> <b@x>"},
	}
	for _, c := range cases {
		if got := ReplyReferences(c.refs, c.id); got != c.want {
			t.Errorf("ReplyReferences(%q, %q) = %q, want %q", c.refs, c.id, got, c.want)
		}
	}
	var ids []string
	for i := 1; i <= 30; i++ {
		ids = append(ids, fmt.Sprintf("<%d@x>", i))
	}
	got := strings.Fields(ReplyReferences(strings.Join(ids, " "), "<31@x>"))
	if len(got) != 20 || got[0] != "<1@x>" || got[1] != "<13@x>" || got[19] != "<31@x>" {
		t.Errorf("long chain = %v, want the first and the 19 last", got)
	}
}

func sampleOutgoing() Outgoing {
	return Outgoing{
		From:       Address{Name: "Julian André", Email: "moi@gmail.com"},
		To:         Address{Name: "Paul Durand-Éloi", Email: "paul@example.org"},
		Subject:    "Re: Devis toiture — été",
		InReplyTo:  "<c@x>",
		References: "<a@x> <c@x>",
		MessageID:  "<id@jarvis.local>",
		Date:       time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		Text:       "Bonjour Paul,\nC'est d'accord pour jeudi.\n" + strings.Repeat("très long ", 200) + "\n",
	}
}

func TestCompose_ReplyHeadersAndEncoding(t *testing.T) {
	o := sampleOutgoing()
	raw, err := Compose(o)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.ReplaceAll(raw, []byte("\r\n"), nil), []byte("\n")) ||
		bytes.Contains(bytes.ReplaceAll(raw, []byte("\r\n"), nil), []byte("\r")) {
		t.Error("message has bare LF or CR: every line must end with CRLF")
	}
	for i, b := range raw {
		if b > 0x7f {
			t.Fatalf("byte %d = %#x: the message must be 7-bit", i, b)
		}
	}
	for _, line := range bytes.Split(raw, []byte("\r\n")) {
		if len(line) > 998 {
			t.Fatalf("line of %d bytes (RFC 5322: 998 at most)", len(line))
		}
	}
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	h := msg.Header
	if h.Get("In-Reply-To") != "<c@x>" || strings.Join(strings.Fields(h.Get("References")), " ") != "<a@x> <c@x>" ||
		h.Get("Message-Id") != "<id@jarvis.local>" || h.Get("MIME-Version") != "1.0" {
		t.Errorf("headers = %v", h)
	}
	if ct := h.Get("Content-Type"); !strings.EqualFold(ct, "text/plain; charset=utf-8") {
		t.Errorf("Content-Type = %q", ct)
	}
	if h.Get("Content-Transfer-Encoding") != "quoted-printable" {
		t.Errorf("Content-Transfer-Encoding = %q", h.Get("Content-Transfer-Encoding"))
	}
	if d, err := h.Date(); err != nil || !d.Equal(o.Date) {
		t.Errorf("Date = %v, %v", d, err)
	}
	dec := new(mime.WordDecoder)
	if s, err := dec.DecodeHeader(h.Get("Subject")); err != nil || s != o.Subject {
		t.Errorf("Subject = %q, %v", s, err)
	}
	to, err := netmail.ParseAddress(h.Get("To"))
	if err != nil || to.Name != o.To.Name || to.Address != o.To.Email {
		t.Errorf("To = %+v, %v", to, err)
	}
	from, err := netmail.ParseAddress(h.Get("From"))
	if err != nil || from.Name != o.From.Name || from.Address != o.From.Email {
		t.Errorf("From = %+v, %v", from, err)
	}
	parsed, err := email.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(parsed.Text) != strings.TrimSpace(o.Text) {
		t.Errorf("Text = %q", parsed.Text)
	}
	if parsed.Subject != o.Subject || len(parsed.To) != 1 || parsed.To[0].Name != o.To.Name || parsed.From[0].Email != o.From.Email {
		t.Errorf("parsed = %+v", parsed)
	}
}

func TestCompose_RejectsHeaderInjection(t *testing.T) {
	cases := map[string]func(*Outgoing){
		"objet":             func(o *Outgoing) { o.Subject = "Re: x\r\nBcc: pirate@x" },
		"objet LF":          func(o *Outgoing) { o.Subject = "Re: x\nBcc: pirate@x" },
		"nom destinataire":  func(o *Outgoing) { o.To.Name = "Paul\nBcc: pirate@x" },
		"adresse":           func(o *Outgoing) { o.To.Email = "paul@x\r\nBcc: pirate@x" },
		"in-reply-to":       func(o *Outgoing) { o.InReplyTo = "<c@x>\rBcc: p@x" },
		"references":        func(o *Outgoing) { o.References = "<a@x>\nBcc: p@x" },
		"message-id":        func(o *Outgoing) { o.MessageID = "<i@x>\x00" },
		"expéditeur":        func(o *Outgoing) { o.From.Email = "moi@x\nBcc: p@x" },
		"destinataire vide": func(o *Outgoing) { o.To.Email = "" },
		"sans arobase":      func(o *Outgoing) { o.To.Email = "paul" },
		"deux adresses":     func(o *Outgoing) { o.To.Email = "paul@x, pirate@y" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			o := sampleOutgoing()
			mutate(&o)
			raw, err := Compose(o)
			if err == nil || raw != nil {
				t.Errorf("Compose = %q, %v, want a refusal", raw, err)
			}
		})
	}
}

func TestCompose_BodyCannotForgeHeaders(t *testing.T) {
	o := sampleOutgoing()
	o.Text = "Bcc: pirate@x\n\nSuite\r\n.\r\nFin"
	raw, err := Compose(o)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Error("the body forged a Bcc header")
	}
	parsed, _ := email.Parse(raw)
	if !strings.Contains(parsed.Text, "Bcc: pirate@x") || !strings.Contains(parsed.Text, "Fin") {
		t.Errorf("Text = %q, want the line kept in the body", parsed.Text)
	}
}

func TestBuildReply(t *testing.T) {
	// La date de la citation est en heure locale (MongoDB rend de l'UTC).
	orig := Mail{
		From:       Address{Name: "Paul", Email: "paul@example.org"},
		Subject:    "Devis",
		MessageID:  "<c@x>",
		References: "<a@x>",
		Date:       time.Date(2026, 11, 15, 9, 0, 0, 0, time.Local).UTC(),
		Text:       "Ligne 1\nLigne 2",
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	me := Address{Email: "moi@gmail.com"}
	o, err := BuildReply(orig, me, "Bonjour Paul,\nD'accord.", now, "<id@x>")
	if err != nil {
		t.Fatal(err)
	}
	if o.To != orig.From || o.From != me || o.Subject != "Re: Devis" || o.InReplyTo != "<c@x>" ||
		o.References != "<a@x> <c@x>" || o.MessageID != "<id@x>" || !o.Date.Equal(now) {
		t.Errorf("Outgoing = %+v", o)
	}
	want := "Bonjour Paul,\nD'accord.\n\nLe 15/11/2026 09:00, Paul <paul@example.org> a écrit :\n> Ligne 1\n> Ligne 2\n"
	if o.Text != want {
		t.Errorf("Text = %q, want %q", o.Text, want)
	}

	long := orig
	long.Text = strings.Repeat("é", 4000)
	o, _ = BuildReply(long, me, "ok", now, "<id@x>")
	if !strings.Contains(o.Text, strings.Repeat("é", 3000)+"…") || strings.Contains(o.Text, strings.Repeat("é", 3001)) {
		t.Error("quoted text not cut at 3000 characters")
	}

	for name, c := range map[string]struct {
		m    Mail
		text string
	}{
		"automatique":  {Mail{From: Address{Email: "no-reply@banque.fr"}}, "ok"},
		"sans adresse": {Mail{From: Address{Name: "Paul"}}, "ok"},
		"texte vide":   {orig, "  \n "},
		"trop long":    {orig, strings.Repeat("a", MaxDraftText+1)},
	} {
		if _, err := BuildReply(c.m, me, c.text, now, "<id@x>"); err == nil {
			t.Errorf("%s : BuildReply accepted", name)
		}
	}
}

func TestNewMessageID(t *testing.T) {
	a, err := newMessageID("moi@gmail.com")
	if err != nil || !strings.HasPrefix(a, "<") || !strings.HasSuffix(a, "@gmail.com>") {
		t.Errorf("newMessageID = %q, %v", a, err)
	}
	b, _ := newMessageID("moi@gmail.com")
	if a == b {
		t.Error("two identical Message-IDs")
	}
	if c, _ := newMessageID("bizarre"); !strings.HasSuffix(c, "@jarvis.local>") {
		t.Errorf("newMessageID(no domain) = %q", c)
	}
}
