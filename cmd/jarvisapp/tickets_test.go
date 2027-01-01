package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// --- Jalons 26-27 : tickets et agent d'analyse ---

type stubAnalyst struct{ plan string }

func (a stubAnalyst) Analyze(ctx context.Context, req tickets.AnalysisRequest, onStep func(tickets.AgentStep)) (string, error) {
	onStep(tickets.AgentStep{Summary: "Lit internal/webapp/store.go", Detail: "type ListQuery struct"})
	return a.plan, nil
}

func newTicketServer(t *testing.T, plan string) (*Server, *tickets.FakeStore) {
	t.Helper()
	store := tickets.NewFakeStore()
	s, _ := newTestServer(t, &blockingRunner{})
	s.Tickets = &tickets.Manager{Store: store, Analyst: stubAnalyst{plan: plan}}
	return s, store
}

func postForm(t *testing.T, s *Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	return rec
}

func waitTicketStatus(t *testing.T, store *tickets.FakeStore, id string, want tickets.Status) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tk, _, _ := store.Get(context.Background(), id); tk.Status == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("ticket %s never reached %s", id, want)
}

func TestTickets_ListPageWithCreationForm(t *testing.T) {
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "t1", Title: "Filtre par date", Status: tickets.PlanReady, CreatedAt: time.Now()})
	body := get(t, s, "/tickets").Body.String()
	for _, want := range []string{`href="/tickets" class="active"`, `action="/tickets"`, `name="title"`, `name="need"`, "Filtre par date", "Plan à valider"} {
		if !strings.Contains(body, want) {
			t.Errorf("tickets page lacks %q", want)
		}
	}
}

func TestTickets_CreateRedirectsToTicketAndRejectsEmptyTitle(t *testing.T) {
	s, store := newTicketServer(t, "p")
	rec := postForm(t, s, "/tickets", url.Values{"title": {"Filtre par date"}, "need": {"Filtrer par date"}, "acceptance": {"?since= marche"}})
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/tickets/") {
		t.Fatalf("create = %d %q, want a 303 to the ticket", rec.Code, rec.Header().Get("Location"))
	}
	list, _ := store.List(context.Background(), "")
	if len(list) != 1 || list[0].Need != "Filtrer par date" {
		t.Errorf("stored = %+v", list)
	}
	if rec := postForm(t, s, "/tickets", url.Values{"title": {""}}); rec.Code != http.StatusBadRequest {
		t.Errorf("empty title = %d, want 400", rec.Code)
	}
}

func TestTickets_RunningPanelPollsItself(t *testing.T) {
	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "t1", Title: "T", Status: tickets.Analyzing, CreatedAt: time.Now()})
	body := get(t, s, "/tickets/t1/panel").Body.String()
	if !strings.Contains(body, `hx-get="/tickets/t1/panel"`) {
		t.Errorf("analyzing panel should poll itself: %s", body)
	}
}

func TestTickets_InvalidTransitionIsAClearError(t *testing.T) {
	s, _ := newTicketServer(t, "p")
	tk, _ := s.Tickets.Create(context.Background(), "T", "b", "")
	rec := postForm(t, s, "/tickets/"+tk.ID+"/approve", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "impossible") {
		t.Errorf("approving a draft = %d %q, want 409 with the reason", rec.Code, rec.Body.String())
	}
}

