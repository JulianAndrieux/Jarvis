package news

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// backoffServer : un serveur dont le comportement est réglable par chemin,
// qui compte les appels et note l'User-Agent reçu.
type backoffServer struct {
	t   *testing.T
	srv *httptest.Server

	mu     sync.Mutex
	status map[string]int    // 0 ou 200 : la fixture fed.xml
	retry  map[string]string // en-tête Retry-After
	calls  map[string]int
	agents []string
}

func newBackoffServer(t *testing.T) *backoffServer {
	t.Helper()
	b := &backoffServer{t: t, status: map[string]int{}, retry: map[string]string{}, calls: map[string]int{}}
	feed := fixture(t, "fed.xml")
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		b.calls[r.URL.Path]++
		b.agents = append(b.agents, r.Header.Get("User-Agent"))
		st, ra := b.status[r.URL.Path], b.retry[r.URL.Path]
		b.mu.Unlock()
		if ra != "" {
			w.Header().Set("Retry-After", ra)
		}
		if st != 0 && st != http.StatusOK {
			w.WriteHeader(st)
			return
		}
		w.Write(feed)
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *backoffServer) set(path string, status int, retry string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.status[path], b.retry[path] = status, retry
}

func (b *backoffServer) count(path string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[path]
}

var backoffNow = time.Date(2026, 12, 20, 20, 0, 0, 0, time.UTC)

// clock : une horloge réglable, partagée par le test et le RSS.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func newBackoffRSS(b *backoffServer, paths ...string) (*RSS, *clock) {
	clk := &clock{t: backoffNow}
	r := &RSS{HTTP: b.srv.Client(), Now: clk.now}
	for _, p := range paths {
		name := map[string]string{"/coindesk": "CoinDesk", "/fed": "Fed"}[p]
		r.Feeds = append(r.Feeds, Feed{Name: name, URL: b.srv.URL + p})
	}
	return r, clk
}

func refused(t *testing.T, errs []error) *RefusedError {
	t.Helper()
	if len(errs) != 1 {
		t.Fatalf("erreurs = %v, veut une seule", errs)
	}
	var re *RefusedError
	if !errors.As(errs[0], &re) {
		t.Fatalf("erreur %v : veut un *RefusedError", errs[0])
	}
	return re
}

func TestRSS_Backoff_SkipsRefusedFeedUntilDelay(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusTooManyRequests, "")
	r, clk := newBackoffRSS(b, "/coindesk")
	ctx := context.Background()

	_, errs := r.FetchAll(ctx)
	re := refused(t, errs)
	msg := errs[0].Error()
	for _, want := range []string{"CoinDesk", "HTTP 429", "prochain essai à", backoffNow.Add(10 * time.Minute).Local().Format("15:04")} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q : manque %q", msg, want)
		}
	}
	if re.Status != 429 || !re.Until.Equal(backoffNow.Add(10*time.Minute)) {
		t.Errorf("refus = %+v", re)
	}

	clk.set(backoffNow.Add(10*time.Minute - time.Second))
	if _, errs := r.FetchAll(ctx); len(errs) != 0 {
		t.Errorf("pendant le recul : erreurs %v, veut aucune", errs)
	}
	if n := b.count("/coindesk"); n != 1 {
		t.Errorf("appels pendant le recul = %d, veut 1", n)
	}

	clk.set(backoffNow.Add(10 * time.Minute))
	r.FetchAll(ctx)
	if n := b.count("/coindesk"); n != 2 {
		t.Errorf("appels après le délai = %d, veut 2", n)
	}
}

func TestRSS_Backoff_DoublesUpToCap(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusTooManyRequests, "")
	r, clk := newBackoffRSS(b, "/coindesk")
	want := []time.Duration{10, 20, 40, 80, 160, 320, 360, 360, 360, 360}
	now := backoffNow
	for i, w := range want {
		clk.set(now)
		_, errs := r.FetchAll(context.Background())
		re := refused(t, errs)
		if got := re.Until.Sub(now); got != w*time.Minute {
			t.Errorf("refus %d : délai %v, veut %v", i+1, got, w*time.Minute)
		}
		now = re.Until
	}
	if n := b.count("/coindesk"); n != len(want) {
		t.Errorf("appels = %d, veut %d", n, len(want))
	}
}

func TestRSS_Backoff_403AlsoBacksOff(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusForbidden, "")
	r, _ := newBackoffRSS(b, "/coindesk")
	_, errs := r.FetchAll(context.Background())
	re := refused(t, errs)
	if re.Status != 403 || !re.Until.Equal(backoffNow.Add(10*time.Minute)) {
		t.Errorf("refus = %+v", re)
	}
	r.FetchAll(context.Background())
	if n := b.count("/coindesk"); n != 1 {
		t.Errorf("appels = %d, veut 1", n)
	}
}

func TestRSS_Backoff_OtherErrorsDoNotBackOff(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusInternalServerError, "")
	r, _ := newBackoffRSS(b, "/coindesk")
	for i := 0; i < 3; i++ {
		_, errs := r.FetchAll(context.Background())
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "HTTP 500") {
			t.Fatalf("passage %d : erreurs %v", i, errs)
		}
		var re *RefusedError
		if errors.As(errs[0], &re) {
			t.Errorf("un 500 ne doit pas mettre le flux en recul")
		}
	}
	if n := b.count("/coindesk"); n != 3 {
		t.Errorf("appels = %d, veut 3", n)
	}
	if len(r.Backoffs()) != 0 {
		t.Errorf("Backoffs = %v", r.Backoffs())
	}
}

