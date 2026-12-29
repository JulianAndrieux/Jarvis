package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

var notifyNow = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

type notifyFixture struct {
	s                   *Server
	mgr                 *accounts.Manager
	julian, marie, paul string // jetons de session
	marieID, paulID     tenancy.UserID
}

func newNotifyAuthServer(t *testing.T) *notifyFixture {
	t.Helper()
	s, mgr, _ := newAuthServer(t)
	if _, err := mgr.Invite(context.Background(), "cabinet", "paul@example.test", tenancy.RoleMember); err != nil {
		t.Fatal(err)
	}
	s.Notify = &notify.Service{Store: notify.NewFakeStore(), Now: func() time.Time { return notifyNow }, DefaultScope: tenancy.LocalScope()}
	f := &notifyFixture{s: s, mgr: mgr,
		julian: signIn(t, mgr, "julian@example.test"),
		marie:  signIn(t, mgr, "marie@example.test"),
		paul:   signIn(t, mgr, "paul@example.test")}
	f.marieID = f.user(t, f.marie)
	f.paulID = f.user(t, f.paul)
	return f
}

func (f *notifyFixture) user(t *testing.T, token string) tenancy.UserID {
	t.Helper()
	sc, ok, err := f.mgr.Resolve(context.Background(), token)
	if err != nil || !ok {
		t.Fatalf("Resolve : %v, %v", ok, err)
	}
	return sc.User
}

func (f *notifyFixture) do(t *testing.T, method, target, token string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, "http://127.0.0.1:8090"+target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, "http://127.0.0.1:8090"+target, nil)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if token != "" {
		req = withSession(req, token)
	}
	rec := httptest.NewRecorder()
	f.s.Routes().ServeHTTP(rec, req)
	return rec
}

type feedJSON struct {
	Now    string `json:"now"`
	Unread int    `json:"unread"`
	Events []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Category string `json:"category"`
		Title    string `json:"title"`
		Body     string `json:"body"`
		Link     string `json:"link"`
		At       string `json:"at"`
	} `json:"events"`
}

func (f *notifyFixture) feed(t *testing.T, token, since string) feedJSON {
	t.Helper()
	target := "/events/since"
	if since != "" {
		target += "?t=" + url.QueryEscape(since)
	}
	rec := f.do(t, http.MethodGet, target, token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d : %s", target, rec.Code, rec.Body.String())
	}
	var out feedJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("JSON : %v (%s)", err, rec.Body.String())
	}
	return out
}

var longAgo = notifyNow.Add(-time.Hour).Format(time.RFC3339Nano)

func TestEventsSince_UserIsolation(t *testing.T) {
	f := newNotifyAuthServer(t)
	f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.marieID, Kind: notify.KindDocumentDone,
		Title: "Document traité", Link: "/documents/1", At: notifyNow.Add(-time.Minute)})

	if got := f.feed(t, f.marie, longAgo); len(got.Events) != 1 || got.Events[0].Title != "Document traité" || got.Events[0].Category != "documents" {
		t.Fatalf("marie = %+v", got)
	}
	if got := f.feed(t, f.paul, longAgo); len(got.Events) != 0 {
		t.Fatalf("paul voit l'événement de marie : %+v", got)
	}
	if got := f.feed(t, f.julian, longAgo); len(got.Events) != 0 {
		t.Fatalf("julian (autre environnement) voit l'événement de marie : %+v", got)
	}
}

func TestEventsSince_EnvWideAndOwnerOnly(t *testing.T) {
	f := newNotifyAuthServer(t)
	f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{Kind: notify.KindDocumentDone, Title: "pour tous", At: notifyNow})
	f.s.Notify.Publish(context.Background(), tenancy.Local, notify.Event{OwnerOnly: true, Kind: notify.KindTicketDeployed, Title: "ticket", At: notifyNow})

	for name, tok := range map[string]string{"marie": f.marie, "paul": f.paul} {
		if got := f.feed(t, tok, longAgo); len(got.Events) != 1 || got.Events[0].Title != "pour tous" {
			t.Errorf("%s = %+v", name, got.Events)
		}
	}
	if got := f.feed(t, f.julian, longAgo); len(got.Events) != 1 || got.Events[0].Title != "ticket" {
		t.Errorf("julian = %+v", got.Events)
	}
}

