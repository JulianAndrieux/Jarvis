// Package imap est un client IMAP4rev1 minimal (RFC 3501), écrit sur la
// bibliothèque standard (jalon 39) : juste ce qu'il faut pour relever une
// boîte de réception en lecture seule — connexion TLS, LOGIN (mot de
// passe d'application), EXAMINE, UID SEARCH, UID FETCH du message brut.
// Le message brut est ensuite lu par internal/email.
//
// Une seule écriture (ticket « brouillons de réponse ») : LIST pour
// trouver le dossier Brouillons, puis APPEND d'un brouillon (flag
// \Draft), sur une connexion à part de la relève. Ni SELECT, ni STORE,
// ni envoi : Jarvis n'envoie jamais d'email.
package imap

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Client : une session IMAP. Pas sûr pour un usage concurrent.
type Client struct {
	conn net.Conn
	r    *bufio.Reader
	tag  int
}

// Mailbox : l'état d'une boîte ouverte.
type Mailbox struct {
	// UIDValidity : si elle change, les UID déjà vus ne désignent plus
	// les mêmes messages (RFC 3501, 2.3.1.1).
	UIDValidity uint32
	Exists      int
}

// Message : un message relevé, brut (RFC 5322).
type Message struct {
	UID          uint32
	Flags        []string
	InternalDate time.Time
	Size         int
	Raw          []byte
}

// Seen : le message a déjà été lu dans la boîte.
func (m Message) Seen() bool {
	for _, f := range m.Flags {
		if strings.EqualFold(f, `\Seen`) {
			return true
		}
	}
	return false
}

// Dial ouvre une session sur addr (« imap.gmail.com:993 »), en TLS si
// useTLS. L'échéance de ctx vaut pour toute la session : une connexion
// muette ne bloque jamais la relève.
func Dial(ctx context.Context, addr string, useTLS bool) (*Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("imap: connexion à %s : %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	if useTLS {
		host, _, _ := net.SplitHostPort(addr)
		tc := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			stop()
			conn.Close()
			return nil, fmt.Errorf("imap: TLS avec %s : %w", addr, err)
		}
		conn = tc
	}
	c, err := NewClient(conn)
	if err != nil {
		stop()
		conn.Close()
		return nil, err
	}
	return c, nil
}

// NewClient démarre une session sur une connexion déjà ouverte : lit
// l'accueil du serveur.
func NewClient(conn net.Conn) (*Client, error) {
	c := &Client{conn: conn, r: bufio.NewReader(conn)}
	greet, err := c.readResponse()
	if err != nil {
		return nil, fmt.Errorf("imap: accueil : %w", err)
	}
	if greet.tag != "*" || (greet.status != "OK" && greet.status != "PREAUTH") {
		return nil, fmt.Errorf("imap: accueil refusé : %s %s", greet.status, greet.text)
	}
	return c, nil
}

// Close ferme la connexion sans LOGOUT.
func (c *Client) Close() error { return c.conn.Close() }

// Login s'authentifie (mot de passe d'application pour Gmail).
func (c *Client) Login(user, password string) error {
	u, err := quote(user)
	if err != nil {
		return err
	}
	p, err := quote(password)
	if err != nil {
		return err
	}
	if _, err := c.command("LOGIN " + u + " " + p); err != nil {
		return fmt.Errorf("imap: connexion refusée : %w", err)
	}
	return nil
}

// Examine ouvre une boîte en lecture seule : la relève ne marque jamais
// un message comme lu.
func (c *Client) Examine(mailbox string) (Mailbox, error) {
	q, err := quote(mailbox)
	if err != nil {
		return Mailbox{}, err
	}
	untagged, err := c.command("EXAMINE " + q)
	if err != nil {
		return Mailbox{}, fmt.Errorf("imap: ouverture de %s : %w", mailbox, err)
	}
	var box Mailbox
	for _, r := range untagged {
		if r.status == "OK" && strings.HasPrefix(r.text, "[UIDVALIDITY ") {
			v, _, _ := strings.Cut(strings.TrimPrefix(r.text, "[UIDVALIDITY "), "]")
			n, _ := strconv.ParseUint(v, 10, 32)
			box.UIDValidity = uint32(n)
		}
		if len(r.fields) == 2 && r.fields[1] == "EXISTS" {
			box.Exists, _ = strconv.Atoi(str(r.fields[0]))
		}
	}
	return box, nil
}

