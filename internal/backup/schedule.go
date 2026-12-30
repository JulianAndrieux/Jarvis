package backup

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// NextRun : le prochain créneau hour:minute strictement après now, à
// l'heure locale de now (construit par time.Date, jamais par +24h : un jour
// de changement d'heure dure 23 ou 25 h).
func NextRun(now time.Time, hour, minute int) time.Time {
	y, m, d := now.Date()
	t := time.Date(y, m, d, hour, minute, 0, 0, now.Location())
	if !t.After(now) {
		t = time.Date(y, m, d+1, hour, minute, 0, 0, now.Location())
	}
	return t
}

// LastSlot : le dernier créneau hour:minute atteint (now compris).
func LastSlot(now time.Time, hour, minute int) time.Time {
	y, m, d := now.Date()
	t := time.Date(y, m, d, hour, minute, 0, 0, now.Location())
	if t.After(now) {
		t = time.Date(y, m, d-1, hour, minute, 0, 0, now.Location())
	}
	return t
}

// Due : le dernier créneau n'a pas de sauvegarde réussie (lastSuccess nul :
// jamais sauvegardé).
func Due(now, lastSuccess time.Time, hour, minute int) bool {
	return lastSuccess.Before(LastSlot(now, hour, minute))
}

// DueEvery : comme Due, mais seulement tous les days jours (compté en jours
// de calendrier depuis la dernière réussite).
func DueEvery(now, lastSuccess time.Time, hour, minute, days int) bool {
	if days <= 1 || lastSuccess.IsZero() {
		return Due(now, lastSuccess, hour, minute)
	}
	slot := LastSlot(now, hour, minute)
	y, m, d := lastSuccess.In(now.Location()).Date()
	sy, sm, sd := slot.Date()
	return !time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC).Before(time.Date(y, m, d+days, 0, 0, 0, 0, time.UTC))
}

// ParseClock lit une heure "HH:MM".
func ParseClock(s string) (hour, minute int, err error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, 0, fmt.Errorf("backup: heure %q : format HH:MM attendu", s)
	}
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 || len(m) != 2 {
		return 0, 0, fmt.Errorf("backup: heure %q : format HH:MM attendu", s)
	}
	return hour, minute, nil
}
