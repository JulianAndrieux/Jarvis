// Package notify : prévenir l'utilisateur quand un long travail est fini
// (réponse de l'assistant, document traité, ticket déployé, résumé
// planifié). Un flux d'événements par user, cloisonné par environnement,
// que la page sonde : aucun service de push, rien ne sort de la machine.
package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Category : ce que l'utilisateur active ou désactive.
type Category string

const (
	CatAssistant Category = "assistant"
	CatDocuments Category = "documents"
	CatTickets   Category = "tickets"
	CatSchedules Category = "schedules"
	CatSecurity  Category = "security"
)

// Categories, dans l'ordre d'affichage.
func Categories() []Category {
	return []Category{CatAssistant, CatDocuments, CatTickets, CatSchedules, CatSecurity}
}

// Label : le nom affiché d'une catégorie.
func (c Category) Label() string {
	switch c {
	case CatAssistant:
		return "Assistant"
	case CatDocuments:
		return "Documents"
	case CatTickets:
		return "Tickets"
	case CatSchedules:
		return "Résumés planifiés"
	case CatSecurity:
		return "Sécurité"
	}
	return string(c)
}

// Icon : le symbole d'une catégorie dans les listes.
func (c Category) Icon() string {
	switch c {
	case CatAssistant:
		return "💬"
	case CatDocuments:
		return "📄"
	case CatTickets:
		return "🎫"
	case CatSchedules:
		return "☀"
	case CatSecurity:
		return "🛡"
	}
	return "🔔"
}

// Kind : ce qui s'est passé.
type Kind string

const (
	KindAssistantReply Kind = "assistant_reply"
	KindDocumentDone   Kind = "document_done"
	KindDocumentFailed Kind = "document_failed"
	KindTicketDeployed Kind = "ticket_deployed"
	KindTicketFailed   Kind = "ticket_failed"
	KindTicketWaiting  Kind = "ticket_waiting"
	KindScheduleReady  Kind = "schedule_ready"
	KindScheduleFailed Kind = "schedule_failed"
	// KindSecurityCritical : l'agent sécurité a trouvé une faille critique
	// nouvelle (réservée au propriétaire).
	KindSecurityCritical Kind = "security_critical"
	// KindNetworkAlert : la surveillance du réseau Tailscale a vu du
	// nouveau (réservée au propriétaire).
	KindNetworkAlert Kind = "network_alert"
)

// Category : la catégorie d'un genre d'événement.
func (k Kind) Category() Category {
	switch k {
	case KindAssistantReply:
		return CatAssistant
	case KindDocumentDone, KindDocumentFailed:
		return CatDocuments
	case KindTicketDeployed, KindTicketFailed, KindTicketWaiting:
		return CatTickets
	case KindScheduleReady, KindScheduleFailed:
		return CatSchedules
	case KindSecurityCritical, KindNetworkAlert:
		return CatSecurity
	}
	return ""
}

// Event : une notification. User vide = tout l'environnement ; OwnerOnly :
// réservée au propriétaire de l'instance (tickets).
type Event struct {
	ID        string         `bson:"_id" json:"id"`
	Env       tenancy.EnvID  `bson:"env_id" json:"-"`
	User      tenancy.UserID `bson:"user_id" json:"-"`
	OwnerOnly bool           `bson:"owner_only,omitempty" json:"-"`
	Kind      Kind           `bson:"kind" json:"kind"`
	Title     string         `bson:"title" json:"title"`
	Body      string         `bson:"body,omitempty" json:"body,omitempty"`
	Link      string         `bson:"link,omitempty" json:"link,omitempty"`
	At        time.Time      `bson:"at" json:"at"`
}

// VisibleTo : la règle de visibilité, écrite une seule fois (la fake
// l'applique, le filtre Mongo la reproduit).
func (e Event) VisibleTo(sc tenancy.Scope) bool {
	if e.Env != sc.Env {
		return false
	}
	if e.User != "" {
		return sc.User != "" && e.User == sc.User
	}
	return !e.OwnerOnly || sc.IsOwner()
}

// Settings : réglages d'un user dans un environnement.
type Settings struct {
	Env       tenancy.EnvID  `bson:"env_id"`
	User      tenancy.UserID `bson:"user_id"`
	Disabled  []Category     `bson:"disabled"`
	SeenAt    time.Time      `bson:"seen_at"`
	UpdatedAt time.Time      `bson:"updated_at"`
}

// Enabled : une catégorie est active sauf si elle a été désactivée.
func (s Settings) Enabled(c Category) bool { return !slices.Contains(s.Disabled, c) }

// Store : événements et réglages, cloisonnés par la portée.
type Store interface {
	For(scope tenancy.Scope) Store
	Add(ctx context.Context, e Event) (Event, error)
	// Since : les événements visibles avec At >= since, du plus ancien au
	// plus récent, limit au plus (les plus anciens : le curseur avance).
	Since(ctx context.Context, since time.Time, limit int) ([]Event, error)
	// Recent : les plus récents d'abord.
	Recent(ctx context.Context, limit int) ([]Event, error)
	Settings(ctx context.Context) (Settings, bool, error)
	SetSettings(ctx context.Context, s Settings) error
}

const (
	DefaultLimit = 50
	MaxLimit     = 200
	MaxUnread    = 99
	MaxTitle     = 100
	MaxBody      = 200
	// Retention : durée de vie d'un événement (index TTL côté Mongo).
	Retention = 30 * 24 * time.Hour
)