func TestEventsSince_RespectsSince(t *testing.T) {
	f := newNotifyAuthServer(t)
	base := notifyNow.Add(-10 * time.Minute)
	for i, title := range []string{"a", "b", "c"} {
		f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.marieID, Kind: notify.KindAssistantReply,
			Title: title, Link: "/assistant/x", At: base.Add(time.Duration(i) * time.Minute)})
	}
	got := f.feed(t, f.marie, base.Add(time.Minute).Format(time.RFC3339Nano))
	if len(got.Events) != 2 || got.Events[0].Title != "b" || got.Events[1].Title != "c" {
		t.Fatalf("événements = %+v", got.Events)
	}
	for _, e := range got.Events {
		if !strings.HasPrefix(e.Link, "/") || strings.HasPrefix(e.Link, "//") {
			t.Errorf("lien non local : %q", e.Link)
		}
	}
	if got.Unread != 3 {
		t.Errorf("non lus = %d", got.Unread)
	}

	// Sans t : aucun événement, l'heure du serveur pour le curseur.
	first := f.feed(t, f.marie, "")
	if len(first.Events) != 0 || first.Now != notifyNow.Format(time.RFC3339Nano) {
		t.Errorf("initialisation = %+v", first)
	}
	// t invalide : 400.
	if rec := f.do(t, http.MethodGet, "/events/since?t=hier", f.marie, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("t invalide = %d", rec.Code)
	}
	rec := f.do(t, http.MethodGet, "/events/since", f.marie, nil)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), `"unread"`) {
		t.Errorf("en-têtes / corps : %v %s", rec.Header(), rec.Body.String())
	}
}

func TestEventsSince_RequiresSession(t *testing.T) {
	f := newNotifyAuthServer(t)
	rec := f.do(t, http.MethodGet, "/events/since", "", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("sans session = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/events/since", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	rec = httptest.NewRecorder()
	f.s.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("HTMX sans session = %d", rec.Code)
	}
	for _, p := range []string{"/events/since", "/notifications", "/notifications/seen", "/notifications/settings"} {
		if isPublicPath(p) {
			t.Errorf("%s déclarée publique", p)
		}
	}
	// Une requête d'un autre site ne modifie rien.
	req = withSession(httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8090/notifications/seen", nil), f.marie)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	f.s.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("inter-site = %d", rec.Code)
	}
}

func TestEventsSince_DisabledCategoryFiltered(t *testing.T) {
	f := newNotifyAuthServer(t)
	f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.marieID, Kind: notify.KindDocumentDone, Title: "doc", At: notifyNow})
	form := url.Values{"enabled": {"assistant", "tickets", "schedules"}}
	if rec := f.do(t, http.MethodPost, "/notifications/settings", f.marie, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("réglages = %d %s", rec.Code, rec.Body.String())
	}
	if got := f.feed(t, f.marie, longAgo); len(got.Events) != 0 || got.Unread != 0 {
		t.Fatalf("catégorie désactivée encore rendue : %+v", got)
	}
	// Paul garde ses réglages par défaut.
	f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.paulID, Kind: notify.KindDocumentDone, Title: "doc", At: notifyNow})
	if got := f.feed(t, f.paul, longAgo); len(got.Events) != 1 {
		t.Fatalf("paul = %+v", got)
	}
}

func TestNotificationsPage(t *testing.T) {
	f := newNotifyAuthServer(t)
	f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.marieID, Kind: notify.KindAssistantReply,
		Title: "<script>alert(1)</script>", Body: "réponse", Link: "/assistant/c1", At: notifyNow.Add(-time.Minute)})
	if got := f.feed(t, f.marie, ""); got.Unread != 1 {
		t.Fatalf("non lus avant = %d", got.Unread)
	}
	rec := f.do(t, http.MethodGet, "/notifications", f.marie, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("page = %d", rec.Code)
	}
	for _, want := range []string{`id="notif-enable"`, `name="enabled"`, `value="documents"`, "Résumés planifiés", `href="/assistant/c1"`, "rien ne sort de la machine"} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
	// Ouvrir la page marque tout comme lu.
	if got := f.feed(t, f.marie, ""); got.Unread != 0 {
		t.Errorf("non lus après la page = %d", got.Unread)
	}
	f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.marieID, Kind: notify.KindAssistantReply, Title: "x", At: notifyNow.Add(time.Second)})
	if rec := f.do(t, http.MethodPost, "/notifications/seen", f.marie, url.Values{}); rec.Code != http.StatusNoContent {
		t.Fatalf("seen = %d", rec.Code)
	}
}