// Un ticket annulé n'était plus qu'à supprimer : il se ressuscite (remis
// en brouillon), d'où l'analyse se relance.
func TestTickets_CancelledTicketOffersResurrect(t *testing.T) {
	s, store := newTicketServer(t, "p")
	tk, _ := s.Tickets.Create(context.Background(), "Annulé par erreur", "b", "")
	if rec := postForm(t, s, "/tickets/"+tk.ID+"/cancel", nil); rec.Code != http.StatusOK {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}

	body := get(t, s, "/tickets/"+tk.ID).Body.String()
	if !strings.Contains(body, `hx-post="/tickets/`+tk.ID+`/resurrect"`) || !strings.Contains(body, "Remettre en brouillon") {
		t.Fatalf("cancelled ticket should offer to resurrect it: %s", body)
	}
	if strings.Contains(body, `hx-post="/tickets/`+tk.ID+`/analyze"`) {
		t.Error("a cancelled ticket must not offer to start the analysis directly")
	}

	rec := postForm(t, s, "/tickets/"+tk.ID+"/resurrect", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("resurrect = %d %s", rec.Code, rec.Body.String())
	}
	if got, _, _ := store.Get(context.Background(), tk.ID); got.Status != tickets.Draft {
		t.Fatalf("status = %s, want brouillon", got.Status)
	}
	// Le volet renvoyé est celui d'un brouillon : l'analyse se relance.
	if b := rec.Body.String(); !strings.Contains(b, "Brouillon") || !strings.Contains(b, `hx-post="/tickets/`+tk.ID+`/analyze"`) {
		t.Errorf("resurrected panel = %s", b)
	}
	// Déjà en brouillon : refusé avec la raison (409).
	if rec := postForm(t, s, "/tickets/"+tk.ID+"/resurrect", nil); rec.Code != http.StatusConflict {
		t.Errorf("resurrecting a draft = %d, want 409", rec.Code)
	}
}

// Trouvé sur le premier ticket réel : MongoDB rend les dates en UTC, les
// pages les affichaient telles quelles (06:50 pour 08:50 à Paris). Toutes
// les heures affichées sont en heure locale.
func TestTimesAreShownInLocalTime(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("Paris", 2*3600)
	defer func() { time.Local = saved }()
	utc := time.Date(2026, 9, 23, 6, 50, 3, 0, time.UTC)

	s, store := newTicketServer(t, "p")
	store.Create(context.Background(), tickets.Ticket{ID: "t1", Title: "T", Status: tickets.Draft, CreatedAt: utc})
	store.AppendEvent(context.Background(), "t1", tickets.Event{At: utc, Kind: tickets.EventComment, Author: tickets.AuthorUser, Text: "x"})
	if body := get(t, s, "/tickets").Body.String(); !strings.Contains(body, "23/09/2026 08:50") {
		t.Error("ticket list date not shown in local time")
	}

	s2, jobs := newTestServer(t, &blockingRunner{})
	seedFile(t, jobs, "d1", "a.pdf", "pdf", "application/pdf", []byte("%PDF"), nil)
	job, _, _ := jobs.Get(context.Background(), "d1")
	job.CreatedAt = utc
	jobs.Update(context.Background(), job)
	if body := get(t, s2, "/documents").Body.String(); !strings.Contains(body, "2026-09-23 08:50") {
		t.Error("documents grid date not shown in local time")
	}
	if body := get(t, s2, "/documents/d1").Body.String(); !strings.Contains(body, "23/09/2026 à 08:50") {
		t.Error("document detail date not shown in local time")
	}
}

// --- Jalon 28 : développement et revue du diff ---

type stubDeveloper struct{}

func (stubDeveloper) Develop(ctx context.Context, req tickets.DevRequest, onStep func(tickets.AgentStep)) (string, error) {
	onStep(tickets.AgentStep{Summary: "Modifie internal/webapp/store.go", Detail: "Modifié"})
	return "Ajout de ListQuery.Since", nil
}

type stubWorkspace struct{ diff string }

func (w stubWorkspace) Prepare(ctx context.Context, id string) (string, error) { return "/ws", nil }
func (w stubWorkspace) Diff(ctx context.Context, dir string) (string, error)   { return w.diff, nil }
func (w stubWorkspace) ChangedPaths(ctx context.Context, dir string) ([]string, error) {
	return tickets.ChangedFiles(w.diff), nil
}
func (stubWorkspace) MergeBase(ctx context.Context, dir string) ([]string, error) { return nil, nil }
func (stubWorkspace) Commit(ctx context.Context, dir, msg string) error           { return nil }
func (stubWorkspace) Discard(ctx context.Context, id string) error                { return nil }

