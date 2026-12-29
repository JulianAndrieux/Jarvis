package calendar

import (
	"errors"
	"testing"
	"time"
)

func TestParseRRule(t *testing.T) {
	r, err := ParseRRule("FREQ=MONTHLY;WKST=SU;INTERVAL=2;BYDAY=MO,WE,-1FR,2TU;COUNT=10;BYMONTHDAY=1,-1;BYMONTH=3,10", paris)
	if err != nil {
		t.Fatal(err)
	}
	if r.Freq != Monthly || r.Interval != 2 || r.Count != 10 || r.WeekStart != time.Sunday {
		t.Errorf("règle = %+v", r)
	}
	wantDays := []WeekdayNum{{0, time.Monday}, {0, time.Wednesday}, {-1, time.Friday}, {2, time.Tuesday}}
	if len(r.ByDay) != len(wantDays) {
		t.Fatalf("BYDAY = %+v", r.ByDay)
	}
	for i, d := range wantDays {
		if r.ByDay[i] != d {
			t.Errorf("BYDAY[%d] = %+v, veut %+v", i, r.ByDay[i], d)
		}
	}
	if len(r.ByMonthDay) != 2 || r.ByMonthDay[1] != -1 || len(r.ByMonth) != 2 || r.ByMonth[1] != 10 {
		t.Errorf("BYMONTHDAY/BYMONTH = %v / %v", r.ByMonthDay, r.ByMonth)
	}

	r, err = ParseRRule("FREQ=DAILY;UNTIL=20261117T080000Z", paris)
	if err != nil || r.Interval != 1 || !r.Until.Equal(time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("UNTIL = %+v, %v", r, err)
	}
	r, err = ParseRRule("FREQ=DAILY;UNTIL=20261117", paris)
	if err != nil || !r.UntilDate {
		t.Errorf("UNTIL date = %+v, %v", r, err)
	}

	for _, bad := range []string{
		"FREQ=SECONDLY", "FREQ=HOURLY", "FREQ=MONTHLY;BYSETPOS=-1;BYDAY=MO,TU", "FREQ=YEARLY;BYWEEKNO=20",
		"FREQ=YEARLY;BYYEARDAY=100", "FREQ=DAILY;BYHOUR=9", "INTERVAL=2", "FREQ=DAILY;INTERVAL=0",
		"FREQ=WEEKLY;BYDAY=XX", "FREQ=DAILY;COUNT=abc", "FREQ=DAILY;UNTIL=demain", "FREQ=MONTHLY;BYMONTHDAY=32",
		"FREQ=YEARLY;BYDAY=1MO", "FREQ=WEEKLY;BYDAY=1MO",
	} {
		if _, err := ParseRRule(bad, paris); err == nil {
			t.Errorf("%q accepté", bad)
		} else if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q : %v (pas ErrUnsupported)", bad, err)
		}
	}
}

// occ développe la seule règle d'un événement d'une ligne.
func occ(t *testing.T, start time.Time, allDay bool, rule string, from, to time.Time) []time.Time {
	t.Helper()
	r, err := ParseRRule(rule, paris)
	if err != nil {
		t.Fatal(err)
	}
	return r.Occurrences(start, allDay, 0, from, to)
}

func dates(ts []time.Time) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Format("2006-01-02 15:04 MST")
	}
	return out
}

func eqDates(t *testing.T, got []time.Time, want ...string) {
	t.Helper()
	g := dates(got)
	if len(g) != len(want) {
		t.Fatalf("occurrences = %v, veut %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("occurrences = %v, veut %v", g, want)
		}
	}
}

var (
	y2026 = time.Date(2026, 1, 1, 0, 0, 0, 0, paris)
	y2027 = time.Date(2027, 1, 1, 0, 0, 0, 0, paris)
)

func TestOccurrences_Daily_Count(t *testing.T) {
	got := occ(t, time.Date(2026, 11, 16, 8, 0, 0, 0, paris), false, "FREQ=DAILY;COUNT=5", y2026, y2027)
	eqDates(t, got, "2026-11-16 08:00 CET", "2026-11-17 08:00 CET", "2026-11-18 08:00 CET", "2026-11-19 08:00 CET", "2026-11-20 08:00 CET")
	// COUNT se compte depuis DTSTART, pas depuis la fenêtre.
	got = occ(t, time.Date(2026, 11, 16, 8, 0, 0, 0, paris), false, "FREQ=DAILY;COUNT=5", time.Date(2026, 11, 19, 0, 0, 0, 0, paris), y2027)
	eqDates(t, got, "2026-11-19 08:00 CET", "2026-11-20 08:00 CET")
}

