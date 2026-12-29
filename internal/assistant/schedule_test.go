package assistant

import (
	"errors"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // fuseaux disponibles même sans base système
)

func lux(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Luxembourg")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func at(loc *time.Location, y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, loc)
}

func TestNext_Daily(t *testing.T) {
	loc := lux(t)
	f := Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}
	cases := []struct{ after, want time.Time }{
		{at(loc, 2026, 12, 24, 6, 0), at(loc, 2026, 12, 24, 7, 30)},
		// À l'heure exacte : strictement après, donc demain.
		{at(loc, 2026, 12, 24, 7, 30), at(loc, 2026, 12, 25, 7, 30)},
		{at(loc, 2026, 12, 24, 9, 0), at(loc, 2026, 12, 25, 7, 30)},
		// Fin d'année.
		{at(loc, 2026, 12, 31, 8, 0), at(loc, 2027, 1, 1, 7, 30)},
	}
	for _, c := range cases {
		if got := f.Next(c.after, loc); !got.Equal(c.want) {
			t.Errorf("Next(%s) = %s, veut %s", c.after, got, c.want)
		}
	}
}

func TestNext_Weekdays(t *testing.T) {
	loc := lux(t)
	f := Frequency{Kind: FreqWeekdays, Hour: 7, Minute: 30, Weekdays: []time.Weekday{time.Monday, time.Wednesday, time.Friday}}
	// Vendredi 25/12/2026 au soir → lundi 28.
	if got, want := f.Next(at(loc, 2026, 12, 25, 20, 0), loc), at(loc, 2026, 12, 28, 7, 30); !got.Equal(want) {
		t.Errorf("Next = %s, veut %s", got, want)
	}
	// Lundi 28 à 8 h → mercredi 30.
	if got, want := f.Next(at(loc, 2026, 12, 28, 8, 0), loc), at(loc, 2026, 12, 30, 7, 30); !got.Equal(want) {
		t.Errorf("Next = %s, veut %s", got, want)
	}
}

func TestNext_Weekly(t *testing.T) {
	loc := lux(t)
	f := Frequency{Kind: FreqWeekly, Hour: 18, Minute: 0, Weekdays: []time.Weekday{time.Sunday}}
	// Jeudi 24/12/2026 → dimanche 27.
	if got, want := f.Next(at(loc, 2026, 12, 24, 9, 0), loc), at(loc, 2026, 12, 27, 18, 0); !got.Equal(want) {
		t.Errorf("Next = %s, veut %s", got, want)
	}
	if got, want := f.Next(at(loc, 2026, 12, 27, 18, 0), loc), at(loc, 2027, 1, 3, 18, 0); !got.Equal(want) {
		t.Errorf("Next = %s, veut %s", got, want)
	}
}

func TestNext_Monthly(t *testing.T) {
	loc := lux(t)
	cases := []struct {
		day         int
		after, want time.Time
	}{
		{5, at(loc, 2026, 12, 24, 9, 0), at(loc, 2027, 1, 5, 8, 0)},
		{5, at(loc, 2026, 12, 4, 9, 0), at(loc, 2026, 12, 5, 8, 0)},
		// Le 31 en avril : le dernier jour du mois.
		{31, at(loc, 2027, 4, 1, 9, 0), at(loc, 2027, 4, 30, 8, 0)},
		{31, at(loc, 2027, 2, 1, 9, 0), at(loc, 2027, 2, 28, 8, 0)},
		// Après le 30 avril, le 31 mai.
		{31, at(loc, 2027, 4, 30, 9, 0), at(loc, 2027, 5, 31, 8, 0)},
		// Année bissextile.
		{29, at(loc, 2028, 2, 1, 9, 0), at(loc, 2028, 2, 29, 8, 0)},
		{30, at(loc, 2028, 2, 1, 9, 0), at(loc, 2028, 2, 29, 8, 0)},
	}
	for _, c := range cases {
		f := Frequency{Kind: FreqMonthly, Hour: 8, Day: c.day}
		if got := f.Next(c.after, loc); !got.Equal(c.want) {
			t.Errorf("le %d, Next(%s) = %s, veut %s", c.day, c.after, got, c.want)
		}
	}
}

