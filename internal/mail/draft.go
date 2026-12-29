package mail

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/imap"
)

// DraftSession : la connexion qui dépose un brouillon (*imap.Client en
// production) — distincte de Session, la relève, qui reste en lecture
// seule. C'est la seule écriture de Jarvis dans la boîte ; il n'envoie
// jamais rien (pas de SMTP).
type DraftSession interface {
	List(ref, pattern string) ([]imap.ListEntry, error)
	Append(mailbox string, flags []string, date time.Time, msg []byte) error
	Logout() error
}

// ConnectDrafts : une nouvelle connexion TLS authentifiée, à part de
// celle de la relève (production).
func ConnectDrafts(ctx context.Context, cfg Config) (DraftSession, error) {
	c, err := imap.Dial(ctx, cfg.Host, true)
	if err != nil {
		return nil, err
	}
	if err := c.Login(cfg.User, cfg.Password); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// FindDrafts : le dossier qui porte l'attribut \Drafts (RFC 6154), tel
// que rendu par le serveur. Aucun : false — Jarvis ne devine jamais un nom.
func FindDrafts(entries []imap.ListEntry) (string, bool) {
	for _, e := range entries {
		if e.Has(`\Drafts`) {
			return e.Name, true
		}
	}
	return "", false
}

// draftTimeout : le dépôt d'un brouillon, au plus.
const draftTimeout = 30 * time.Second

// PrepareReply prépare la réponse text à l'email id, la dépose dans le
// dossier Brouillons de la boîte (flag \Draft) et la garde sur l'email.
// meta porte Instruction, By et Ref. Rien n'est jamais envoyé.
//
// Un refus (email inconnu, boîte non configurée, expéditeur automatique,
// texte vide, en-tête piégé) n'enregistre rien. Un échec du dépôt garde le
// brouillon dans Jarvis (Error) et rend l'erreur : le texte n'est jamais
// perdu.
func (s *Service) PrepareReply(ctx context.Context, id, text string, meta Draft) (Draft, error) {
	m, ok, err := s.DB(ctx).Get(ctx, id)
	if err != nil {
		return Draft{}, err
	}
	if !ok {
		return Draft{}, fmt.Errorf("mail: email %s introuvable", id)
	}
	cfg, configured, err := s.Config()
	if err != nil {
		return Draft{}, err
	}
	if !configured {
		return Draft{}, errors.New("mail: boîte non configurée : pas de brouillon possible")
	}
	if s.ConnectDrafts == nil {
		return Draft{}, errors.New("mail: brouillons indisponibles")
	}
	now := s.now()
	from := Address{Email: cfg.User}
	msgID, err := newMessageID(cfg.User)
	if err != nil {
		return Draft{}, err
	}
	out, err := BuildReply(m, from, text, now, msgID)
	if err != nil {
		return Draft{}, err
	}
	raw, err := Compose(out)
	if err != nil {
		return Draft{}, err
	}
	draftID, err := randomHex(8)
	if err != nil {
		return Draft{}, err
	}

	box, appendErr := s.appendDraft(ctx, cfg, raw, now)
	d := meta
	// Text : la réponse seule (la citation est dans le message déposé).
	d.ID, d.Text, d.To, d.Subject, d.MessageID = draftID, strings.TrimSpace(text), out.To, out.Subject, msgID
	d.Mailbox, d.InMailbox, d.Error, d.CreatedAt = box, appendErr == nil, "", now
	if appendErr != nil {
		d.Error = appendErr.Error()
	}
	if err := s.DB(ctx).AddDraft(ctx, m.ID, d); err != nil {
		return d, errors.Join(appendErr, fmt.Errorf("mail: brouillon non gardé dans Jarvis : %w", err))
	}
	if appendErr != nil {
		s.logf("mail: brouillon de réponse à %s gardé dans Jarvis, pas déposé : %v", m.ID, appendErr)
	} else {
		s.logf("mail: brouillon de réponse à %s déposé dans %s", m.ID, box)
	}
	return d, appendErr
}

// appendDraft : connexion à part, LIST, APPEND dans le dossier \Drafts,
// LOGOUT. Rend le dossier (s'il a été trouvé).
func (s *Service) appendDraft(ctx context.Context, cfg Config, raw []byte, now time.Time) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, draftTimeout)
	defer cancel()
	sess, err := s.ConnectDrafts(tctx, cfg)
	if err != nil {
		return "", err
	}
	defer sess.Logout()
	entries, err := sess.List("", "*")
	if err != nil {
		return "", err
	}
	box, ok := FindDrafts(entries)
	if !ok {
		return "", errors.New("mail: dossier Brouillons introuvable (aucune boîte \\Drafts sur le serveur)")
	}
	return box, sess.Append(box, []string{`\Draft`}, now, raw)
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
