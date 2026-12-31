package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time               { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration)          { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }
func newClock() *clock                        { return &clock{t: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)} }
func scoped(sc tenancy.Scope) context.Context { return tenancy.WithScope(context.Background(), sc) }

func newService() (*Service, *clock, *[]string) {
	c := newClock()
	var logs []string
	s := &Service{Store: NewFakeStore(), Now: c.Now, DefaultScope: tenancy.LocalScope(),
		Log: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}
	return s, c, &logs
}

func TestService_PublishInSystemScope(t *testing.T) {
	s, c, _ := newService()
	s.Publish(context.Background(), "cabinet", Event{User: "marie", Kind: KindDocumentDone, Title: "ok", Link: "/documents/1"})
	f, err := s.Feed(scoped(userScope("cabinet", "marie")), c.Now().Add(-time.Minute))
	if err != nil || len(f.Events) != 1 || f.Events[0].Link != "/documents/1" || !f.Events[0].At.Equal(c.Now()) {
		t.Fatalf("Feed = %+v, %v", f, err)
	}
	if !f.Now.Equal(c.Now()) || f.Unread != 1 {
		t.Errorf("Now/Unread = %v/%d", f.Now, f.Unread)
	}
	if f, _ := s.Feed(scoped(userScope("local", "marie")), time.Time{}); len(f.Events) != 0 {
		t.Errorf("visible d'un autre environnement : %+v", f.Events)
	}
}

func TestService_PublishTruncatesAndRejectsLinks(t *testing.T) {
	s, c, _ := newService()
	long := strings.Repeat("é", 300)
	for _, link := range []string{"https://evil.test", "//evil.test", "javascript:alert(1)", "/ok"} {
		s.Publish(context.Background(), "e", Event{User: "u", Kind: KindAssistantReply, Title: long, Body: long, Link: link})
	}
	f, _ := s.Feed(scoped(userScope("e", "u")), c.Now().Add(-time.Minute))
	if len(f.Events) != 4 {
		t.Fatalf("événements = %d", len(f.Events))
	}
	ok := 0
	for _, e := range f.Events {
		if utf8.RuneCountInString(e.Title) != MaxTitle || !strings.HasSuffix(e.Title, "…") {
			t.Errorf("titre de %d runes", utf8.RuneCountInString(e.Title))
		}
		if utf8.RuneCountInString(e.Body) != MaxBody {
			t.Errorf("corps de %d runes", utf8.RuneCountInString(e.Body))
		}
		switch e.Link {
		case "/ok":
			ok++
		case "":
		default:
			t.Errorf("lien %q gardé", e.Link)
		}
	}
	if ok != 1 {
		t.Errorf("lien local perdu (%d gardés)", ok)
	}
}

type brokenStore struct{ Store }

func (b brokenStore) For(sc tenancy.Scope) Store { return brokenStore{b.Store.For(sc)} }
func (b brokenStore) Add(context.Context, Event) (Event, error) {
	return Event{}, errors.New("panne")
}

func TestService_PublishErrorIsLoggedNotReturned(t *testing.T) {
	s, _, logs := newService()
	s.Store = brokenStore{s.Store}
	s.Publish(context.Background(), "e", Event{Kind: KindDocumentDone, Title: "x"})
	if len(*logs) != 1 || !strings.Contains((*logs)[0], "panne") {
		t.Errorf("journal = %v", *logs)
	}
}

