package backup

import (
	"testing"
	"time"
)

func paris(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skipf("fuseau Europe/Paris indisponible : %v", err)
	}
	return loc
}

func TestNextRun(t *testing.T) {
	loc := paris(t)
	at := func(y int, m time.Month, d, h, min, s int) time.Time { return time.Date(y, m, d, h, min, s, 0, loc) }
	cases := []struct{ now, want time.Time }{
		{at(2026, 12, 21, 21, 59, 0), at(2026, 12, 21, 22, 0, 0)},
		{at(2026, 12, 21, 22, 0, 0), at(2026, 12, 22, 22, 0, 0)},
		{at(2026, 12, 21, 23, 30, 0), at(2026, 12, 22, 22, 0, 0)},
		{at(2026, 12, 31, 23, 0, 0), at(2027, 1, 1, 22, 0, 0)},
		// Changements d'heure : toujours 22:00 à l'horloge.
		{at(2026, 3, 28, 23, 0, 0), at(2026, 3, 29, 22, 0, 0)},
		{at(2026, 10, 24, 23, 0, 0), at(2026, 10, 25, 22, 0, 0)},
	}
	for _, c := range cases {
		if got := NextRun(c.now, 22, 0); !got.Equal(c.want) || got.Hour() != 22 {
			t.Errorf("NextRun(%v) = %v, want %v", c.now, got, c.want)
		}
	}
}

func TestLastSlot(t *testing.T) {
	loc := paris(t)
	if got := LastSlot(time.Date(2026, 12, 21, 21, 0, 0, 0, loc), 22, 0); !got.Equal(time.Date(2026, 12, 20, 22, 0, 0, 0, loc)) {
		t.Errorf("avant 22h : %v", got)
	}
	if got := LastSlot(time.Date(2026, 12, 21, 22, 0, 0, 0, loc), 22, 0); !got.Equal(time.Date(2026, 12, 21, 22, 0, 0, 0, loc)) {
		t.Errorf("à 22h : %v", got)
	}
}

func TestDue(t *testing.T) {
	loc := paris(t)
	last := time.Date(2026, 12, 20, 22, 1, 0, 0, loc)
	if Due(time.Date(2026, 12, 21, 21, 0, 0, 0, loc), last, 22, 0) {
		t.Error("21:00, dernière hier à 22:01 : pas due")
	}
	if !Due(time.Date(2026, 12, 21, 22, 5, 0, 0, loc), last, 22, 0) {
		t.Error("22:05, dernière hier : due")
	}
	if !Due(time.Date(2026, 12, 21, 9, 0, 0, 0, loc), time.Time{}, 22, 0) {
		t.Error("aucune sauvegarde : due")
	}
	// PC éteint à 22h hier, rallumé ce matin : rattrapage.
	if !Due(time.Date(2026, 12, 21, 9, 0, 0, 0, loc), time.Date(2026, 12, 19, 22, 0, 0, 0, loc), 22, 0) {
		t.Error("créneau d'hier manqué : due")
	}
}

func TestParseClock(t *testing.T) {
	if h, m, err := ParseClock("22:00"); err != nil || h != 22 || m != 0 {
		t.Errorf("22:00 = %d, %d, %v", h, m, err)
	}
	if h, m, err := ParseClock("7:05"); err != nil || h != 7 || m != 5 {
		t.Errorf("7:05 = %d, %d, %v", h, m, err)
	}
	for _, bad := range []string{"", "22", "24:00", "22:60", "ab:cd", "-1:00"} {
		if _, _, err := ParseClock(bad); err == nil {
			t.Errorf("ParseClock(%q) accepté", bad)
		}
	}
}
