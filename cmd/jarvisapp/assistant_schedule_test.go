package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Consignes planifiées de l'assistant : la section « Planifiées » de
// l'onglet Assistant, et le résumé du jour signalé dans la barre latérale.

type schedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *schedClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *schedClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func newScheduleServer(t *testing.T) (*Server, *assistant.Scheduler, *assistant.FakeScheduleStore, *schedClock) {
	t.Helper()
	s, svc, _ := newAssistantServer(t, func(context.Context, assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "Rien à payer cette semaine."}, nil
	})
	clock := &schedClock{t: time.Date(2026, 12, 24, 6, 0, 0, 0, time.Local)}
	svc.Now = clock.now
	store := assistant.NewFakeScheduleStore()
	sched := &assistant.Scheduler{
		Service: svc, Store: store, Directory: store.Directory(), Location: time.Local, Now: clock.now,
		DefaultScope: tenancy.LocalScope(),
		ScopeFor: func(context.Context, tenancy.EnvID, tenancy.UserID) (tenancy.Scope, bool, error) {
			return tenancy.LocalScope(), true, nil
		},
	}
	s.Schedules = sched
	t.Cleanup(sched.Wait)
	return s, sched, store, clock
}

func scheduleForm(text, kind, hhmm string, days ...string) url.Values {
	v := url.Values{"text": {text}, "kind": {kind}, "time": {hhmm}, "day": {"1"}}
	for _, d := range days {
		v.Add("weekday", d)
	}
	return v
}

func TestAssistant_SchedulesHiddenWithoutScheduler(t *testing.T) {
	s, _, _ := newAssistantServer(t, nil)
	if body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String(); strings.Contains(body, "Planifiées") {
		t.Error("section Planifiées sans planificateur")
	}
	if rec := do(s, http.MethodPost, "/assistant/schedules", scheduleForm("x", "daily", "07:30")); rec.Code != http.StatusNotFound {
		t.Errorf("création sans planificateur = %d", rec.Code)
	}
}

func TestAssistant_SchedulesSection(t *testing.T) {
	s, sched, _, _ := newScheduleServer(t)
	body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	for _, want := range []string{"Planifiées", `action="/assistant/schedules"`, `name="kind"`, `type="time"`, `name="weekday"`, "Aucune consigne planifiée"} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
	if _, err := sched.Create(context.Background(), "Résume ce que je dois payer", assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7, Minute: 30}, true); err != nil {
		t.Fatal(err)
	}
	body = do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	for _, want := range []string{"Résume ce que je dois payer", "Chaque jour à 07:30", "24/12 07:30", "Jamais exécutée", "Lancer maintenant", "Désactiver"} {
		if !strings.Contains(body, want) {
			t.Errorf("ligne sans %q", want)
		}
	}
}

