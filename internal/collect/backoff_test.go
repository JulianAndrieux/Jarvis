package collect

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/news"
)

type fakeBackoffFeeds struct {
	fakeFeeds
	backoffs []news.FeedBackoff
}

func (f *fakeBackoffFeeds) Backoffs() []news.FeedBackoff { return f.backoffs }

func TestCollector_Status_ReportsFeedBackoffs(t *testing.T) {
	c, _, _ := newCollector(t)
	ctx := context.Background()
	c.Feeds = &fakeFeeds{}
	c.CollectFeeds(ctx)
	if got := c.Status().FeedBackoffs; len(got) != 0 {
		t.Errorf("sans recul déclaré : %+v", got)
	}

	b := news.FeedBackoff{Name: "CoinDesk", URL: "https://x.example/rss", Status: 429, Failures: 2, Until: collectNow.Add(20 * time.Minute)}
	fb := &fakeBackoffFeeds{backoffs: []news.FeedBackoff{b}}
	c.Feeds = fb
	c.CollectFeeds(ctx)
	got := c.Status().FeedBackoffs
	if len(got) != 1 || got[0] != b {
		t.Fatalf("FeedBackoffs = %+v", got)
	}
	got[0].Name = "modifié"
	if c.Status().FeedBackoffs[0].Name != "CoinDesk" {
		t.Error("Status doit rendre une copie")
	}
}

const miniFeed = `<?xml version="1.0"?><rss version="2.0"><channel><title>Fed</title>
<item><title>Federal Reserve statement</title><link>https://fed.example/a</link><pubDate>Tue, 03 Nov 2026 10:00:00 +0000</pubDate></item>
</channel></rss>`

func TestCollector_CollectFeeds_RefusedFeedLoggedOnce(t *testing.T) {
	var fedCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fed":
			fedCalls.Add(1)
			fmt.Fprint(w, miniFeed)
		default:
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	c, _, _ := newCollector(t)
	var (
		mu  sync.Mutex
		now = collectNow
	)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	c.Now = clock
	var lines []string
	c.Log = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	c.Feeds = &news.RSS{HTTP: srv.Client(), Now: clock,
		Feeds: []news.Feed{{Name: "Fed", URL: srv.URL + "/fed"}, {Name: "CoinDesk", URL: srv.URL + "/coindesk"}}}

	ctx := context.Background()
	for i := 0; i < 3; i++ {
		mu.Lock()
		now = collectNow.Add(time.Duration(2*i) * time.Minute)
		mu.Unlock()
		c.CollectFeeds(ctx)
	}

	var coindesk []string
	for _, l := range lines {
		if strings.Contains(l, "CoinDesk") {
			coindesk = append(coindesk, l)
		}
	}
	if len(coindesk) != 1 || !strings.Contains(coindesk[0], "HTTP 429, prochain essai à") {
		t.Errorf("journal CoinDesk = %q, veut une seule ligne avec la reprise", coindesk)
	}
	st := c.Status()
	n := 0
	for _, e := range st.Errors {
		if strings.Contains(e.Message, "CoinDesk") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("erreurs CoinDesk dans l'état = %d, veut 1 (%+v)", n, st.Errors)
	}
	if fedCalls.Load() != 3 {
		t.Errorf("Fed relevé %d fois, veut 3", fedCalls.Load())
	}
	if len(st.FeedBackoffs) != 1 || st.FeedBackoffs[0].Name != "CoinDesk" {
		t.Errorf("FeedBackoffs = %+v", st.FeedBackoffs)
	}
}