// Passage à l'heure d'été (29/03/2026 au Luxembourg) : 02:30 n'existe pas
// ce jour-là — 03:30, une seule fois, puis 02:30 le lendemain.
func TestNext_DSTSpringForward(t *testing.T) {
	loc := lux(t)
	f := Frequency{Kind: FreqDaily, Hour: 2, Minute: 30}
	first := f.Next(at(loc, 2026, 3, 28, 3, 0), loc)
	if want := at(loc, 2026, 3, 29, 3, 30); !first.Equal(want) || first.In(loc).Day() != 29 {
		t.Fatalf("Next = %s, veut %s", first, want)
	}
	second := f.Next(first, loc)
	if want := at(loc, 2026, 3, 30, 2, 30); !second.Equal(want) {
		t.Errorf("après le changement d'heure : %s, veut %s", second, want)
	}
}

// Passage à l'heure d'hiver (25/10/2026) : 02:30 existe deux fois — une
// seule exécution ; un résumé à 07:30 garde 07:30 locale (25 h d'écart).
func TestNext_DSTFallBack(t *testing.T) {
	loc := lux(t)
	f := Frequency{Kind: FreqDaily, Hour: 2, Minute: 30}
	first := f.Next(at(loc, 2026, 10, 25, 0, 0), loc)
	if first.In(loc).Day() != 25 || first.In(loc).Hour() != 2 {
		t.Fatalf("Next = %s", first)
	}
	second := f.Next(first, loc)
	if second.In(loc).Day() != 26 {
		t.Errorf("deux exécutions le 25 : %s puis %s", first, second)
	}
	// Même depuis la seconde 02:15 (heure d'hiver), pas de seconde exécution.
	afterSecondPass := first.Add(45 * time.Minute)
	if got := f.Next(afterSecondPass, loc); got.In(loc).Day() != 26 {
		t.Errorf("Next(%s) = %s, veut le 26", afterSecondPass, got)
	}

	morning := Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}
	a := morning.Next(at(loc, 2026, 10, 24, 6, 0), loc)
	b := morning.Next(a, loc)
	if a.In(loc).Hour() != 7 || b.In(loc).Hour() != 7 || b.In(loc).Minute() != 30 || b.Sub(a) != 25*time.Hour {
		t.Errorf("07:30 autour du changement : %s puis %s (écart %s)", a, b, b.Sub(a))
	}
}

func TestNext_UsesLocation(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	f := Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}
	after := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	a, b := f.Next(after, lux(t)), f.Next(after, ny)
	if a.Equal(b) {
		t.Fatalf("même résultat dans deux fuseaux : %s", a)
	}
	if b.In(ny).Hour() != 7 || !b.Equal(time.Date(2026, 12, 24, 12, 30, 0, 0, time.UTC)) {
		t.Errorf("New York : %s", b)
	}
}

func TestFrequency_Validate(t *testing.T) {
	ok := []Frequency{
		{Kind: FreqDaily, Hour: 23, Minute: 59},
		{Kind: FreqWeekdays, Hour: 7, Weekdays: []time.Weekday{time.Monday, time.Friday}},
		{Kind: FreqWeekly, Hour: 7, Weekdays: []time.Weekday{time.Sunday}},
		{Kind: FreqMonthly, Hour: 7, Day: 31},
	}
	for _, f := range ok {
		if err := f.Validate(); err != nil {
			t.Errorf("%+v refusée : %v", f, err)
		}
	}
	bad := []Frequency{
		{Kind: "hourly", Hour: 7},
		{Kind: FreqDaily, Hour: 24},
		{Kind: FreqDaily, Minute: 60},
		{Kind: FreqDaily, Hour: -1},
		{Kind: FreqWeekdays, Hour: 7},
		{Kind: FreqWeekdays, Hour: 7, Weekdays: []time.Weekday{time.Monday, time.Monday}},
		{Kind: FreqWeekdays, Hour: 7, Weekdays: []time.Weekday{time.Friday, time.Monday}},
		{Kind: FreqWeekdays, Hour: 7, Weekdays: []time.Weekday{7}},
		{Kind: FreqWeekly, Hour: 7},
		{Kind: FreqWeekly, Hour: 7, Weekdays: []time.Weekday{time.Monday, time.Friday}},
		{Kind: FreqMonthly, Hour: 7},
		{Kind: FreqMonthly, Hour: 7, Day: 32},
	}
	for _, f := range bad {
		if err := f.Validate(); err == nil {
			t.Errorf("%+v acceptée", f)
		}
	}
}