func TestRSS_Backoff_RetryAfterSeconds(t *testing.T) {
	for _, c := range []struct {
		header string
		want   time.Duration
	}{
		{"3600", time.Hour},
		{"60", 10 * time.Minute}, // plus court : le délai calculé l'emporte
		{"86400", 6 * time.Hour}, // au-delà du plafond
	} {
		b := newBackoffServer(t)
		b.set("/coindesk", http.StatusTooManyRequests, c.header)
		r, _ := newBackoffRSS(b, "/coindesk")
		_, errs := r.FetchAll(context.Background())
		if got := refused(t, errs).Until.Sub(backoffNow); got != c.want {
			t.Errorf("Retry-After %s : délai %v, veut %v", c.header, got, c.want)
		}
	}
}

func TestRSS_Backoff_RetryAfterHTTPDate(t *testing.T) {
	for _, c := range []struct {
		header string
		want   time.Duration
	}{
		{backoffNow.Add(2 * time.Hour).Format(http.TimeFormat), 2 * time.Hour},
		{backoffNow.Add(-time.Hour).Format(http.TimeFormat), 10 * time.Minute},
		{"bientôt", 10 * time.Minute},
	} {
		b := newBackoffServer(t)
		b.set("/coindesk", http.StatusTooManyRequests, c.header)
		r, _ := newBackoffRSS(b, "/coindesk")
		_, errs := r.FetchAll(context.Background())
		if got := refused(t, errs).Until.Sub(backoffNow); got != c.want {
			t.Errorf("Retry-After %q : délai %v, veut %v", c.header, got, c.want)
		}
	}
}

func TestRSS_Backoff_SuccessResets(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusTooManyRequests, "")
	r, clk := newBackoffRSS(b, "/coindesk")
	ctx := context.Background()
	_, errs := r.FetchAll(ctx)
	first := refused(t, errs)
	clk.set(first.Until)
	_, errs = r.FetchAll(ctx)
	second := refused(t, errs)
	if second.Until.Sub(first.Until) != 20*time.Minute {
		t.Fatalf("second recul = %v", second.Until.Sub(first.Until))
	}

	clk.set(second.Until)
	b.set("/coindesk", http.StatusOK, "")
	arts, errs := r.FetchAll(ctx)
	if len(errs) != 0 || len(arts) == 0 {
		t.Fatalf("après le recul : %d articles, erreurs %v", len(arts), errs)
	}
	if len(r.Backoffs()) != 0 {
		t.Errorf("Backoffs après un succès = %v", r.Backoffs())
	}

	b.set("/coindesk", http.StatusTooManyRequests, "")
	_, errs = r.FetchAll(ctx)
	if got := refused(t, errs).Until.Sub(second.Until); got != 10*time.Minute {
		t.Errorf("après remise à zéro : délai %v, veut 10 min", got)
	}
}

func TestRSS_Backoff_HealthyFeedNotSlowed(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusTooManyRequests, "")
	r, _ := newBackoffRSS(b, "/fed", "/coindesk")
	total := 0
	for i := 0; i < 5; i++ {
		arts, errs := r.FetchAll(context.Background())
		total += len(errs)
		if len(arts) != 3 {
			t.Errorf("passage %d : %d articles, veut 3 (fed.xml)", i, len(arts))
		}
	}
	if b.count("/fed") != 5 || b.count("/coindesk") != 1 {
		t.Errorf("appels : fed %d (veut 5), coindesk %d (veut 1)", b.count("/fed"), b.count("/coindesk"))
	}
	if total != 1 {
		t.Errorf("erreurs au total = %d, veut 1", total)
	}
}

func TestRSS_Backoffs_ReportsActiveOnly(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusTooManyRequests, "")
	r, clk := newBackoffRSS(b, "/fed", "/coindesk")
	r.FetchAll(context.Background())
	got := r.Backoffs()
	want := FeedBackoff{Name: "CoinDesk", URL: b.srv.URL + "/coindesk", Status: 429, Failures: 1, Until: backoffNow.Add(10 * time.Minute)}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Backoffs = %+v, veut [%+v]", got, want)
	}
	clk.set(backoffNow.Add(10 * time.Minute))
	if got := r.Backoffs(); len(got) != 0 {
		t.Errorf("recul expiré encore montré : %+v", got)
	}
}

func TestRSS_UserAgentUnchanged(t *testing.T) {
	b := newBackoffServer(t)
	b.set("/coindesk", http.StatusTooManyRequests, "")
	r, clk := newBackoffRSS(b, "/coindesk")
	r.FetchAll(context.Background())
	clk.set(backoffNow.Add(time.Hour))
	r.FetchAll(context.Background())
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.agents) != 2 {
		t.Fatalf("appels = %d", len(b.agents))
	}
	for _, ua := range b.agents {
		if ua != "Jarvis-news/1.0" {
			t.Errorf("User-Agent = %q, veut Jarvis-news/1.0", ua)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	for _, c := range []struct {
		in   string
		want time.Duration
	}{
		{"120", 120 * time.Second},
		{" 7 ", 7 * time.Second},
		{"-5", 0},
		{"", 0},
		{"abc", 0},
		{backoffNow.Add(90 * time.Minute).Format(http.TimeFormat), 90 * time.Minute},
		{backoffNow.Add(-time.Minute).Format(http.TimeFormat), 0},
	} {
		if got := parseRetryAfter(c.in, backoffNow); got != c.want {
			t.Errorf("parseRetryAfter(%q) = %v, veut %v", c.in, got, c.want)
		}
	}
}