func TestAssistant_CreateSchedule(t *testing.T) {
	s, sched, _, _ := newScheduleServer(t)
	rec := do(s, http.MethodPost, "/assistant/schedules", scheduleForm("Résumé du lundi", "weekdays", "08:15", "1", "3"))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/assistant/settings#schedules" {
		t.Fatalf("création = %d %q : %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	list, _ := sched.List(context.Background())
	if len(list) != 1 || list[0].Freq.Kind != assistant.FreqWeekdays || list[0].Freq.Hour != 8 || len(list[0].Freq.Weekdays) != 2 || !list[0].Active {
		t.Fatalf("consignes = %+v", list)
	}
	// Refusée : la saisie revient avec la raison.
	rec = do(s, http.MethodPost, "/assistant/schedules", scheduleForm("Bilan sans jour", "weekdays", "08:15"))
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || !strings.Contains(body, "au moins un jour") || !strings.Contains(body, "Bilan sans jour") {
		t.Errorf("refus = %d : %s", rec.Code, body)
	}
	rec = do(s, http.MethodPost, "/assistant/schedules", scheduleForm("x", "daily", "25:00"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "heure invalide") {
		t.Errorf("heure invalide = %d", rec.Code)
	}
	if l, _ := sched.List(context.Background()); len(l) != 1 {
		t.Errorf("une consigne refusée a été créée : %d", len(l))
	}
}

func TestAssistant_EditToggleDeleteSchedule(t *testing.T) {
	s, sched, _, _ := newScheduleServer(t)
	sc, _ := sched.Create(context.Background(), "Résume", assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7, Minute: 30}, true)
	path := "/assistant/schedules/" + sc.ID

	rec := do(s, http.MethodGet, path, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `value="07:30"`) || !strings.Contains(body, "Résume") || !strings.Contains(body, `action="`+path+`"`) {
		t.Fatalf("édition = %d : %s", rec.Code, body)
	}

	rec = do(s, http.MethodPost, path, scheduleForm("Bilan mensuel", "monthly", "09:00"))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("enregistrement = %d : %s", rec.Code, rec.Body.String())
	}
	got, _, _ := sched.Get(context.Background(), sc.ID)
	if got.Text != "Bilan mensuel" || got.Freq.Kind != assistant.FreqMonthly || got.Freq.Day != 1 {
		t.Errorf("après enregistrement = %+v", got)
	}
	rec = do(s, http.MethodPost, path, scheduleForm("", "monthly", "09:00"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "vide") {
		t.Errorf("enregistrement vide = %d", rec.Code)
	}

	if rec := do(s, http.MethodPost, path+"/toggle", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("désactivation = %d", rec.Code)
	}
	if got, _, _ := sched.Get(context.Background(), sc.ID); got.Active {
		t.Error("toujours active")
	}
	if !strings.Contains(do(s, http.MethodGet, "/assistant/settings", nil).Body.String(), "Activer") {
		t.Error("pas de bouton Activer pour une consigne inactive")
	}
	do(s, http.MethodPost, path+"/toggle", nil)
	if got, _, _ := sched.Get(context.Background(), sc.ID); !got.Active {
		t.Error("pas réactivée")
	}

	if rec := do(s, http.MethodPost, path+"/delete", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("suppression = %d", rec.Code)
	}
	if rec := do(s, http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
		t.Errorf("consigne supprimée = %d", rec.Code)
	}
}

func TestAssistant_RunScheduleNow(t *testing.T) {
	s, sched, _, _ := newScheduleServer(t)
	sc, _ := sched.Create(context.Background(), "Résume ce que je dois payer", assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7, Minute: 30}, true)
	rec := do(s, http.MethodPost, "/assistant/schedules/"+sc.ID+"/run", nil)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/assistant/") || loc == "/assistant/" {
		t.Fatalf("lancer = %d %q", rec.Code, loc)
	}
	sched.Wait()
	body := do(s, http.MethodGet, loc, nil).Body.String()
	if !strings.Contains(body, "Rien à payer cette semaine.") || !strings.Contains(body, "Consigne planifiée") {
		t.Errorf("conversation : %s", body)
	}
	if !strings.Contains(do(s, http.MethodGet, "/assistant/settings", nil).Body.String(), "Réussie") {
		t.Error("dernière exécution non affichée")
	}
}

func TestAssistant_ScheduleOfAnotherUserIs404(t *testing.T) {
	s, _, store, _ := newScheduleServer(t)
	other := store.For(tenancy.Scope{Env: tenancy.Local, User: "bob", Session: "x"})
	if err := other.CreateSchedule(context.Background(), assistant.Schedule{ID: "de-bob", Text: "secret de bob",
		Freq: assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7}, Active: true}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/assistant/schedules/de-bob", "/assistant/schedules/inconnue"} {
		if rec := do(s, http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d", path, rec.Code)
		}
		for _, action := range []string{"", "/toggle", "/run", "/delete"} {
			if rec := do(s, http.MethodPost, path+action, scheduleForm("volée", "daily", "07:00")); rec.Code != http.StatusNotFound {
				t.Errorf("POST %s%s = %d", path, action, rec.Code)
			}
		}
	}
	if strings.Contains(do(s, http.MethodGet, "/assistant/settings", nil).Body.String(), "secret de bob") {
		t.Error("la consigne de bob est listée")
	}
	got, _, _ := other.GetSchedule(context.Background(), "de-bob")
	if got.Text != "secret de bob" || !got.Active {
		t.Errorf("la consigne de bob a été modifiée : %+v", got)
	}
}

