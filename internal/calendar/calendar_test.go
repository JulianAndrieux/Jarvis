package calendar

import (
	"strings"
	"testing"
	"time"
)

func expandFixture(t *testing.T, name string, from, to time.Time) []Event {
	t.Helper()
	return Expand(parseFixture(t, name), "Test", from, to)
}

func titles(evs []Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Start.In(paris).Format("01-02 15:04") + " " + e.Title
	}
	return out
}

func eqTitles(t *testing.T, got []Event, want ...string) {
	t.Helper()
	g := titles(got)
	if strings.Join(g, " | ") != strings.Join(want, " | ") {
		t.Fatalf("événements =\n  %s\nveut\n  %s", strings.Join(g, "\n  "), strings.Join(want, "\n  "))
	}
}

var (
	nov1 = time.Date(2026, 11, 1, 0, 0, 0, 0, paris)
	dec1 = time.Date(2026, 12, 1, 0, 0, 0, 0, paris)
)

func TestExpand_GoogleBasic(t *testing.T) {
	evs := expandFixture(t, "google_basic.ics", nov1, dec1)
	eqTitles(t, evs, "11-19 10:00 Dentiste, contrôle annuel", "11-20 14:00 Appel avec l'assurance", "11-21 14:30 AG copropriété")
	if evs[0].Calendar != "Test" || evs[0].Location == "" || evs[0].UID == "" || evs[0].AllDay {
		t.Errorf("événement = %+v", evs[0])
	}
}

func TestExpand_Recurring(t *testing.T) {
	evs := expandFixture(t, "recurring.ics", time.Date(2026, 11, 16, 0, 0, 0, 0, paris), time.Date(2026, 11, 21, 0, 0, 0, 0, paris))
	eqTitles(t, evs,
		"11-16 08:00 Méditation", "11-16 18:30 Course à pied",
		"11-17 08:00 Méditation", "11-17 09:00 Kiné",
		"11-18 08:00 Méditation", "11-18 18:30 Course à pied",
		"11-19 08:00 Méditation",
		"11-20 08:00 Méditation", "11-20 18:30 Course à pied")
	// Anniversaire du 29 février : seulement les années bissextiles.
	evs = expandFixture(t, "recurring.ics", time.Date(2027, 2, 1, 0, 0, 0, 0, paris), time.Date(2027, 3, 31, 0, 0, 0, 0, paris))
	for _, e := range evs {
		if strings.Contains(e.Title, "Léa") {
			t.Errorf("anniversaire un 29 février en 2027 : %v", e.Start)
		}
	}
	evs = expandFixture(t, "recurring.ics", time.Date(2028, 2, 28, 0, 0, 0, 0, paris), time.Date(2028, 3, 1, 0, 0, 0, 0, paris))
	found := false
	for _, e := range evs {
		if e.Title == "Anniversaire Léa" && e.AllDay && e.Start.Day() == 29 && e.End.Day() == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("anniversaire 2028 absent : %v", titles(evs))
	}
}

func TestExpand_Exceptions(t *testing.T) {
	evs := expandFixture(t, "exceptions.ics", nov1, time.Date(2026, 12, 31, 0, 0, 0, 0, paris))
	// 2/11 gardé, 9/11 et 23/11 retirés (EXDATE), 16/11 déplacé au 17 à
	// 18:00 (RECURRENCE-ID), 30/11 annulé, 7/12 gardé ; l'événement annulé
	// absent.
	eqTitles(t, evs, "11-02 17:00 Cours de piano", "11-17 18:00 Cours de piano (décalé)", "12-07 17:00 Cours de piano")
	if d := evs[1].End.Sub(evs[1].Start); d != time.Hour {
		t.Errorf("durée de l'occurrence déplacée = %v", d)
	}
}