// SearchSince : les UID des messages reçus depuis le jour de since (date
// seule, au sens du serveur).
func (c *Client) SearchSince(since time.Time) ([]uint32, error) {
	return c.search("UID SEARCH SINCE " + since.Format("2-Jan-2006"))
}

// SearchAfter : les UID strictement supérieurs à uid.
func (c *Client) SearchAfter(uid uint32) ([]uint32, error) {
	all, err := c.search(fmt.Sprintf("UID SEARCH UID %d:*", uid+1))
	if err != nil {
		return nil, err
	}
	// « n:* » inclut toujours le dernier message, même d'UID inférieur.
	var out []uint32
	for _, u := range all {
		if u > uid {
			out = append(out, u)
		}
	}
	return out, nil
}

func (c *Client) search(cmd string) ([]uint32, error) {
	untagged, err := c.command(cmd)
	if err != nil {
		return nil, fmt.Errorf("imap: recherche : %w", err)
	}
	var out []uint32
	for _, r := range untagged {
		if len(r.fields) == 0 || r.fields[0] != "SEARCH" {
			continue
		}
		for _, f := range r.fields[1:] {
			if n, err := strconv.ParseUint(str(f), 10, 32); err == nil {
				out = append(out, uint32(n))
			}
		}
	}
	return out, nil
}

// Fetch relève les messages bruts de ces UID, sans les marquer comme lus
// (BODY.PEEK).
func (c *Client) Fetch(uids []uint32) ([]Message, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	set := make([]string, len(uids))
	for i, u := range uids {
		set[i] = strconv.FormatUint(uint64(u), 10)
	}
	untagged, err := c.command("UID FETCH " + strings.Join(set, ",") + " (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[])")
	if err != nil {
		return nil, fmt.Errorf("imap: relève : %w", err)
	}
	var out []Message
	for _, r := range untagged {
		if len(r.fields) != 3 || r.fields[1] != "FETCH" {
			continue
		}
		items, _ := r.fields[2].([]any)
		var m Message
		for i := 0; i+1 < len(items); i += 2 {
			key, val := strings.ToUpper(str(items[i])), items[i+1]
			switch key {
			case "UID":
				n, _ := strconv.ParseUint(str(val), 10, 32)
				m.UID = uint32(n)
			case "FLAGS":
				list, _ := val.([]any)
				for _, f := range list {
					m.Flags = append(m.Flags, str(f))
				}
			case "INTERNALDATE":
				m.InternalDate, _ = time.Parse("_2-Jan-2006 15:04:05 -0700", str(val))
			case "RFC822.SIZE":
				m.Size, _ = strconv.Atoi(str(val))
			case "BODY[]":
				switch v := val.(type) {
				case []byte:
					m.Raw = v
				case string:
					m.Raw = []byte(v)
				}
			}
		}
		if m.UID != 0 {
			out = append(out, m)
		}
	}
	return out, nil
}

// Logout termine la session et ferme la connexion.
func (c *Client) Logout() error {
	_, err := c.command("LOGOUT")
	c.conn.Close()
	return err
}

// ListEntry : une boîte rendue par LIST.
type ListEntry struct {
	// Attributes : « \HasNoChildren », « \Drafts » (RFC 6154)…
	Attributes []string
	Delimiter  string // "" : NIL
	// Name : tel que rendu par le serveur (UTF-7 modifié éventuel non
	// décodé) — c'est ce nom qu'attendent les autres commandes.
	Name string
}

// Has : l'entrée porte cet attribut (sans casse).
func (e ListEntry) Has(attr string) bool {
	for _, a := range e.Attributes {
		if strings.EqualFold(a, attr) {
			return true
		}
	}
	return false
}