func TestService_FeedFiltersDisabledAndCountsUnread(t *testing.T) {
	s, c, _ := newService()
	ctx := scoped(userScope("e", "u"))
	s.Publish(ctx, "e", Event{User: "u", Kind: KindDocumentDone, Title: "doc"})
	s.Publish(ctx, "e", Event{User: "u", Kind: KindAssistantReply, Title: "rep"})
	if n, _ := s.Unread(ctx); n != 2 {
		t.Errorf("Unread = %d", n)
	}
	if err := s.SetEnabled(ctx, CatDocuments, false); err != nil {
		t.Fatal(err)
	}
	f, _ := s.Feed(ctx, c.Now().Add(-time.Hour))
	if len(f.Events) != 1 || f.Events[0].Title != "rep" || f.Unread != 1 {
		t.Errorf("Feed = %+v", f)
	}
	if r, _ := s.Recent(ctx, 10); len(r) != 1 {
		t.Errorf("Recent = %+v", r)
	}
	c.Add(time.Minute)
	if err := s.MarkSeen(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Unread(ctx); n != 0 {
		t.Errorf("Unread après MarkSeen = %d", n)
	}
	st, _ := s.Settings(ctx)
	if st.Enabled(CatDocuments) {
		t.Error("MarkSeen a effacé le réglage")
	}
	c.Add(time.Minute)
	s.Publish(ctx, "e", Event{User: "u", Kind: KindAssistantReply, Title: "rep2"})
	if n, _ := s.Unread(ctx); n != 1 {
		t.Errorf("Unread après une nouvelle = %d", n)
	}
	if err := s.SetEnabled(ctx, CatDocuments, true); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Settings(ctx)
	if !st.Enabled(CatDocuments) || st.SeenAt.IsZero() {
		t.Errorf("réglages = %+v (SetEnabled ne doit pas effacer SeenAt)", st)
	}
}

func TestService_UnreadCapped(t *testing.T) {
	s, _, _ := newService()
	ctx := scoped(userScope("e", "u"))
	for i := 0; i < MaxUnread+5; i++ {
		s.Publish(ctx, "e", Event{User: "u", Kind: KindAssistantReply, Title: "x"})
	}
	if n, _ := s.Unread(ctx); n != MaxUnread {
		t.Errorf("Unread = %d, veut %d", n, MaxUnread)
	}
}

func TestService_SettingsDefaultsAndUnknownCategory(t *testing.T) {
	s, _, _ := newService()
	ctx := scoped(userScope("e", "u"))
	st, err := s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range Categories() {
		if !st.Enabled(c) {
			t.Errorf("%s désactivée par défaut", c)
		}
	}
	if err := s.SetEnabled(ctx, "inconnue", false); !errors.Is(err, ErrUnknownCategory) {
		t.Errorf("err = %v", err)
	}
}

func TestService_DefaultScopeWithoutContext(t *testing.T) {
	s, c, _ := newService()
	s.Publish(context.Background(), tenancy.Local, Event{User: tenancy.LocalUser, Kind: KindAssistantReply, Title: "x"})
	f, err := s.Feed(context.Background(), c.Now().Add(-time.Minute))
	if err != nil || len(f.Events) != 1 {
		t.Errorf("Feed sans portée = %+v, %v", f, err)
	}
}

// Agent sécurité : sa catégorie, en dernier, réglable comme les autres.
func TestSecurityCategory(t *testing.T) {
	if KindSecurityCritical.Category() != CatSecurity {
		t.Errorf("catégorie = %s", KindSecurityCritical.Category())
	}
	cats := Categories()
	if cats[len(cats)-1] != CatSecurity {
		t.Errorf("Categories() = %v, veut Sécurité en dernier", cats)
	}
	if CatSecurity.Label() != "Sécurité" || CatSecurity.Icon() != "🛡" {
		t.Errorf("libellé = %q, icône = %q", CatSecurity.Label(), CatSecurity.Icon())
	}
	s, c, _ := newService()
	ctx := scoped(userScope("e", "u"))
	s.Publish(ctx, "e", Event{User: "u", Kind: KindSecurityCritical, Title: "faille"})
	if f, _ := s.Feed(ctx, c.Now().Add(-time.Hour)); len(f.Events) != 1 {
		t.Fatalf("Feed = %+v", f)
	}
	if err := s.SetEnabled(ctx, CatSecurity, false); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.Feed(ctx, c.Now().Add(-time.Hour)); len(f.Events) != 0 {
		t.Errorf("Feed après désactivation = %+v", f)
	}
}

func TestKindCategories(t *testing.T) {
	for k, c := range map[Kind]Category{
		KindAssistantReply: CatAssistant, KindDocumentDone: CatDocuments, KindDocumentFailed: CatDocuments,
		KindTicketDeployed: CatTickets, KindTicketFailed: CatTickets, KindTicketWaiting: CatTickets,
		KindScheduleReady: CatSchedules, KindScheduleFailed: CatSchedules,
	} {
		if k.Category() != c {
			t.Errorf("%s → %s, veut %s", k, k.Category(), c)
		}
	}
	for _, c := range Categories() {
		if c.Label() == "" || c.Label() == string(c) {
			t.Errorf("libellé de %s = %q", c, c.Label())
		}
	}
}