func TestOccurrences_Weekly_ByDay_Interval(t *testing.T) {
	got := occ(t, time.Date(2026, 11, 2, 18, 30, 0, 0, paris), false, "FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE,FR",
		time.Date(2026, 11, 1, 0, 0, 0, 0, paris), time.Date(2026, 12, 1, 0, 0, 0, 0, paris))
	eqDates(t, got, "2026-11-02 18:30 CET", "2026-11-04 18:30 CET", "2026-11-06 18:30 CET",
		"2026-11-16 18:30 CET", "2026-11-18 18:30 CET", "2026-11-20 18:30 CET", "2026-11-30 18:30 CET")
	// Sans BYDAY : le jour de DTSTART.
	got = occ(t, time.Date(2026, 11, 3, 9, 0, 0, 0, paris), false, "FREQ=WEEKLY;COUNT=3", y2026, y2027)
	eqDates(t, got, "2026-11-03 09:00 CET", "2026-11-10 09:00 CET", "2026-11-17 09:00 CET")
}

func TestOccurrences_Weekly_WeekStartMatters(t *testing.T) {
	// RFC 5545 §3.3.10 : l'exemple où WKST change le résultat.
	start := time.Date(1997, 8, 5, 9, 0, 0, 0, mustLoc("America/New_York"))
	from, to := time.Date(1997, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(1998, 1, 1, 0, 0, 0, 0, time.UTC)
	r, _ := ParseRRule("FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=MO", paris)
	eqDates(t, r.Occurrences(start, false, 0, from, to), "1997-08-05 09:00 EDT", "1997-08-10 09:00 EDT", "1997-08-19 09:00 EDT", "1997-08-24 09:00 EDT")
	r, _ = ParseRRule("FREQ=WEEKLY;INTERVAL=2;COUNT=4;BYDAY=TU,SU;WKST=SU", paris)
	eqDates(t, r.Occurrences(start, false, 0, from, to), "1997-08-05 09:00 EDT", "1997-08-17 09:00 EDT", "1997-08-19 09:00 EDT", "1997-08-31 09:00 EDT")
}

func TestOccurrences_Monthly_ByMonthDay31(t *testing.T) {
	got := occ(t, time.Date(2026, 1, 31, 9, 0, 0, 0, paris), false, "FREQ=MONTHLY;BYMONTHDAY=31", y2026, y2027)
	// Les mois sans 31 sont sautés (RFC 5545), pas reportés.
	eqDates(t, got, "2026-01-31 09:00 CET", "2026-03-31 09:00 CEST", "2026-05-31 09:00 CEST", "2026-07-31 09:00 CEST",
		"2026-08-31 09:00 CEST", "2026-10-31 09:00 CET", "2026-12-31 09:00 CET")
	// Sans BYMONTHDAY : le jour de DTSTART, avec la même règle.
	got2 := occ(t, time.Date(2026, 1, 31, 9, 0, 0, 0, paris), false, "FREQ=MONTHLY", y2026, y2027)
	if len(got2) != 7 {
		t.Errorf("le 31 sans BYMONTHDAY : %v", dates(got2))
	}
	// Dernier jour du mois.
	got = occ(t, time.Date(2026, 1, 31, 9, 0, 0, 0, paris), false, "FREQ=MONTHLY;BYMONTHDAY=-1;COUNT=3", y2026, y2027)
	eqDates(t, got, "2026-01-31 09:00 CET", "2026-02-28 09:00 CET", "2026-03-31 09:00 CEST")
}

func TestOccurrences_Monthly_LastFriday(t *testing.T) {
	got := occ(t, time.Date(2026, 1, 30, 17, 0, 0, 0, paris), false, "FREQ=MONTHLY;BYDAY=-1FR;COUNT=4", y2026, y2027)
	eqDates(t, got, "2026-01-30 17:00 CET", "2026-02-27 17:00 CET", "2026-03-27 17:00 CET", "2026-04-24 17:00 CEST")
	got = occ(t, time.Date(2026, 11, 2, 19, 0, 0, 0, paris), false, "FREQ=MONTHLY;BYDAY=1MO;COUNT=3", y2026, y2027)
	eqDates(t, got, "2026-11-02 19:00 CET", "2026-12-07 19:00 CET")
}

func TestOccurrences_Yearly_AllDay(t *testing.T) {
	start := time.Date(2024, 2, 29, 0, 0, 0, 0, paris)
	got := occ(t, start, true, "FREQ=YEARLY", time.Date(2024, 1, 1, 0, 0, 0, 0, paris), time.Date(2034, 1, 1, 0, 0, 0, 0, paris))
	eqDates(t, got, "2024-02-29 00:00 CET", "2028-02-29 00:00 CET", "2032-02-29 00:00 CET")
	got = occ(t, time.Date(2026, 3, 10, 0, 0, 0, 0, paris), true, "FREQ=YEARLY;BYMONTH=3,10;BYMONTHDAY=10;COUNT=3", y2026, time.Date(2030, 1, 1, 0, 0, 0, 0, paris))
	eqDates(t, got, "2026-03-10 00:00 CET", "2026-10-10 00:00 CEST", "2027-03-10 00:00 CET")
	got = occ(t, time.Date(2026, 3, 29, 0, 0, 0, 0, paris), true, "FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU;COUNT=2", y2026, time.Date(2030, 1, 1, 0, 0, 0, 0, paris))
	eqDates(t, got, "2026-03-29 00:00 CET", "2027-03-28 00:00 CET")
}

func TestOccurrences_Until_UTC(t *testing.T) {
	got := occ(t, time.Date(2026, 11, 3, 9, 0, 0, 0, paris), false, "FREQ=WEEKLY;UNTIL=20261117T080000Z", y2026, y2027)
	// UNTIL inclus : le 17 à 09:00 Paris est exactement 08:00 UTC.
	eqDates(t, got, "2026-11-03 09:00 CET", "2026-11-10 09:00 CET", "2026-11-17 09:00 CET")
	got = occ(t, time.Date(2026, 11, 3, 0, 0, 0, 0, paris), true, "FREQ=DAILY;UNTIL=20261105", y2026, y2027)
	eqDates(t, got, "2026-11-03 00:00 CET", "2026-11-04 00:00 CET", "2026-11-05 00:00 CET")
}

func TestOccurrences_WindowOnly(t *testing.T) {
	// Une série quotidienne infinie depuis 2010 n'est développée que sur la
	// fenêtre (et pas abandonnée en route par la borne d'itérations).
	start := time.Date(2010, 1, 1, 7, 0, 0, 0, paris)
	from, to := time.Date(2026, 11, 10, 0, 0, 0, 0, paris), time.Date(2026, 11, 13, 0, 0, 0, 0, paris)
	eqDates(t, occ(t, start, false, "FREQ=DAILY", from, to), "2026-11-10 07:00 CET", "2026-11-11 07:00 CET", "2026-11-12 07:00 CET")
	// Une occurrence commencée avant la fenêtre mais qui la chevauche compte.
	r, _ := ParseRRule("FREQ=DAILY", paris)
	got := r.Occurrences(start, false, 20*time.Hour, from, to)
	if len(got) != 4 || !got[0].Equal(time.Date(2026, 11, 9, 7, 0, 0, 0, paris)) {
		t.Errorf("chevauchement : %v", dates(got))
	}
	// Une règle qui ne produit jamais rien (le 30 février) se termine.
	got = occ(t, time.Date(2026, 1, 30, 9, 0, 0, 0, paris), false, "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30", time.Date(2027, 1, 1, 0, 0, 0, 0, paris), time.Date(2028, 1, 1, 0, 0, 0, 0, paris))
	if len(got) != 0 {
		t.Errorf("30 février : %v", dates(got))
	}
}

func TestOccurrences_DST(t *testing.T) {
	// Un rendez-vous à 10:00 reste à 10:00 de part et d'autre des changements
	// d'heure (heure murale du fuseau de l'événement).
	got := occ(t, time.Date(2026, 3, 16, 10, 0, 0, 0, paris), false, "FREQ=WEEKLY;COUNT=4", y2026, y2027)
	eqDates(t, got, "2026-03-16 10:00 CET", "2026-03-23 10:00 CET", "2026-03-30 10:00 CEST", "2026-04-06 10:00 CEST")
	if got[1].UTC().Hour() != 9 || got[2].UTC().Hour() != 8 {
		t.Errorf("UTC : %v / %v", got[1].UTC(), got[2].UTC())
	}
	got = occ(t, time.Date(2026, 10, 19, 10, 0, 0, 0, paris), false, "FREQ=WEEKLY;COUNT=3", y2026, y2027)
	eqDates(t, got, "2026-10-19 10:00 CEST", "2026-10-26 10:00 CET", "2026-11-02 10:00 CET")
	// Une série quotidienne à 02:30 traverse le 29 mars : ce jour-là, 02:30
	// n'existe pas, time.Date le normalise (03:30) ; le lendemain, 02:30.
	got = occ(t, time.Date(2026, 3, 28, 2, 30, 0, 0, paris), false, "FREQ=DAILY;COUNT=3", y2026, y2027)
	eqDates(t, got, "2026-03-28 02:30 CET", "2026-03-29 03:30 CEST", "2026-03-30 02:30 CEST")
}