// List : les boîtes correspondant à pattern sous ref (LIST ref pattern).
func (c *Client) List(ref, pattern string) ([]ListEntry, error) {
	r, err := quote(ref)
	if err != nil {
		return nil, err
	}
	p, err := quote(pattern)
	if err != nil {
		return nil, err
	}
	untagged, err := c.command("LIST " + r + " " + p)
	if err != nil {
		return nil, fmt.Errorf("imap: liste des boîtes : %w", err)
	}
	var out []ListEntry
	for _, u := range untagged {
		if len(u.fields) != 4 || !strings.EqualFold(str(u.fields[0]), "LIST") {
			continue
		}
		var e ListEntry
		attrs, _ := u.fields[1].([]any)
		for _, a := range attrs {
			e.Attributes = append(e.Attributes, str(a))
		}
		// Un atome NIL et une chaîne "NIL" se lisent pareil ici ; un
		// délimiteur fait un caractère, donc "NIL" ne peut être que l'atome.
		if d := str(u.fields[2]); !strings.EqualFold(d, "NIL") {
			e.Delimiter = d
		}
		e.Name = str(u.fields[3])
		out = append(out, e)
	}
	return out, nil
}

// maxAppend borne un message déposé par APPEND.
const maxAppend = 10 << 20

// Append dépose msg dans mailbox avec ces flags (« \Draft ») — la seule
// écriture du client, faite sur une connexion à part de la relève. Le
// message est envoyé en littéral, seulement après la demande de suite du
// serveur.
func (c *Client) Append(mailbox string, flags []string, date time.Time, msg []byte) error {
	q, err := quote(mailbox)
	if err != nil {
		return err
	}
	for _, f := range flags {
		if !isSystemFlag(f) {
			return fmt.Errorf("imap: flag invalide %q", f)
		}
	}
	if len(msg) == 0 || len(msg) > maxAppend {
		return fmt.Errorf("imap: message de %d octets refusé (1 à %d)", len(msg), maxAppend)
	}
	d, _ := quote(date.Format("02-Jan-2006 15:04:05 -0700"))
	prefix := "APPEND " + q + " (" + strings.Join(flags, " ") + ") " + d
	if _, err := c.commandLiteral(prefix, msg); err != nil {
		return fmt.Errorf("imap: dépôt dans %s : %w", mailbox, err)
	}
	return nil
}

// isSystemFlag : « \Draft », « \Seen »… (une barre puis des lettres).
func isSystemFlag(f string) bool {
	if len(f) < 2 || f[0] != '\\' {
		return false
	}
	for _, r := range f[1:] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// command envoie une commande étiquetée et lit les réponses jusqu'à son
// achèvement : les réponses non étiquetées, ou l'erreur du serveur.
func (c *Client) command(cmd string) ([]response, error) {
	c.tag++
	tag := "A" + strconv.Itoa(c.tag)
	if _, err := fmt.Fprintf(c.conn, "%s %s\r\n", tag, cmd); err != nil {
		return nil, err
	}
	return c.await(tag, nil)
}

// commandLiteral envoie « prefix {n} » puis, à la demande de suite du
// serveur seulement, le littéral. Un refus avant la demande de suite rend
// l'erreur sans jamais envoyer le littéral.
func (c *Client) commandLiteral(prefix string, lit []byte) ([]response, error) {
	c.tag++
	tag := "A" + strconv.Itoa(c.tag)
	if _, err := fmt.Fprintf(c.conn, "%s %s {%d}\r\n", tag, prefix, len(lit)); err != nil {
		return nil, err
	}
	sent := false
	return c.await(tag, func() error {
		if sent {
			return errors.New("imap: demande de suite inattendue")
		}
		sent = true
		if _, err := c.conn.Write(lit); err != nil {
			return err
		}
		_, err := c.conn.Write([]byte("\r\n"))
		return err
	})
}

// await lit les réponses jusqu'à celle étiquetée tag. onContinue (nil :
// une demande de suite est une erreur) répond à une demande de suite.
func (c *Client) await(tag string, onContinue func() error) ([]response, error) {
	var untagged []response
	for {
		r, err := c.readResponse()
		if err != nil {
			return nil, err
		}
		if r.tag == "+" {
			if onContinue == nil {
				return nil, errors.New("imap: demande de suite inattendue")
			}
			if err := onContinue(); err != nil {
				return nil, err
			}
			continue
		}
		if r.tag != tag {
			untagged = append(untagged, r)
			continue
		}
		if r.status != "OK" {
			return nil, fmt.Errorf("%s %s", r.status, r.text)
		}
		return untagged, nil
	}
}

// quote : une chaîne IMAP entre guillemets. Un retour à la ligne
// terminerait la commande et en injecterait une autre : refusé.
func quote(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("imap: retour à la ligne interdit dans un argument")
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`, nil
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	}
	return ""
}