func TestExpand_AllDay(t *testing.T) {
	evs := expandFixture(t, "allday.ics", nov1, dec1)
	eqTitles(t, evs, "11-03 00:00 Vacances", "11-18 00:00 Journée sans voiture", "11-25 00:00 Fête de quartier")
	for _, e := range evs {
		if !e.AllDay {
			t.Errorf("%s : pas sur la journée", e.Title)
		}
	}
	// DTEND exclusif : du 3 au 6 couvre les 3, 4 et 5.
	if !evs[0].End.Equal(time.Date(2026, 11, 6, 0, 0, 0, 0, paris)) {
		t.Errorf("fin des vacances = %v", evs[0].End)
	}
	// Sans DTEND : un jour.
	if !evs[2].End.Equal(time.Date(2026, 11, 26, 0, 0, 0, 0, paris)) {
		t.Errorf("fin sans DTEND = %v", evs[2].End)
	}
	// Un événement de plusieurs jours commencé avant la fenêtre la chevauche.
	evs = expandFixture(t, "allday.ics", time.Date(2026, 11, 5, 0, 0, 0, 0, paris), time.Date(2026, 11, 6, 0, 0, 0, 0, paris))
	eqTitles(t, evs, "11-03 00:00 Vacances")
	evs = expandFixture(t, "allday.ics", time.Date(2026, 11, 6, 0, 0, 0, 0, paris), time.Date(2026, 11, 7, 0, 0, 0, 0, paris))
	if len(evs) != 0 {
		t.Errorf("la fin exclusive déborde : %v", titles(evs))
	}
}

func TestExpand_Timezones(t *testing.T) {
	evs := expandFixture(t, "timezones.ics", nov1, dec1)
	// New York 09:00 = Paris 15:00 ; fuseau inconnu et heure flottante : à
	// l'heure locale.
	eqTitles(t, evs, "11-18 14:00 Point Outlook", "11-18 15:00 Call New York", "11-19 08:00 Heure flottante")
	if d := evs[2].End.Sub(evs[2].Start); d != 90*time.Minute {
		t.Errorf("DURATION = %v", d)
	}
}

func TestExpand_DST(t *testing.T) {
	evs := expandFixture(t, "dst.ics", time.Date(2026, 3, 1, 0, 0, 0, 0, paris), time.Date(2026, 4, 30, 0, 0, 0, 0, paris))
	eqTitles(t, evs, "03-16 10:00 Réunion hebdo (printemps)", "03-23 10:00 Réunion hebdo (printemps)",
		"03-29 03:30 Heure qui n'existe pas",
		"03-30 10:00 Réunion hebdo (printemps)", "04-06 10:00 Réunion hebdo (printemps)")
	evs = expandFixture(t, "dst.ics", time.Date(2026, 10, 1, 0, 0, 0, 0, paris), time.Date(2026, 11, 30, 0, 0, 0, 0, paris))
	eqTitles(t, evs, "10-19 10:00 Réunion hebdo (automne)", "10-26 10:00 Réunion hebdo (automne)", "11-02 10:00 Réunion hebdo (automne)")
}

func TestExpand_UnsupportedRuleKeepsFirstOccurrence(t *testing.T) {
	data := "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20261103T100000Z\nRRULE:FREQ=MONTHLY;BYSETPOS=-1;BYDAY=MO,TU\nSUMMARY:Règle exotique\nEND:VEVENT\nEND:VCALENDAR\n"
	vevs, _, err := Parse([]byte(data), paris)
	if err != nil {
		t.Fatal(err)
	}
	if vevs[0].Unsupported == "" {
		t.Error("règle non prise en charge non signalée")
	}
	evs := Expand(vevs, "Test", nov1, time.Date(2027, 6, 1, 0, 0, 0, 0, paris))
	if len(evs) != 1 {
		t.Errorf("événements = %v", titles(evs))
	}
}

func TestExpand_SortedAndOverlapping(t *testing.T) {
	data := "BEGIN:VCALENDAR\n" +
		"BEGIN:VEVENT\nUID:b\nDTSTART:20261110T100000Z\nDTEND:20261110T110000Z\nSUMMARY:B\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:a\nDTSTART:20261109T220000Z\nDTEND:20261110T020000Z\nSUMMARY:A (nuit)\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:c\nDTSTART:20261109T080000Z\nDTEND:20261109T090000Z\nSUMMARY:C (avant)\nEND:VEVENT\n" +
		"END:VCALENDAR\n"
	vevs, _, _ := Parse([]byte(data), paris)
	evs := Expand(vevs, "Test", time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC))
	if len(evs) != 2 || evs[0].Title != "A (nuit)" || evs[1].Title != "B" {
		t.Fatalf("événements = %v", titles(evs))
	}
}