func TestNotifications_DisabledWhenNil(t *testing.T) {
	f := newNotifyAuthServer(t)
	f.s.Notify = nil
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/events/since"}, {http.MethodGet, "/notifications"},
		{http.MethodPost, "/notifications/seen"}, {http.MethodPost, "/notifications/settings"},
	} {
		var form url.Values
		if c.method == http.MethodPost {
			form = url.Values{}
		}
		if rec := f.do(t, c.method, c.path, f.marie, form); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d", c.method, c.path, rec.Code)
		}
	}
	if rec := f.do(t, http.MethodGet, "/sidebar", f.marie, nil); strings.Contains(rec.Body.String(), "notif-badge") {
		t.Error("badge sans notifications")
	}
}

func TestNotifyBridges(t *testing.T) {
	store := notify.NewFakeStore()
	n := &notify.Service{Store: store, Now: func() time.Time { return notifyNow }}
	alice := tenancy.Scope{Env: "e1", User: "alice", Session: "s", Role: tenancy.RoleMember}
	read := func(sc tenancy.Scope) []notify.Event {
		t.Helper()
		evs, err := store.For(sc).Since(context.Background(), notifyNow.Add(-time.Hour), 0)
		if err != nil {
			t.Fatal(err)
		}
		return evs
	}

	documentNotifier(n)(context.Background(), webapp.Job{ID: "j1", Env: "e1", Filename: "facture.pdf", Status: webapp.StatusDone, DocType: "facture"}, "alice")
	documentNotifier(n)(context.Background(), webapp.Job{ID: "j2", Env: "e1", Filename: "b.pdf", Status: webapp.StatusFailed, Err: "modèle absent\ndétail"}, "alice")
	evs := read(alice)
	if len(evs) != 2 {
		t.Fatalf("documents = %+v", evs)
	}
	byID := map[string]notify.Event{}
	for _, e := range evs {
		byID[e.Link] = e
	}
	if e := byID["/documents/j1"]; e.Kind != notify.KindDocumentDone || e.Title != "Document traité" || !strings.Contains(e.Body, "facture.pdf") || e.User != "alice" {
		t.Errorf("document traité = %+v", e)
	}
	if e := byID["/documents/j2"]; e.Kind != notify.KindDocumentFailed || e.Title != "Échec du traitement" || !strings.Contains(e.Body, "modèle absent") || strings.Contains(e.Body, "détail") {
		t.Errorf("document en échec = %+v", e)
	}

	bob := tenancy.Scope{Env: "e1", User: "bob", Session: "s", Role: tenancy.RoleMember}
	assistantNotifier(n)(bob, "c1", assistant.Message{Text: "Voici la réponse."})
	scheduleNotifier(n)(bob, assistant.Schedule{ID: "s1", Title: "Résumé du matin"}, "c2", assistant.ScheduleRun{Status: assistant.RunOK})
	scheduleNotifier(n)(bob, assistant.Schedule{ID: "s1", Title: "Résumé du matin"}, "c2", assistant.ScheduleRun{Status: assistant.RunError, Error: "panne"})
	evs = read(bob)
	if len(evs) != 3 {
		t.Fatalf("assistant = %+v", evs)
	}
	kinds := map[notify.Kind]notify.Event{}
	for _, e := range evs {
		kinds[e.Kind] = e
	}
	if e := kinds[notify.KindAssistantReply]; e.Link != "/assistant/c1" || !strings.Contains(e.Body, "Voici la réponse") {
		t.Errorf("réponse = %+v", e)
	}
	if e := kinds[notify.KindScheduleReady]; e.Link != "/assistant/c2" || !strings.Contains(e.Title, "Résumé du matin") {
		t.Errorf("résumé = %+v", e)
	}
	if e := kinds[notify.KindScheduleFailed]; !strings.Contains(e.Body, "panne") {
		t.Errorf("résumé en échec = %+v", e)
	}

	ticketNotifier(n)(tickets.Ticket{ID: "t1", Title: "Ajouter X", Status: tickets.Deployed})
	ticketNotifier(n)(tickets.Ticket{ID: "t2", Title: "Ajouter Y", Status: tickets.Failed})
	ticketNotifier(n)(tickets.Ticket{ID: "t3", Title: "Ajouter Z", Status: tickets.PlanReady})
	owner := tenancy.Scope{Env: tenancy.Local, User: "julian", Session: "s", Role: tenancy.RoleOwner}
	member := tenancy.Scope{Env: tenancy.Local, User: "m", Session: "s", Role: tenancy.RoleMember}
	evs = read(owner)
	if len(evs) != 3 {
		t.Fatalf("tickets = %+v", evs)
	}
	got := map[string]notify.Kind{}
	for _, e := range evs {
		got[e.Link] = e.Kind
		if !e.OwnerOnly || e.Env != tenancy.Local {
			t.Errorf("ticket visible hors du propriétaire : %+v", e)
		}
	}
	if got["/tickets/t1"] != notify.KindTicketDeployed || got["/tickets/t2"] != notify.KindTicketFailed || got["/tickets/t3"] != notify.KindTicketWaiting {
		t.Errorf("genres = %v", got)
	}
	if len(read(member)) != 0 {
		t.Error("un membre voit les tickets")
	}
}