func TestAssistant_ScheduleTextEscaped(t *testing.T) {
	s, sched, _, _ := newScheduleServer(t)
	sc, _ := sched.Create(context.Background(), "<script>alert(1)</script>", assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7}, true)
	for _, path := range []string{"/assistant/settings", "/assistant/schedules/" + sc.ID} {
		body := do(s, http.MethodGet, path, nil).Body.String()
		if strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, "&lt;script&gt;") {
			t.Errorf("%s : texte non échappé", path)
		}
	}
}

// La portée d'une consigne : sans comptes, seulement l'identité locale ;
// avec, le rôle relu dans les appartenances.
func TestScheduleScopeFor(t *testing.T) {
	ctx := context.Background()
	local := scheduleScopeFor(nil)
	if scope, ok, err := local(ctx, tenancy.Local, tenancy.LocalUser); err != nil || !ok || scope.Role != tenancy.RoleOwner || scope.Env != tenancy.Local {
		t.Errorf("identité locale = %+v, %v, %v", scope, ok, err)
	}
	if _, ok, _ := local(ctx, "cabinet", "marie"); ok {
		t.Error("sans comptes, une consigne d'un autre propriétaire est exécutée")
	}

	store := accounts.NewFakeStore()
	mgr := &accounts.Manager{Store: store, OwnerEmail: "moi@example.test"}
	if err := mgr.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	store.CreateEnv(ctx, accounts.Environment{ID: "cabinet", Name: "Cabinet"})
	marie, err := mgr.Invite(ctx, "cabinet", "marie@example.test", tenancy.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	withAuth := scheduleScopeFor(mgr)
	scope, ok, err := withAuth(ctx, "cabinet", marie.ID)
	if err != nil || !ok || scope.Env != "cabinet" || scope.User != marie.ID || scope.Role != tenancy.RoleAdmin {
		t.Errorf("membre = %+v, %v, %v", scope, ok, err)
	}
	if _, ok, _ := withAuth(ctx, tenancy.Local, marie.ID); ok {
		t.Error("non-membre accepté")
	}
}

func TestSidebar_UnreadBrief(t *testing.T) {
	s, sched, _, clock := newScheduleServer(t)
	sc, _ := sched.Create(context.Background(), "Résumé du matin", assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7, Minute: 30}, true)
	clock.set(time.Date(2026, 12, 24, 7, 30, 0, 0, time.Local))
	if n := sched.Tick(context.Background()); n != 1 {
		t.Fatalf("Tick = %d", n)
	}
	got, _, _ := sched.Get(context.Background(), sc.ID)
	clock.set(time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local))
	body := do(s, http.MethodGet, "/sidebar", nil).Body.String()
	if !strings.Contains(body, "Résumés du jour") || !strings.Contains(body, "Résumé du matin") || !strings.Contains(body, `href="/assistant/`+got.ConversationID+`"`) || !strings.Contains(body, "07:30") {
		t.Errorf("barre sans le résumé du jour : %s", body)
	}
	// Le lendemain, celui d'hier n'est plus signalé.
	clock.set(time.Date(2026, 12, 25, 6, 0, 0, 0, time.Local))
	if strings.Contains(do(s, http.MethodGet, "/sidebar", nil).Body.String(), "Résumés du jour") {
		t.Error("résumé d'hier signalé")
	}
}

func TestSidebar_BriefSeenAfterOpening(t *testing.T) {
	s, sched, _, clock := newScheduleServer(t)
	sc, _ := sched.Create(context.Background(), "Résumé du matin", assistant.Frequency{Kind: assistant.FreqDaily, Hour: 7, Minute: 30}, true)
	clock.set(time.Date(2026, 12, 24, 7, 30, 0, 0, time.Local))
	sched.Tick(context.Background())
	got, _, _ := sched.Get(context.Background(), sc.ID)
	clock.set(time.Date(2026, 12, 24, 8, 0, 0, 0, time.Local))
	if rec := do(s, http.MethodGet, "/assistant/"+got.ConversationID, nil); rec.Code != http.StatusOK {
		t.Fatalf("conversation = %d", rec.Code)
	}
	if strings.Contains(do(s, http.MethodGet, "/sidebar", nil).Body.String(), "Résumés du jour") {
		t.Error("résumé lu encore signalé")
	}
}
