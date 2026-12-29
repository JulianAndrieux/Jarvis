package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// fakeCalendar : un agenda en mémoire ; garde la dernière fenêtre lue.
type fakeCalendar struct {
	events     []calendar.Event
	configured bool
	from, to   time.Time
}

func (f *fakeCalendar) Configured() bool { return f.configured }

func (f *fakeCalendar) Between(from, to time.Time) []calendar.Event {
	f.from, f.to = from, to
	var out []calendar.Event
	for _, e := range f.events {
		if e.Start.Before(to) && e.End.After(from) {
			out = append(out, e)
		}
	}
	return out
}

func calendarBox(t *testing.T, cal *fakeCalendar) (map[string]mcp.Tool, *[]Step) {
	t.Helper()
	steps := &[]Step{}
	box := &Toolbox{Notes: &notes.Service{Store: notes.NewFakeStore()}, Calendar: cal, Now: func() time.Time { return testNow }}
	tools := map[string]mcp.Tool{}
	for _, tool := range box.Tools(func(s Step) { *steps = append(*steps, s) }) {
		tools[tool.Name] = tool
	}
	return tools, steps
}

func ownerCtx() context.Context {
	return tenancy.WithScope(context.Background(), tenancy.LocalScope())
}

func TestToolbox_ReadCalendar(t *testing.T) {
	loc := time.Local
	cal := &fakeCalendar{configured: true, events: []calendar.Event{
		{Title: "Dentiste", Location: "Cabinet du Dr Martin", Calendar: "Perso", Start: time.Date(2026, 11, 19, 10, 0, 0, 0, loc), End: time.Date(2026, 11, 19, 11, 0, 0, 0, loc)},
		{Title: "Vacances", Calendar: "Perso", AllDay: true, Start: time.Date(2026, 11, 18, 0, 0, 0, 0, loc), End: time.Date(2026, 11, 21, 0, 0, 0, 0, loc)},
		{Title: "Trop tard", Start: time.Date(2026, 12, 19, 10, 0, 0, 0, loc), End: time.Date(2026, 12, 19, 11, 0, 0, 0, loc)},
	}}
	tools, steps := calendarBox(t, cal)
	tool, ok := tools["read_calendar"]
	if !ok {
		t.Fatal("read_calendar absent")
	}
	text, err := tool.Call(ownerCtx(), json.RawMessage(`{"from":"2026-11-15","to":"2026-11-20"}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		From, To string
		Events   []map[string]any
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 2 {
		t.Fatalf("événements = %s", text)
	}
	if out.Events[0]["title"] != "Dentiste" && out.Events[1]["title"] != "Dentiste" {
		t.Errorf("résultat = %s", text)
	}
	for _, e := range out.Events {
		switch e["title"] {
		case "Dentiste":
			if e["start"] != "2026-11-19 10:00" || e["end"] != "2026-11-19 11:00" || e["location"] != "Cabinet du Dr Martin" || e["all_day"] == true || e["calendar"] != "Perso" {
				t.Errorf("dentiste = %v", e)
			}
		case "Vacances":
			// Fin exclusive : la dernière journée est le 20.
			if e["start"] != "2026-11-18" || e["end"] != "2026-11-20" || e["all_day"] != true {
				t.Errorf("vacances = %v", e)
			}
		}
	}
	// « to » inclus : la fenêtre va jusqu'à la fin du 20.
	if !cal.to.Equal(time.Date(2026, 11, 21, 0, 0, 0, 0, loc)) || !cal.from.Equal(time.Date(2026, 11, 15, 0, 0, 0, 0, loc)) {
		t.Errorf("fenêtre = %v → %v", cal.from, cal.to)
	}
	st := (*steps)[len(*steps)-1]
	if st.Action || st.Failed || !strings.Contains(st.Summary, "Agenda") {
		t.Errorf("étape = %+v", st)
	}

	// Sans dates : aujourd'hui et les 7 jours suivants.
	if _, err := tool.Call(ownerCtx(), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	today := time.Date(testNow.Local().Year(), testNow.Local().Month(), testNow.Local().Day(), 0, 0, 0, 0, loc)
	if !cal.from.Equal(today) || !cal.to.Equal(today.AddDate(0, 0, 8)) {
		t.Errorf("fenêtre par défaut = %v → %v", cal.from, cal.to)
	}
}

func TestToolbox_ReadCalendar_BadRange(t *testing.T) {
	tools, steps := calendarBox(t, &fakeCalendar{configured: true})
	for _, args := range []string{`{"from":"15/11/2026"}`, `{"from":"2026-11-20","to":"2026-11-15"}`, `{"from":"2026-11-01","to":"2026-12-15"}`, `{"jour":"2026-11-15"}`} {
		if _, err := tools["read_calendar"].Call(ownerCtx(), json.RawMessage(args)); err == nil {
			t.Errorf("%s accepté", args)
		}
	}
	if !(*steps)[0].Failed {
		t.Error("échec non noté")
	}
}

func TestToolbox_ReadCalendar_NotOwner(t *testing.T) {
	cal := &fakeCalendar{configured: true, events: []calendar.Event{{Title: "Secret", Start: testNow, End: testNow.Add(time.Hour)}}}
	tools, _ := calendarBox(t, cal)
	member := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "autre", User: "bob", Session: "s", Role: tenancy.RoleMember})
	for _, ctx := range []context.Context{member, context.Background()} {
		text, err := tools["read_calendar"].Call(ctx, json.RawMessage(`{}`))
		if err == nil || !strings.Contains(err.Error(), "agenda non disponible") || strings.Contains(text, "Secret") {
			t.Errorf("hors propriétaire : %q, %v", text, err)
		}
	}
	// Aucun agenda configuré : dit, pas une liste vide trompeuse.
	tools, _ = calendarBox(t, &fakeCalendar{})
	if _, err := tools["read_calendar"].Call(ownerCtx(), json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "aucun agenda") {
		t.Errorf("sans agenda : %v", err)
	}
}

func TestToolbox_NoCalendarNoTool(t *testing.T) {
	box := &Toolbox{Notes: &notes.Service{Store: notes.NewFakeStore()}}
	for _, tool := range box.Tools(func(Step) {}) {
		if strings.Contains(tool.Name, "calendar") {
			t.Errorf("outil d'agenda sans agenda : %s", tool.Name)
		}
	}
	if !slices.Contains(ToolNames(), "read_calendar") {
		t.Errorf("ToolNames sans read_calendar : %v", ToolNames())
	}
}

func TestDefaultInstructions_MentionCalendar(t *testing.T) {
	if !strings.Contains(DefaultInstructions, "read_calendar") {
		t.Error("les consignes ne mentionnent pas l'agenda")
	}
}