// ErrUnknownCategory : réglage d'une catégorie qui n'existe pas.
var ErrUnknownCategory = errors.New("notify: catégorie inconnue")

func clampLimit(n int) int {
	if n <= 0 {
		return DefaultLimit
	}
	if n > MaxLimit {
		return MaxLimit
	}
	return n
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// prepare : complète un événement avant écriture.
func prepare(e Event, env tenancy.EnvID) Event {
	e.Env = env
	if e.ID == "" {
		e.ID = newID()
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC().Truncate(time.Millisecond)
	return e
}

func sortAsc(evs []Event) {
	sort.SliceStable(evs, func(i, j int) bool {
		if !evs[i].At.Equal(evs[j].At) {
			return evs[i].At.Before(evs[j].At)
		}
		return evs[i].ID < evs[j].ID
	})
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// safeLink : seuls les chemins locaux sont gardés (ni autre site, ni
// javascript:).
func safeLink(l string) string {
	if strings.HasPrefix(l, "/") && !strings.HasPrefix(l, "//") && !strings.HasPrefix(l, "/\\") {
		return l
	}
	return ""
}

// Feed : ce que rend un sondage.
type Feed struct {
	Now    time.Time
	Events []Event
	Unread int
}

// Service : publication et lecture des notifications.
type Service struct {
	Store        Store
	Now          func() time.Time
	Log          func(string, ...any)
	DefaultScope tenancy.Scope
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(f, a...)
	}
}

func (s *Service) scope(ctx context.Context) tenancy.Scope {
	if sc, ok := tenancy.FromContext(ctx); ok {
		return sc
	}
	return s.DefaultScope
}

func (s *Service) db(ctx context.Context) Store { return s.Store.For(s.scope(ctx)) }

// Publish écrit un événement dans un environnement, depuis le travail de
// fond. Jamais d'erreur rendue : une notification perdue ne doit pas faire
// échouer le travail qu'elle annonce.
func (s *Service) Publish(ctx context.Context, env tenancy.EnvID, e Event) {
	if s == nil || s.Store == nil {
		return
	}
	e.Title = truncate(e.Title, MaxTitle)
	e.Body = truncate(e.Body, MaxBody)
	e.Link = safeLink(e.Link)
	if e.At.IsZero() {
		e.At = s.now()
	}
	if _, err := s.Store.For(tenancy.System(env)).Add(ctx, e); err != nil {
		s.logf("notify: publier %s : %v", e.Kind, err)
	}
}

// Settings : réglages du user courant (tout activé par défaut).
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	st, _, err := s.db(ctx).Settings(ctx)
	return st, err
}

func filter(evs []Event, st Settings) []Event {
	out := evs[:0:0]
	for _, e := range evs {
		if st.Enabled(e.Kind.Category()) {
			out = append(out, e)
		}
	}
	return out
}

// Feed : les événements depuis since (zéro : aucun, seulement l'heure du
// serveur pour initialiser le curseur), et le nombre de non lus.
func (s *Service) Feed(ctx context.Context, since time.Time) (Feed, error) {
	f := Feed{Now: s.now(), Events: []Event{}}
	st, err := s.Settings(ctx)
	if err != nil {
		return f, err
	}
	if !since.IsZero() {
		evs, err := s.db(ctx).Since(ctx, since, DefaultLimit)
		if err != nil {
			return f, err
		}
		f.Events = filter(evs, st)
	}
	f.Unread, err = s.unread(ctx, st)
	return f, err
}

func (s *Service) unread(ctx context.Context, st Settings) (int, error) {
	evs, err := s.db(ctx).Since(ctx, st.SeenAt.Add(time.Millisecond), MaxLimit)
	if err != nil {
		return 0, err
	}
	n := len(filter(evs, st))
	if n > MaxUnread {
		n = MaxUnread
	}
	return n, nil
}

// Unread : nombre de notifications non lues (activées, après SeenAt).
func (s *Service) Unread(ctx context.Context) (int, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return 0, err
	}
	return s.unread(ctx, st)
}

// Recent : les dernières notifications activées, les plus récentes d'abord.
func (s *Service) Recent(ctx context.Context, limit int) ([]Event, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	evs, err := s.db(ctx).Recent(ctx, MaxLimit)
	if err != nil {
		return nil, err
	}
	evs = filter(evs, st)
	if limit > 0 && len(evs) > limit {
		evs = evs[:limit]
	}
	return evs, nil
}

// MarkSeen : tout ce qui est arrivé jusqu'ici est lu.
func (s *Service) MarkSeen(ctx context.Context) error {
	db := s.db(ctx)
	st, _, err := db.Settings(ctx)
	if err != nil {
		return err
	}
	st.SeenAt = s.now().UTC().Truncate(time.Millisecond)
	st.UpdatedAt = s.now()
	return db.SetSettings(ctx, st)
}

// SetEnabled active ou désactive une catégorie.
func (s *Service) SetEnabled(ctx context.Context, c Category, on bool) error {
	if !slices.Contains(Categories(), c) {
		return ErrUnknownCategory
	}
	db := s.db(ctx)
	st, _, err := db.Settings(ctx)
	if err != nil {
		return err
	}
	st.Disabled = slices.DeleteFunc(slices.Clone(st.Disabled), func(x Category) bool { return x == c })
	if !on {
		st.Disabled = append(st.Disabled, c)
	}
	st.UpdatedAt = s.now()
	return db.SetSettings(ctx, st)
}