type stubVerifier struct{ ok bool }

func (v stubVerifier) Checks(ctx context.Context, dir string) (string, bool) {
	return "gofmt : ok", v.ok
}
func (v stubVerifier) Tests(ctx context.Context, dir, pkg string) (string, bool) {
	return "ok  	github.com/x/internal/webapp	0.5s", v.ok
}

const sampleDiff = `diff --git a/internal/webapp/store.go b/internal/webapp/store.go
index 1111111..2222222 100644
--- a/internal/webapp/store.go
+++ b/internal/webapp/store.go
@@ -10,6 +10,7 @@ type ListQuery struct {
 	Search string
-	Limit  int
+	Limit  int
+	Since  string // <script>alert(1)</script>
 }
diff --git a/internal/webapp/store_test.go b/internal/webapp/store_test.go
--- a/internal/webapp/store_test.go
+++ b/internal/webapp/store_test.go
@@ -1,1 +1,2 @@
+func TestSince(t *testing.T) {}
`

func newDevTicketServer(t *testing.T, verifyOK bool) (*Server, *tickets.FakeStore, tickets.Ticket) {
	t.Helper()
	s, store := newTicketServer(t, "## Étapes\n1. x")
	s.Tickets.Developer, s.Tickets.Workspace, s.Tickets.Verifier = stubDeveloper{}, stubWorkspace{diff: sampleDiff}, stubVerifier{ok: verifyOK}
	tk, _ := s.Tickets.Create(context.Background(), "Filtre par date", "b", "")
	s.Tickets.StartAnalysis(context.Background(), tk.ID)
	waitTicketStatus(t, store, tk.ID, tickets.PlanReady)
	return s, store, tk
}

func TestTickets_FailedDevelopmentOffersRetry(t *testing.T) {
	s, store, tk := newDevTicketServer(t, false)
	postForm(t, s, "/tickets/"+tk.ID+"/approve", nil)
	waitTicketStatus(t, store, tk.ID, tickets.Failed)
	body := get(t, s, "/tickets/"+tk.ID).Body.String()
	if !strings.Contains(body, `hx-post="/tickets/`+tk.ID+`/develop"`) {
		t.Errorf("failed development should offer to retry the development")
	}
	if rec := postForm(t, s, "/tickets/"+tk.ID+"/develop", nil); rec.Code != http.StatusOK {
		t.Errorf("retry develop = %d %s", rec.Code, rec.Body.String())
	}
}

// Page d'un ticket : ce qui a été demandé et ce qui a été fait. Ni plan,
// ni diff, ni relecture, ni fil (décision de l'utilisateur, 29/12/2026).
func TestTickets_PageShowsOnlyRequestAndSummary(t *testing.T) {
	s, store := newTicketServer(t, "p")
	ctx := context.Background()
	store.Create(ctx, tickets.Ticket{ID: "t1", Title: "Filtre", Need: "Filtrer <b>par date</b>", Status: tickets.Deployed, CreatedAt: time.Now(),
		Plan: "PLAN-DETAIL", Diff: sampleDiff, Report: "RAPPORT-DETAIL", Branch: "ticket/t1",
		Review: &tickets.ReviewResult{Approved: true, Summary: "RELECTURE-DETAIL"}})
	store.AppendEvent(ctx, "t1", tickets.Event{At: time.Now(), Kind: tickets.EventStep, Text: "ETAPE-DETAIL"})
	store.AppendEvent(ctx, "t1", tickets.Event{At: time.Now(), Kind: tickets.EventPlan, Text: "Diff prêt à relire — Un filtre <i>par date</i> est disponible."})

	body := get(t, s, "/tickets/t1").Body.String()
	for _, want := range []string{"Ce que j'ai demandé", "Filtrer &lt;b&gt;par date", "Ce qui a été fait", "Un filtre &lt;i&gt;par date&lt;/i&gt; est disponible.", "Déployé"} {
		if !strings.Contains(body, want) {
			t.Errorf("ticket page lacks %q", want)
		}
	}
	for _, no := range []string{"PLAN-DETAIL", "RAPPORT-DETAIL", "RELECTURE-DETAIL", "ETAPE-DETAIL", `class="diff-file"`, "Diff prêt", "/push"} {
		if strings.Contains(body, no) {
			t.Errorf("ticket page still shows %q", no)
		}
	}
}