func TestSidebar_NotificationsBadge(t *testing.T) {
	f := newNotifyAuthServer(t)
	if rec := f.do(t, http.MethodGet, "/sidebar", f.marie, nil); strings.Contains(rec.Body.String(), "notif-badge") {
		t.Error("badge sans nouveauté")
	}
	for i := 0; i < 4; i++ {
		f.s.Notify.Publish(context.Background(), "cabinet", notify.Event{User: f.marieID, Kind: notify.KindDocumentDone,
			Title: "doc", Link: "/documents/x", At: notifyNow.Add(time.Duration(i) * time.Second)})
	}
	body := f.do(t, http.MethodGet, "/sidebar", f.marie, nil).Body.String()
	if !strings.Contains(body, `id="notif-badge"`) || !strings.Contains(body, "4 nouveautés") || !strings.Contains(body, `href="/notifications"`) {
		t.Fatalf("barre latérale sans badge")
	}
	if n := strings.Count(body, `href="/documents/x"`); n != 3 {
		t.Errorf("%d notifications listées, veut 3", n)
	}
}

// Garde : le script de sondage n'appelle que Jarvis — ni autre site, ni
// WebSocket, ni service de push — et ne demande la permission que sur un
// clic.
func TestNotificationsJS_NoExternalNetwork(t *testing.T) {
	b, err := staticFS.ReadFile("static/notifications.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, bad := range []string{"://", "WebSocket", "EventSource", "serviceWorker", "PushManager", "sendBeacon", "XMLHttpRequest", "importScripts"} {
		if strings.Contains(js, bad) {
			t.Errorf("notifications.js contient %q", bad)
		}
	}
	fetches := regexp.MustCompile(`fetch\(\s*([^,)]*)`).FindAllStringSubmatch(js, -1)
	if len(fetches) == 0 {
		t.Fatal("aucun fetch : le sondage a disparu ?")
	}
	for _, m := range fetches {
		if !strings.HasPrefix(strings.TrimSpace(m[1]), `"/events/since`) {
			t.Errorf("fetch vers %s", m[1])
		}
	}
	if n := strings.Count(js, "requestPermission"); n != 1 {
		t.Errorf("requestPermission apparaît %d fois", n)
	}
	fn := regexp.MustCompile(`(?s)function jarvisEnableNotifications\(\)\s*\{.*?\n\t\}`).FindString(js)
	if !strings.Contains(fn, "requestPermission") {
		t.Error("requestPermission hors de jarvisEnableNotifications")
	}
	if !strings.Contains(js, `addEventListener("click"`) {
		t.Error("la permission n'est pas demandée sur un clic")
	}
	layout, err := os.ReadFile("templates/layout.templ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(layout), "requestPermission") || !strings.Contains(string(layout), "/static/notifications.js") {
		t.Error("layout : permission demandée au chargement, ou script absent")
	}
}