func TestParseFrequency(t *testing.T) {
	f, err := ParseFrequency("weekdays", "07:30", []string{"5", "1", "3"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != FreqWeekdays || f.Hour != 7 || f.Minute != 30 || len(f.Weekdays) != 3 || f.Weekdays[0] != time.Monday || f.Weekdays[2] != time.Friday {
		t.Errorf("fréquence = %+v", f)
	}
	// Les champs sans rapport avec le genre sont ignorés.
	if f, err := ParseFrequency("daily", "08:05", []string{"1"}, "12"); err != nil || len(f.Weekdays) != 0 || f.Day != 0 || f.Minute != 5 {
		t.Errorf("daily = %+v, %v", f, err)
	}
	if f, err := ParseFrequency("monthly", "08:00", nil, "15"); err != nil || f.Day != 15 {
		t.Errorf("monthly = %+v, %v", f, err)
	}
	for _, c := range []struct {
		kind, hhmm string
		days       []string
		day        string
	}{
		{"daily", "7:5", nil, ""},
		{"daily", "24:00", nil, ""},
		{"daily", "07h30", nil, ""},
		{"daily", "", nil, ""},
		{"weekdays", "07:30", nil, ""},
		{"weekdays", "07:30", []string{"8"}, ""},
		{"weekdays", "07:30", []string{"lundi"}, ""},
		{"weekly", "07:30", []string{"1", "2"}, ""},
		{"monthly", "07:30", nil, "0"},
		{"monthly", "07:30", nil, "x"},
		{"yearly", "07:30", nil, ""},
	} {
		if f, err := ParseFrequency(c.kind, c.hhmm, c.days, c.day); err == nil {
			t.Errorf("ParseFrequency(%q, %q, %v, %q) = %+v, veut une erreur", c.kind, c.hhmm, c.days, c.day, f)
		}
	}
}

func TestFrequency_Label(t *testing.T) {
	cases := map[string]Frequency{
		"Chaque jour à 07:30":          {Kind: FreqDaily, Hour: 7, Minute: 30},
		"Lun, mer, ven à 07:30":        {Kind: FreqWeekdays, Hour: 7, Minute: 30, Weekdays: []time.Weekday{time.Monday, time.Wednesday, time.Friday}},
		"Lun, dim à 09:00":             {Kind: FreqWeekdays, Hour: 9, Weekdays: []time.Weekday{time.Sunday, time.Monday}},
		"Chaque lundi à 07:30":         {Kind: FreqWeekly, Hour: 7, Minute: 30, Weekdays: []time.Weekday{time.Monday}},
		"Le 5 de chaque mois à 07:30":  {Kind: FreqMonthly, Hour: 7, Minute: 30, Day: 5},
		"Le 31 de chaque mois à 18:05": {Kind: FreqMonthly, Hour: 18, Minute: 5, Day: 31},
	}
	for want, f := range cases {
		if got := f.Label(); got != want {
			t.Errorf("Label(%+v) = %q, veut %q", f, got, want)
		}
	}
}

func TestLastSlot(t *testing.T) {
	loc := lux(t)
	f := Frequency{Kind: FreqDaily, Hour: 7, Minute: 30}
	next := at(loc, 2026, 12, 21, 7, 30)
	// Trois jours d'arrêt : seul le dernier créneau compte.
	if got, want := lastSlot(f, next, at(loc, 2026, 12, 24, 9, 0), loc), at(loc, 2026, 12, 24, 7, 30); !got.Equal(want) {
		t.Errorf("lastSlot = %s, veut %s", got, want)
	}
	if got := lastSlot(f, next, next, loc); !got.Equal(next) {
		t.Errorf("lastSlot à l'heure = %s", got)
	}
}

func TestDeferredError(t *testing.T) {
	until := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	var err error = &DeferredError{Until: until, Reason: "limite d'usage de Claude"}
	if !errors.Is(err, ErrDeferred) {
		t.Error("DeferredError n'est pas ErrDeferred")
	}
	wrapped := errors.Join(errors.New("x"), err)
	var d *DeferredError
	if !errors.As(wrapped, &d) || !d.Until.Equal(until) {
		t.Error("DeferredError introuvable dans une erreur enveloppée")
	}
	if msg := err.Error(); !strings.Contains(msg, "reportée") || !strings.Contains(msg, "limite d'usage") {
		t.Errorf("message = %q", msg)
	}
}
