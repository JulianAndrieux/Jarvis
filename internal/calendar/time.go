package calendar

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	// La base des fuseaux est embarquée : Europe/Paris et les autres se
	// résolvent même sur une machine (WSL, conteneur) sans tzdata.
	_ "time/tzdata"
)

// resolveTZID : le fuseau d'un paramètre TZID. Les préfixes de certains
// logiciels (« /mozilla.org/20070129_1/Europe/Paris ») sont retirés ; un
// fuseau inconnu (« Customized Time Zone » d'Outlook, noms Windows) rend
// nil — l'appelant retombe sur l'heure locale.
func resolveTZID(tzid string) *time.Location {
	tzid = strings.Trim(strings.TrimSpace(tzid), `"`)
	if tzid == "" {
		return nil
	}
	if loc, err := time.LoadLocation(tzid); err == nil {
		return loc
	}
	// Préfixe : on essaie les deux ou trois derniers segments.
	parts := strings.Split(strings.Trim(tzid, "/"), "/")
	for n := 3; n >= 2; n-- {
		if len(parts) > n {
			if loc, err := time.LoadLocation(strings.Join(parts[len(parts)-n:], "/")); err == nil {
				return loc
			}
		}
	}
	return nil
}

// parseDateTime lit une valeur DATE (« 20261103 » : journée entière, à
// minuit de loc) ou DATE-TIME (« 20261103T100000 » avec « Z » pour l'UTC,
// sinon dans le fuseau TZID, sinon heure flottante dans loc).
func parseDateTime(value string, params map[string]string, loc *time.Location) (time.Time, bool, error) {
	value = strings.TrimSpace(value)
	if loc == nil {
		loc = time.Local
	}
	date, clock, hasTime := strings.Cut(value, "T")
	if len(date) != 8 || !digits(date) {
		return time.Time{}, false, fmt.Errorf("date illisible %q", value)
	}
	y, _ := strconv.Atoi(date[:4])
	m, _ := strconv.Atoi(date[4:6])
	d, _ := strconv.Atoi(date[6:8])
	if m < 1 || m > 12 || d < 1 || d > daysIn(y, time.Month(m)) {
		return time.Time{}, false, fmt.Errorf("date impossible %q", value)
	}
	if !hasTime || params["VALUE"] == "DATE" {
		if hasTime {
			return time.Time{}, false, fmt.Errorf("date avec une heure %q", value)
		}
		return time.Date(y, time.Month(m), d, 0, 0, 0, 0, loc), true, nil
	}
	utc := strings.HasSuffix(clock, "Z")
	clock = strings.TrimSuffix(clock, "Z")
	if len(clock) != 6 || !digits(clock) {
		return time.Time{}, false, fmt.Errorf("heure illisible %q", value)
	}
	h, _ := strconv.Atoi(clock[:2])
	mi, _ := strconv.Atoi(clock[2:4])
	s, _ := strconv.Atoi(clock[4:6])
	if h > 23 || mi > 59 || s > 60 {
		return time.Time{}, false, fmt.Errorf("heure impossible %q", value)
	}
	in := loc
	switch {
	case utc:
		in = time.UTC
	case params["TZID"] != "":
		if l := resolveTZID(params["TZID"]); l != nil {
			in = l
		}
	}
	return time.Date(y, time.Month(m), d, h, mi, s, 0, in), false, nil
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

func daysIn(y int, m time.Month) int {
	return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// parseDuration lit une durée RFC 5545 (« PT1H30M », « P1D », « P2W »). Une
// durée négative n'a pas de sens pour un événement : refusée.
func parseDuration(s string) (time.Duration, error) {
	orig := s
	s = strings.TrimPrefix(strings.TrimSpace(s), "+")
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("durée négative %q", orig)
	}
	if !strings.HasPrefix(s, "P") || len(s) < 3 {
		return 0, fmt.Errorf("durée illisible %q", orig)
	}
	s = s[1:]
	var total time.Duration
	inTime := false
	num := ""
	seen := false
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			num += string(c)
			continue
		case c == 'T' && !inTime && num == "":
			inTime = true
			continue
		}
		if num == "" {
			return 0, fmt.Errorf("durée illisible %q", orig)
		}
		n, _ := strconv.Atoi(num)
		unit := time.Duration(0)
		switch {
		case !inTime && c == 'W':
			unit = 7 * 24 * time.Hour
		case !inTime && c == 'D':
			unit = 24 * time.Hour
		case inTime && c == 'H':
			unit = time.Hour
		case inTime && c == 'M':
			unit = time.Minute
		case inTime && c == 'S':
			unit = time.Second
		default:
			return 0, fmt.Errorf("durée illisible %q", orig)
		}
		total += time.Duration(n) * unit
		num, seen = "", true
	}
	if num != "" || !seen {
		return 0, fmt.Errorf("durée illisible %q", orig)
	}
	return total, nil
}