func TestTickets_FailedTicketSaysWhatHappensNext(t *testing.T) {
	s, store := newTicketServer(t, "p")
	ctx := context.Background()
	failedAt := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	store.Create(ctx, tickets.Ticket{ID: "f1", Title: "T", Status: tickets.Failed, CreatedAt: failedAt, UpdatedAt: failedAt})
	store.AppendEvent(ctx, "f1", tickets.Event{At: failedAt, Kind: tickets.EventError, Text: "L'analyse a échoué : llm down"})
	if body := get(t, s, "/tickets/f1").Body.String(); !strings.Contains(body, "relance-le") || !strings.Contains(body, `hx-post="/tickets/f1/analyze"`) {
		t.Error("without automatic retry, the page should ask to retry and offer it")
	}
	s.Tickets.AutoRetry = 2
	want := "réessaie seul après " + failedAt.Add(10*time.Minute).Local().Format("15:04")
	if body := get(t, s, "/tickets/f1").Body.String(); !strings.Contains(body, want) {
		t.Errorf("page lacks %q", want)
	}
}

type stubPusher struct{ pushed bool }

func (p *stubPusher) Push(ctx context.Context) (string, error) {
	p.pushed = true
	return "abc1234def", nil
}

// Le bouton d'envoi n'apparaît que si l'envoi automatique a échoué et que
// rien n'est parti depuis.
func TestTickets_PushButtonOnlyAfterAFailedPush(t *testing.T) {
	s, store := newTicketServer(t, "p")
	ctx := context.Background()
	pusher, pending := &stubPusher{}, []string{"abc1234 x"}
	s.Tickets.Pusher = pusher
	s.Unpushed = func(context.Context) ([]string, error) { return pending, nil }
	store.Create(ctx, tickets.Ticket{ID: "p1", Title: "T", Status: tickets.Deployed, CreatedAt: time.Now()})
	if strings.Contains(get(t, s, "/tickets/p1").Body.String(), "/push") {
		t.Error("push offered although nothing failed")
	}
	store.AppendEvent(ctx, "p1", tickets.Event{At: time.Now(), Kind: tickets.EventError, Text: "Push vers GitHub impossible"})
	if !strings.Contains(get(t, s, "/tickets/p1").Body.String(), `hx-post="/tickets/p1/push"`) {
		t.Fatal("failed push not offered again")
	}
	if rec := postForm(t, s, "/tickets/p1/push", nil); rec.Code != http.StatusOK || !pusher.pushed || strings.Contains(rec.Body.String(), "/push") {
		t.Errorf("push = %d, pushed %v", rec.Code, pusher.pushed)
	}
}

func TestTickets_Delete(t *testing.T) {
	s, _ := newTicketServer(t, "p")
	tk, _ := s.Tickets.Create(context.Background(), "T", "b", "")
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/tickets/"+tk.ID, nil))
	if rec.Header().Get("HX-Redirect") != "/tickets" {
		t.Errorf("delete: HX-Redirect = %q", rec.Header().Get("HX-Redirect"))
	}
	if get(t, s, "/tickets/"+tk.ID).Code != http.StatusNotFound {
		t.Error("deleted ticket still reachable")
	}
}
