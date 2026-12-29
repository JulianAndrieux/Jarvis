package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

const calToken = "private-c0ffee1234567890"

// icsAt : un agenda dont les événements sont placés par rapport à now.
func icsAt(now time.Time, events ...string) []byte {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\n")
	for i, e := range events {
		b.WriteString(fmt.Sprintf("BEGIN:VEVENT\r\nUID:ev%d\r\n%s\r\nEND:VEVENT\r\n", i, e))
	}
	b.WriteString("END:VCALENDAR\r\n")
	return []byte(b.String())
}

func utcStamp(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

func timed(title string, start, end time.Time) string {
	return fmt.Sprintf("SUMMARY:%s\r\nLOCATION:Cabinet du Dr Martin\r\nDTSTART:%s\r\nDTEND:%s", title, utcStamp(start), utcStamp(end))
}

// withCalendar branche sur s un vrai service d'agenda, servi en https par
// un serveur de test, rafraîchi une fois.
func withCalendar(t *testing.T, s *Server, now time.Time, body []byte) (*calendar.Service, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+calToken+"/basic.ics" {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	key, err := secretbox.LoadOrCreateKey(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Service{ConfigPath: filepath.Join(t.TempDir(), "calendar.json"), Key: key, Client: srv.Client(),
		Now: func() time.Time { return now }, Location: time.Local}
	u := srv.URL + "/" + calToken + "/basic.ics"
	if body != nil {
		if err := cal.AddSource(context.Background(), "Perso", u); err != nil {
			t.Fatal(err)
		}
		cal.Refresh(context.Background())
	}
	s.Calendar = cal
	return cal, u
}

// asScope : la requête traitée directement par h avec la portée donnée
// (sans le middleware, qui imposerait la portée locale).
func asScope(h http.HandlerFunc, sc tenancy.Scope, method, target string, form url.Values, params ...string) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	rctx := chi.NewRouteContext()
	for i := 0; i+1 < len(params); i += 2 {
		rctx.URLParams.Add(params[i], params[i+1])
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	req = req.WithContext(tenancy.WithScope(ctx, sc))
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// member : un membre de l'environnement local, qui n'est pas le
// propriétaire de l'instance.
var member = tenancy.Scope{Env: tenancy.Local, User: "bob", Session: "s1", Role: tenancy.RoleMember}

func newMailServiceForLink(t *testing.T) *mail.Service {
	t.Helper()
	return &mail.Service{Store: mail.NewFakeStore()}
}

func TestBuildCalendarItems(t *testing.T) {
	loc := time.Local
	now := time.Date(2026, 11, 17, 14, 0, 0, 0, loc)
	at := func(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, loc) }
	evs := []calendar.Event{
		{Title: "Fini", Start: at(17, 12, 0), End: at(17, 13, 0)},
		{Title: "En cours", Start: at(17, 13, 30), End: at(17, 14, 30)},
		{Title: "Toute la journée", AllDay: true, Start: at(17, 0, 0), End: at(18, 0, 0)},
		{Title: "Dentiste", Location: "Cabinet", Start: at(17, 15, 0), End: at(17, 16, 0)},
		{Title: "Demain matin", Start: at(18, 9, 30), End: at(18, 10, 0)},
		{Title: "Après-demain", Start: at(19, 9, 0), End: at(19, 10, 0)},
	}
	items := buildCalendarItems(now, evs)
	var got []string
	for _, it := range items {
		got = append(got, it.Title+" | "+it.Detail)
	}
	want := []string{
		"Toute la journée | aujourd'hui · toute la journée",
		"En cours | aujourd'hui 13:30",
		"Dentiste | aujourd'hui 15:00",
		"Demain matin | demain 09:30",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("éléments =\n%s\nveut\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if items[2].Full != "Cabinet" {
		t.Errorf("lieu au survol = %q", items[2].Full)
	}
	var many []calendar.Event
	for i := 0; i < 20; i++ {
		many = append(many, calendar.Event{Title: "x", Start: at(17, 15, i), End: at(17, 16, 0)})
	}
	if n := len(buildCalendarItems(now, many)); n != sidebarMax {
		t.Errorf("%d éléments", n)
	}
}

func TestSidebar_Calendar_OwnerOnly(t *testing.T) {
	s, _ := newNotesServer(t)
	now := notesNow
	withCalendar(t, s, now, icsAt(now, timed("Dentiste <script>alert(1)</script>", now.Add(time.Hour), now.Add(2*time.Hour))))
	page := do(s, http.MethodGet, "/sidebar", nil).Body.String()
	if !strings.Contains(page, "Aujourd&#39;hui / demain") && !strings.Contains(page, "Aujourd'hui / demain") {
		t.Fatalf("bloc d'agenda absent :\n%s", page)
	}
	if !strings.Contains(page, "Dentiste &lt;script&gt;") || strings.Contains(page, "<script>alert(1)") {
		t.Errorf("titre absent ou non échappé :\n%s", page)
	}
	// Une autre portée que le propriétaire ne voit pas l'agenda.
	other := asScope(s.handleSidebar, member, http.MethodGet, "/sidebar", nil).Body.String()
	if strings.Contains(other, "Dentiste") || strings.Contains(other, "demain") && strings.Contains(other, "📅") {
		t.Errorf("agenda visible hors propriétaire :\n%s", other)
	}
	// Sans service : pas de bloc.
	s.Calendar = nil
	if page := do(s, http.MethodGet, "/sidebar", nil).Body.String(); strings.Contains(page, "📅") {
		t.Error("bloc d'agenda sans agenda")
	}
}

func TestCalendarSettings_SaveEncrypts(t *testing.T) {
	s, _ := newNotesServer(t)
	cal, u := withCalendar(t, s, notesNow, nil)
	rec := do(s, http.MethodPost, "/calendar/settings", url.Values{"action": {"add"}, "name": {"Perso"}, "url": {u}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d : %s", rec.Code, rec.Body.String())
	}
	data, err := os.ReadFile(cal.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), calToken) || strings.Contains(string(data), u) {
		t.Errorf("adresse en clair sur disque :\n%s", data)
	}
	if !cal.Status().Configured {
		t.Error("pas configuré")
	}
}

func TestCalendarSettings_RefusesHTTP(t *testing.T) {
	s, _ := newNotesServer(t)
	cal, _ := withCalendar(t, s, notesNow, nil)
	rec := do(s, http.MethodPost, "/calendar/settings", url.Values{"action": {"add"}, "name": {"Perso"}, "url": {"http://example.org/" + calToken + ".ics"}})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "https") {
		t.Fatalf("status = %d : %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), calToken) {
		t.Error("l'adresse saisie est renvoyée dans la page")
	}
	if _, err := os.Stat(cal.ConfigPath); err == nil {
		t.Error("une configuration a été écrite")
	}
}

func TestCalendarSettings_NeverRendersURL(t *testing.T) {
	s, _ := newNotesServer(t)
	_, u := withCalendar(t, s, notesNow, icsAt(notesNow, timed("RDV", notesNow.Add(time.Hour), notesNow.Add(2*time.Hour))))
	rec := do(s, http.MethodGet, "/calendar/settings", nil)
	page := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(page, "Perso") || !strings.Contains(page, "https://127.0.0.1/…") {
		t.Fatalf("status = %d :\n%s", rec.Code, page)
	}
	if strings.Contains(page, calToken) || strings.Contains(page, u) {
		t.Errorf("adresse rendue dans la page :\n%s", page)
	}
	if !strings.Contains(page, "1 événement") {
		t.Errorf("état de l'agenda absent :\n%s", page)
	}
}

func TestCalendarSettings_Remove(t *testing.T) {
	s, _ := newNotesServer(t)
	cal, _ := withCalendar(t, s, notesNow, icsAt(notesNow))
	rec := do(s, http.MethodPost, "/calendar/settings", url.Values{"action": {"remove"}, "index": {"0"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d : %s", rec.Code, rec.Body.String())
	}
	if cal.Configured() {
		t.Error("agenda toujours configuré")
	}
	if rec := do(s, http.MethodPost, "/calendar/settings", url.Values{"action": {"remove"}, "index": {"3"}}); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("retrait inexistant : %d", rec.Code)
	}
}

func TestCalendarSettings_NotOwner403(t *testing.T) {
	s, _ := newNotesServer(t)
	withCalendar(t, s, notesNow, icsAt(notesNow))
	if rec := asScope(s.handleCalendarSettings, member, http.MethodGet, "/calendar/settings", nil); rec.Code != http.StatusForbidden {
		t.Errorf("GET : %d", rec.Code)
	}
	if rec := asScope(s.handleCalendarSettingsSave, member, http.MethodPost, "/calendar/settings", url.Values{"action": {"remove"}, "index": {"0"}}); rec.Code != http.StatusForbidden {
		t.Errorf("POST : %d", rec.Code)
	}
	s.Calendar = nil
	if rec := do(s, http.MethodGet, "/calendar/settings", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("sans service : %d", rec.Code)
	}
}

// Sans agenda (--calendar-config vide), l'assistant n'a pas d'outil
// d'agenda : un *calendar.Service nil ne doit pas devenir une interface non
// nil.
func TestAssistantToolbox_CalendarOnlyWhenConfigured(t *testing.T) {
	if box := assistantToolbox(nil, nil, nil, nil); box.Calendar != nil {
		t.Error("agenda nil offert à l'assistant")
	}
	cal := &calendar.Service{}
	if box := assistantToolbox(nil, nil, nil, cal); box.Calendar == nil {
		t.Error("agenda non offert")
	}
}

func TestEmailSettings_LinksToCalendar(t *testing.T) {
	s, _ := newNotesServer(t)
	s.Mail = newMailServiceForLink(t)
	withCalendar(t, s, notesNow, nil)
	if page := do(s, http.MethodGet, "/emails/settings", nil).Body.String(); !strings.Contains(page, `href="/calendar/settings"`) {
		t.Errorf("pas de lien vers l'agenda :\n%s", page)
	}
}

func TestTaskEdit_ShowsAgendaOfDueDay(t *testing.T) {
	s, store := newNotesServer(t)
	due := time.Date(2026, 9, 25, 10, 0, 0, 0, time.Local)
	withCalendar(t, s, notesNow, icsAt(notesNow,
		timed("Rendez-vous banque", due, due.Add(time.Hour)),
		timed("Autre jour", due.AddDate(0, 0, 1), due.AddDate(0, 0, 1).Add(time.Hour))))
	ctx := context.Background()
	if err := store.CreateTask(ctx, notes.Task{ID: "t1", Title: "Préparer les papiers", Due: "2026-09-25", CreatedAt: notesNow}); err != nil {
		t.Fatal(err)
	}
	page := do(s, http.MethodGet, "/tasks/t1", nil).Body.String()
	if !strings.Contains(page, "Ce jour-là dans ton agenda") || !strings.Contains(page, "Rendez-vous banque") || strings.Contains(page, "Autre jour") {
		t.Errorf("agenda du jour d'échéance :\n%s", page)
	}
	other := asScope(s.handleTaskEdit, member, http.MethodGet, "/tasks/t1", nil, "id", "t1")
	if other.Code != http.StatusOK || strings.Contains(other.Body.String(), "Rendez-vous banque") {
		t.Errorf("hors propriétaire : %d\n%s", other.Code, other.Body.String())
	}
	if err := store.CreateTask(ctx, notes.Task{ID: "t2", Title: "Sans échéance", CreatedAt: notesNow}); err != nil {
		t.Fatal(err)
	}
	if page := do(s, http.MethodGet, "/tasks/t2", nil).Body.String(); strings.Contains(page, "Ce jour-là dans ton agenda") {
		t.Error("bloc d'agenda sans échéance")
	}
}
