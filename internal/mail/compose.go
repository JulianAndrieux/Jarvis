package mail

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Brouillons de réponse (ticket « brouillons de réponse ») : Jarvis
// construit le message, le dépose dans le dossier Brouillons de la boîte
// et ne l'envoie jamais — il n'y a pas de SMTP dans Jarvis.

const (
	// MaxDraftText : le texte d'un brouillon, au plus (en caractères).
	MaxDraftText = 20000
	// maxQuotedReply : le texte d'origine cité sous la réponse, au plus.
	maxQuotedReply = 3000
	// maxReferences : identifiants gardés dans References (le premier et
	// les plus récents, usage courant de RFC 5322 §3.6.4).
	maxReferences = 20
	// maxSubject : l'objet, au plus (en caractères).
	maxSubject = 300
)

// Outgoing : un message à déposer (jamais à envoyer).
type Outgoing struct {
	From, To   Address
	Subject    string
	InReplyTo  string
	References string
	MessageID  string
	Date       time.Time
	Text       string
}

// errHeaderBreak : un retour à la ligne dans un en-tête en injecterait un
// autre (« \r\nBcc: … »).
var errHeaderBreak = errors.New("mail: retour à la ligne interdit dans un en-tête")

// headerSafe refuse toute valeur d'en-tête contenant \r, \n ou \x00.
func headerSafe(values ...string) error {
	for _, v := range values {
		if strings.ContainsAny(v, "\r\n\x00") {
			return errHeaderBreak
		}
	}
	return nil
}

// checkAddress : une seule adresse, bien formée.
func checkAddress(role string, a Address) error {
	if a.Email == "" || !strings.Contains(a.Email, "@") {
		return fmt.Errorf("mail: adresse %s invalide %q", role, a.Email)
	}
	p, err := netmail.ParseAddress(a.Email)
	if err != nil || p.Address != a.Email {
		return fmt.Errorf("mail: adresse %s invalide %q", role, a.Email)
	}
	return nil
}

// Compose construit le message en RFC 5322 : UTF-8, en-têtes encodés
// (RFC 2047), corps en quoted-printable, fins de ligne CRLF. Tout retour
// à la ligne dans un en-tête est refusé (rien n'est construit).
func Compose(o Outgoing) ([]byte, error) {
	if err := headerSafe(o.From.Name, o.From.Email, o.To.Name, o.To.Email, o.Subject,
		o.InReplyTo, o.References, o.MessageID); err != nil {
		return nil, err
	}
	if err := checkAddress("de l'expéditeur", o.From); err != nil {
		return nil, err
	}
	if err := checkAddress("du destinataire", o.To); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	date := o.Date
	if date.IsZero() {
		date = time.Now()
	}
	header("Date", date.Format(time.RFC1123Z))
	header("From", (&netmail.Address{Name: o.From.Name, Address: o.From.Email}).String())
	header("To", (&netmail.Address{Name: o.To.Name, Address: o.To.Email}).String())
	header("Subject", encodeSubject(o.Subject))
	if o.MessageID != "" {
		header("Message-ID", o.MessageID)
	}
	if o.InReplyTo != "" {
		header("In-Reply-To", o.InReplyTo)
	}
	if refs := strings.Fields(o.References); len(refs) > 0 {
		header("References", strings.Join(refs, "\r\n "))
	}
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=utf-8")
	header("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(o.Text)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	w := quotedprintable.NewWriter(&b)
	if _, err := w.Write([]byte(text)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// encodeSubject : l'objet tel quel s'il est en ASCII imprimable, sinon en
// mots encodés (RFC 2047), un par ligne de continuation.
func encodeSubject(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	return strings.ReplaceAll(mime.QEncoding.Encode("utf-8", s), "?= =?", "?=\r\n =?")
}

var replyPrefix = regexp.MustCompile(`(?i)^re\s*:`)

// ReplySubject : « Re: » + l'objet, sans le doubler.
func ReplySubject(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Re: (sans objet)"
	}
	if replyPrefix.MatchString(s) {
		return s
	}
	return "Re: " + s
}

// ReplyReferences : la chaîne References d'une réponse — celle de
// l'origine suivie de son Message-ID, sans doublon, bornée à
// maxReferences (le premier et les plus récents).
func ReplyReferences(refs, msgID string) string {
	var out []string
	seen := map[string]bool{}
	for _, id := range append(strings.Fields(refs), strings.Fields(msgID)...) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) > maxReferences {
		out = append(out[:1], out[len(out)-(maxReferences-1):]...)
	}
	return strings.Join(out, " ")
}

// BuildReply prépare la réponse à orig : destinataire = expéditeur
// d'origine (jamais un autre), objet « Re: », In-Reply-To et References
// pour rester dans le fil, et le message d'origine cité à la fin.
func BuildReply(orig Mail, from Address, text string, now time.Time, msgID string) (Outgoing, error) {
	if orig.From.Email == "" {
		return Outgoing{}, errors.New("mail: l'email n'a pas d'adresse d'expéditeur : pas de réponse possible")
	}
	if AutomatedSender(orig.From.Email) {
		return Outgoing{}, fmt.Errorf("mail: %s est un expéditeur automatique : pas de réponse possible", orig.From.Email)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return Outgoing{}, errors.New("mail: le texte de la réponse est vide")
	}
	if n := utf8.RuneCountInString(text); n > MaxDraftText {
		return Outgoing{}, fmt.Errorf("mail: réponse de %d caractères (au plus %d)", n, MaxDraftText)
	}
	subject := ReplySubject(orig.Subject)
	if utf8.RuneCountInString(subject) > maxSubject {
		subject = string([]rune(subject)[:maxSubject]) + "…"
	}
	return Outgoing{
		From: from, To: orig.From,
		Subject:    subject,
		InReplyTo:  strings.TrimSpace(orig.MessageID),
		References: ReplyReferences(orig.References, orig.MessageID),
		MessageID:  msgID,
		Date:       now,
		Text:       text + "\n\n" + quoteOriginal(orig),
	}, nil
}

// quoteOriginal : « Le JJ/MM/AAAA HH:MM, X a écrit : » puis le texte
// d'origine en lignes « > », coupé à maxQuotedReply caractères.
func quoteOriginal(m Mail) string {
	var b strings.Builder
	if m.Date.IsZero() {
		fmt.Fprintf(&b, "%s a écrit :\n", m.From)
	} else {
		fmt.Fprintf(&b, "Le %s, %s a écrit :\n", m.Date.Local().Format("02/01/2006 15:04"), m.From)
	}
	text := strings.TrimSpace(strings.ReplaceAll(m.Text, "\r\n", "\n"))
	if r := []rune(text); len(r) > maxQuotedReply {
		text = string(r[:maxQuotedReply]) + "…"
	}
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			b.WriteString(">\n")
		} else {
			b.WriteString("> " + line + "\n")
		}
	}
	return b.String()
}

// newMessageID : un identifiant unique, au domaine de l'expéditeur.
func newMessageID(from string) (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	domain := "jarvis.local"
	if _, d, ok := strings.Cut(from, "@"); ok && d != "" && !strings.ContainsAny(d, "<>@ \r\n") {
		domain = d
	}
	return "<" + hex.EncodeToString(buf[:]) + "@" + domain + ">", nil
}
