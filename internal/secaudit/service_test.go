package secaudit

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// fakeTickets imite tickets.Manager.Seed : un ticket par clé, tous statuts
// confondus.
type fakeTickets struct {
	mu      sync.Mutex
	all     []tickets.Ticket
	seeded  []tickets.Proposal
	seedErr error
	listErr error
}

func (f *fakeTickets) Seed(ctx context.Context, props []tickets.Proposal) (tickets.SeedResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res tickets.SeedResult
	if f.seedErr != nil {
		return res, f.seedErr
	}
	for _, p := range props {
		exists := false
		for _, t := range f.all {
			if strings.HasPrefix(t.Title, p.Key+" —") {
				exists = true
			}
		}
		if exists {
			res.Skipped = append(res.Skipped, p.Key)
			continue
		}
		id := fmt.Sprintf("t%d", len(f.all)+1)
		f.all = append(f.all, tickets.Ticket{ID: id, Title: p.Title, Status: tickets.Analyzing})
		f.seeded = append(f.seeded, p)
		res.Created = append(res.Created, id)
	}
	return res, nil
}

func (f *fakeTickets) List(ctx context.Context, status tickets.Status) ([]tickets.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tickets.Ticket(nil), f.all...), f.listErr
}

type notified struct {
	f  Finding
	id string
}

type fixture struct {
	svc      *Service
	auditor  *FakeAuditor
	tk       *fakeTickets
	head     string
	changed  []string
	from     []string
	paused   bool
	now      time.Time
	notified []notified
}

func newFixture(t *testing.T) *fixture {
	fx := &fixture{auditor: &FakeAuditor{}, tk: &fakeTickets{}, head: "aaaaaaa1", now: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}
	fx.svc = &Service{
		Auditor: fx.auditor,
		Tickets: fx.tk,
		Head:    func(context.Context) (string, error) { return fx.head, nil },
		Changed: func(_ context.Context, from string) ([]string, error) {
			fx.from = append(fx.from, from)
			return fx.changed, nil
		},
		Paused:    func() bool { return fx.paused },
		Notify:    func(f Finding, id string) { fx.notified = append(fx.notified, notified{f, id}) },
		StatePath: filepath.Join(t.TempDir(), "state.json"),
		Now:       func() time.Time { return fx.now },
	}
	return fx
}

func finding(id string, sev Severity) Finding {
	return Finding{ID: id, Title: "faille " + id, Severity: sev, File: "cmd/x.go", Line: 4, Description: "d", Fix: "f"}
}

