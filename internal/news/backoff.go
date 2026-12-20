package news

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Recul d'un flux qui refuse (429 ou 403) : un site qui refuse les robots
// doit être respecté — on ne déguise pas le client, on espace les essais.
// Vu en réel : CoinDesk (Vercel) répondait 429 à chaque passage, 71 fois
// le 20/12/2026, et chaque refus écrivait une ligne de journal.
const (
	FeedBackoffBase = 10 * time.Minute // premier délai, doublé à chaque refus consécutif
	FeedBackoffMax  = 6 * time.Hour    // plafond, Retry-After compris
)

// RefusedError : un flux a refusé ; il ne sera pas redemandé avant Until.
type RefusedError struct {
	Status int
	Until  time.Time
	next   string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("HTTP %d, prochain essai à %s", e.Status, e.next)
}

// FeedBackoff : un flux en recul, pour l'interface.
type FeedBackoff struct {
	Name, URL        string
	Status, Failures int
	Until            time.Time
}

// feedBackoff : l'état en mémoire d'un flux (un redémarrage repart de zéro).
type feedBackoff struct {
	status, failures int
	until            time.Time
}

// httpStatusError : un refus vu par fetch, avec son Retry-After.
type httpStatusError struct {
	Status     int
	RetryAfter time.Duration
}

func (e *httpStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Status) }

func isRefusal(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusForbidden
}

// parseRetryAfter : l'en-tête Retry-After, en secondes ou en date HTTP ;
// 0 s'il est absent, illisible ou déjà passé.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil {
		if n < 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// backoffDelay : le délai du n-ième refus consécutif (n ≥ 1), Retry-After
// s'il est plus long, toujours dans la limite du plafond.
func backoffDelay(failures int, retryAfter time.Duration) time.Duration {
	d := FeedBackoffMax
	if failures-1 < 6 { // borné avant de décaler : pas de dépassement
		if x := FeedBackoffBase << (failures - 1); x < FeedBackoffMax {
			d = x
		}
	}
	if retryAfter > d {
		d = min(retryAfter, FeedBackoffMax)
	}
	return d
}

func (r *RSS) waiting(f Feed, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := r.backoff[f.URL]
	return b != nil && now.Before(b.until)
}

func (r *RSS) succeeded(f Feed) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.backoff, f.URL)
}

func (r *RSS) refused(f Feed, st *httpStatusError, now time.Time) *RefusedError {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.backoff == nil {
		r.backoff = map[string]*feedBackoff{}
	}
	b := r.backoff[f.URL]
	if b == nil {
		b = &feedBackoff{}
		r.backoff[f.URL] = b
	}
	b.failures++
	b.status = st.Status
	b.until = now.Add(backoffDelay(b.failures, st.RetryAfter))
	// Heure seule si la reprise tombe le même jour, sinon avec la date
	// (fréquent au plafond de 6 h).
	layout := "02/01 15:04"
	y1, m1, d1 := b.until.Local().Date()
	if y2, m2, d2 := now.Local().Date(); y1 == y2 && m1 == m2 && d1 == d2 {
		layout = "15:04"
	}
	return &RefusedError{Status: b.status, Until: b.until, next: b.until.Local().Format(layout)}
}

// Backoffs : les flux actuellement en recul, reprise la plus proche
// d'abord. Un recul expiré n'est plus montré.
func (r *RSS) Backoffs() []FeedBackoff {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []FeedBackoff
	for _, f := range r.Feeds {
		if b := r.backoff[f.URL]; b != nil && now.Before(b.until) {
			out = append(out, FeedBackoff{Name: f.Name, URL: f.URL, Status: b.status, Failures: b.failures, Until: b.until})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Until.Equal(out[j].Until) {
			return out[i].Until.Before(out[j].Until)
		}
		return out[i].Name < out[j].Name
	})
	return out
}