func TestPass_FirstRunAuditsFullRepo(t *testing.T) {
	fx := newFixture(t)
	fx.auditor.Reports = []Report{{Summary: "rien", CostUSD: 0.5}}
	res, err := fx.svc.Pass(context.Background())
	if err != nil || res.Skipped != "" || !res.Full {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if c := fx.auditor.Calls[0]; !c.Full || len(c.Changed) != 0 || c.Commit != "aaaaaaa1" {
		t.Errorf("request = %+v", c)
	}
	st, _ := LoadState(fx.svc.StatePath)
	if st.LastCommit != "aaaaaaa1" || !st.LastAudit.Equal(fx.now) || !st.LastFull.Equal(fx.now) || st.CostUSD != 0.5 || st.Summary != "rien" {
		t.Errorf("state = %+v", st)
	}
}

func TestPass_SkipsWhenMainUnchanged(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Pass(context.Background())
	fx.now = fx.now.Add(time.Hour)
	res, err := fx.svc.Pass(context.Background())
	if err != nil || res.Skipped != "main inchangé" || fx.auditor.CallCount() != 1 {
		t.Errorf("res = %+v, %v, calls %d", res, err, fx.auditor.CallCount())
	}
}

func TestPass_AuditsChangedFilesWhenMainMoved(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Pass(context.Background())
	fx.now = fx.now.Add(time.Hour)
	fx.head, fx.changed = "bbbbbbb2", []string{"a.go", "b.go"}
	res, err := fx.svc.Pass(context.Background())
	if err != nil || res.Full {
		t.Fatalf("res = %+v, %v", res, err)
	}
	c := fx.auditor.Calls[1]
	if c.Full || !reflect.DeepEqual(c.Changed, []string{"a.go", "b.go"}) || c.Commit != "bbbbbbb2" {
		t.Errorf("request = %+v", c)
	}
	if !reflect.DeepEqual(fx.from, []string{"aaaaaaa1"}) {
		t.Errorf("Changed from %v", fx.from)
	}
	st := fx.svc.State()
	if st.LastCommit != "bbbbbbb2" || !st.LastFull.Equal(fx.now.Add(-time.Hour)) {
		t.Errorf("state = %+v", st)
	}
}

func TestPass_NoChangedFilesAdvancesWithoutAudit(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Pass(context.Background())
	fx.head = "bbbbbbb2"
	res, _ := fx.svc.Pass(context.Background())
	if res.Skipped == "" || fx.auditor.CallCount() != 1 || fx.svc.State().LastCommit != "bbbbbbb2" {
		t.Errorf("res = %+v", res)
	}
}

func TestPass_FullAuditAfterMaxAge(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Pass(context.Background())
	fx.now = fx.now.Add(25 * time.Hour)
	res, err := fx.svc.Pass(context.Background())
	if err != nil || !res.Full || fx.auditor.CallCount() != 2 || !fx.auditor.Calls[1].Full {
		t.Errorf("res = %+v, %v", res, err)
	}
}

// Main qui change toutes les heures n'empêche pas l'audit complet quotidien.
func TestPass_FullAuditDailyEvenWhenMainMovesHourly(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Pass(context.Background())
	fx.changed = []string{"a.go"}
	for i := 1; i <= 24; i++ {
		fx.now = fx.now.Add(time.Hour)
		fx.head = fmt.Sprintf("c%07d", i)
		fx.svc.Pass(context.Background())
	}
	if last := fx.auditor.Calls[len(fx.auditor.Calls)-1]; !last.Full {
		t.Errorf("24 h après : %+v, veut un audit complet", last)
	}
}

func TestPass_SkipsWhileClaudePaused(t *testing.T) {
	fx := newFixture(t)
	fx.paused = true
	res, err := fx.svc.Pass(context.Background())
	if err != nil || res.Skipped == "" || fx.auditor.CallCount() != 0 {
		t.Errorf("res = %+v, %v", res, err)
	}
	if st := fx.svc.State(); !st.LastTry.IsZero() {
		t.Errorf("state = %+v", st)
	}
}

func TestPass_CreatesTicketsBySeverity(t *testing.T) {
	fx := newFixture(t)
	fx.auditor.Reports = []Report{{Findings: []Finding{finding("d-basse", SevLow), finding("c-moyenne", SevMedium), finding("b-haute", SevHigh), finding("a-critique", SevCritical)}}}
	res, err := fx.svc.Pass(context.Background())
	if err != nil || len(res.Created) != 3 {
		t.Fatalf("res = %+v, %v", res, err)
	}
	var titles []string
	for _, p := range fx.tk.seeded {
		titles = append(titles, p.Title)
		if p.Origin != Origin || p.Need == "" {
			t.Errorf("proposal = %+v", p)
		}
	}
	want := []string{"Sécu a-critique — faille a-critique [critique]", "Sécu b-haute — faille b-haute [haute]", "Sécu c-moyenne — faille c-moyenne [moyenne]"}
	if !reflect.DeepEqual(titles, want) {
		t.Errorf("titles = %v", titles)
	}
	if st := fx.svc.State(); !reflect.DeepEqual(st.Created, res.Created) || len(st.Findings) != 4 {
		t.Errorf("state = %+v", st)
	}
}

func TestPass_MaxTicketsPerPass(t *testing.T) {
	fx := newFixture(t)
	fx.svc.MaxTickets = 3
	var fs []Finding
	for i := 0; i < 5; i++ {
		fs = append(fs, finding(fmt.Sprintf("h%d", i), SevHigh))
	}
	fx.auditor.Reports = []Report{{Findings: fs}}
	res, _ := fx.svc.Pass(context.Background())
	if len(res.Created) != 3 || res.Deferred != 2 {
		t.Errorf("res = %+v", res)
	}
}

func TestPass_CriticalBypassesCaps(t *testing.T) {
	fx := newFixture(t)
	for i := 0; i < 5; i++ {
		fx.tk.all = append(fx.tk.all, tickets.Ticket{ID: fmt.Sprintf("o%d", i), Title: fmt.Sprintf("Sécu old%d — x [haute]", i), Status: tickets.Queued})
	}
	fx.tk.all = append(fx.tk.all, tickets.Ticket{ID: "d", Title: "Sécu done — x [haute]", Status: tickets.Deployed})
	fx.auditor.Reports = []Report{{Findings: []Finding{finding("neuve-haute", SevHigh), finding("neuve-critique", SevCritical)}}}
	res, _ := fx.svc.Pass(context.Background())
	if len(fx.tk.seeded) != 1 || fx.tk.seeded[0].Key != "Sécu neuve-critique" || res.Deferred != 1 {
		t.Errorf("seeded = %+v, res = %+v", fx.tk.seeded, res)
	}
}

func TestPass_NoDuplicateTicket(t *testing.T) {
	for _, status := range []tickets.Status{tickets.Cancelled, tickets.Deployed} {
		fx := newFixture(t)
		fx.tk.all = []tickets.Ticket{{ID: "x", Title: "Sécu xss-notes — XSS [critique]", Status: status}}
		fx.auditor.Reports = []Report{{Findings: []Finding{finding("xss-notes", SevCritical)}}}
		res, err := fx.svc.Pass(context.Background())
		if err != nil || len(res.Created) != 0 || len(fx.notified) != 0 || len(fx.tk.all) != 1 {
			t.Errorf("%s: res = %+v, %v, notified %v", status, res, err, fx.notified)
		}
	}
}

func TestPass_NotifiesOnlyNewCritical(t *testing.T) {
	fx := newFixture(t)
	fx.tk.all = []tickets.Ticket{{ID: "x", Title: "Sécu vieille — x [critique]", Status: tickets.Analyzing}}
	fx.auditor.Reports = []Report{{Findings: []Finding{finding("vieille", SevCritical), finding("neuve", SevCritical), finding("haute", SevHigh)}}}
	res, _ := fx.svc.Pass(context.Background())
	if len(fx.notified) != 1 || fx.notified[0].f.ID != "neuve" || res.Notified != 1 {
		t.Fatalf("notified = %+v", fx.notified)
	}
	if fx.notified[0].id != res.Created[0] {
		t.Errorf("ticket notifié %q, créés %v", fx.notified[0].id, res.Created)
	}
}

func TestPass_ExistingTicketsGivenToAuditor(t *testing.T) {
	fx := newFixture(t)
	fx.tk.all = []tickets.Ticket{
		{ID: "1", Title: "Sécu xss — XSS [haute]", Status: tickets.Cancelled},
		{ID: "2", Title: "Audit 03 — autre", Status: tickets.Draft},
		{ID: "3", Title: "Filtre par date", Status: tickets.Deployed},
	}
	fx.svc.Pass(context.Background())
	got := fx.auditor.Calls[0].Existing
	want := []ExistingTicket{{Key: "Sécu xss", Title: "Sécu xss — XSS [haute]", Status: tickets.Cancelled}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Existing = %+v", got)
	}
}

func TestPass_AuditorErrorKeepsLastCommit(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Pass(context.Background())
	first := fx.svc.State()
	fx.head, fx.changed, fx.now = "bbbbbbb2", []string{"a.go"}, fx.now.Add(time.Hour)
	fx.auditor.Err = errors.New("claude en panne")
	if _, err := fx.svc.Pass(context.Background()); err == nil || !strings.Contains(err.Error(), "claude en panne") {
		t.Fatalf("err = %v", err)
	}
	st := fx.svc.State()
	if st.LastCommit != first.LastCommit || !st.LastAudit.Equal(first.LastAudit) || !strings.Contains(st.LastError, "claude en panne") || !st.LastTry.Equal(fx.now) {
		t.Errorf("state = %+v", st)
	}
	if len(fx.notified) != 0 {
		t.Error("notified on error")
	}
	// Retenté au réveil suivant.
	fx.auditor.Err = nil
	if _, err := fx.svc.Pass(context.Background()); err != nil || fx.auditor.CallCount() != 3 {
		t.Errorf("retry: %v, calls %d", err, fx.auditor.CallCount())
	}

	// Limite d'usage : rendue telle quelle, pas une erreur d'audit.
	fx.head = "ccccccc3"
	fx.auditor.Err = &usagelimit.Error{Text: "hit your limit"}
	res, err := fx.svc.Pass(context.Background())
	if _, ok := usagelimit.As(err); !ok || !strings.Contains(res.Skipped, "pause") {
		t.Errorf("limit: %+v, %v", res, err)
	}
	if st := fx.svc.State(); st.LastError != "" || st.LastCommit != "bbbbbbb2" {
		t.Errorf("state après limite = %+v", st)
	}
}

func TestPass_SeedErrorReported(t *testing.T) {
	fx := newFixture(t)
	fx.tk.seedErr = errors.New("atlas injoignable")
	fx.auditor.Reports = []Report{{Summary: "s", Findings: []Finding{finding("a", SevHigh)}}}
	_, err := fx.svc.Pass(context.Background())
	if err == nil || !strings.Contains(err.Error(), "atlas injoignable") {
		t.Fatalf("err = %v", err)
	}
	st := fx.svc.State()
	if st.LastCommit != "" || len(st.Findings) != 1 || st.Summary != "s" || st.LastError == "" {
		t.Errorf("state = %+v", st)
	}
	fx.tk.seedErr = nil
	if _, err := fx.svc.Pass(context.Background()); err != nil || len(fx.tk.seeded) != 1 || fx.svc.State().LastCommit != "aaaaaaa1" {
		t.Errorf("retry: %v, seeded %d", err, len(fx.tk.seeded))
	}
}

func TestPass_HeadOrListErrors(t *testing.T) {
	fx := newFixture(t)
	fx.tk.listErr = errors.New("base")
	if _, err := fx.svc.Pass(context.Background()); err == nil || fx.auditor.CallCount() != 0 {
		t.Errorf("list error = %v", err)
	}
	fx.svc.Head = func(context.Context) (string, error) { return "", errors.New("git") }
	if _, err := fx.svc.Pass(context.Background()); err == nil {
		t.Error("head error ignored")
	}
}

func TestPass_InMemoryStateWithoutPath(t *testing.T) {
	fx := newFixture(t)
	fx.svc.StatePath = ""
	fx.svc.Pass(context.Background())
	if res, _ := fx.svc.Pass(context.Background()); res.Skipped != "main inchangé" {
		t.Errorf("res = %+v", res)
	}
}

func TestPass_Serialized(t *testing.T) {
	fx := newFixture(t)
	var running, max int32
	fx.svc.Auditor = auditorFunc(func() {
		n := atomic.AddInt32(&running, 1)
		for {
			m := atomic.LoadInt32(&max)
			if n <= m || atomic.CompareAndSwapInt32(&max, m, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		atomic.AddInt32(&running, -1)
	})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); fx.svc.Pass(context.Background()) }()
	}
	wg.Wait()
	if max != 1 {
		t.Errorf("%d audits simultanés", max)
	}
}

type auditorFunc func()

func (f auditorFunc) Audit(ctx context.Context, req Request, onStep func(tickets.AgentStep)) (Report, error) {
	f()
	return Report{}, nil
}

func TestRun_HourlyAndStopsOnCancel(t *testing.T) {
	fx := newFixture(t)
	var mu sync.Mutex
	heads := 0
	fx.svc.Now = time.Now
	fx.svc.Head = func(context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		heads++
		return "aaaaaaa1", nil
	}
	fx.svc.Interval, fx.svc.StartDelay, fx.svc.StartDelaySet = 10*time.Millisecond, 0, true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { fx.svc.Run(ctx); close(done) }()
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run ne s'arrête pas")
	}
	mu.Lock()
	defer mu.Unlock()
	if heads < 3 || fx.auditor.CallCount() != 1 {
		t.Errorf("%d passages, %d audits", heads, fx.auditor.CallCount())
	}
}
