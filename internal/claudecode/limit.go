package claudecode

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Europe/Luxembourg même sans base de fuseaux sur l'hôte

	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// ErrUsageLimit : Claude Code a refusé la session faute de crédits d'usage
// (vu le 20/12/2026 : « You've hit your 5-hour limit · resets 6:40pm
// (Europe/Luxembourg) · out of usage credits »).
type ErrUsageLimit = usagelimit.Error

var (
	limitRe = regexp.MustCompile(`(?i)hit your [^·\n]*limit|out of (?:usage )?credits|usage limit reached`)
	resetRe = regexp.MustCompile(`(?i)resets\s+(\d{1,2})(?::(\d{2}))?\s*([ap]m)?\s*(?:\(([^)]+)\))?`)
)

// ParseUsageLimit reconnaît le message de limite d'usage dans text. L'heure
// de remise à zéro (« resets 6:40pm (Fuseau) ») est calculée dans le fuseau
// donné (celui de now sinon), aujourd'hui ou demain si elle est passée ;
// illisible ou absente, ResetAt reste nul.
func ParseUsageLimit(text string, now time.Time) (*ErrUsageLimit, bool) {
	loc := limitRe.FindStringIndex(text)
	if loc == nil {
		return nil, false
	}
	e := &ErrUsageLimit{Text: clip(limitLine(text, loc[0]), 300)}
	if m := resetRe.FindStringSubmatch(text); m != nil {
		e.ResetAt = resetTime(m, now)
	}
	return e, true
}

// limitLine : la ligne du texte qui contient la position i.
func limitLine(text string, i int) string {
	start := strings.LastIndex(text[:i], "\n") + 1
	end := strings.Index(text[i:], "\n")
	if end < 0 {
		return strings.TrimSpace(text[start:])
	}
	return strings.TrimSpace(text[start : i+end])
}

func resetTime(m []string, now time.Time) time.Time {
	hour, err := strconv.Atoi(m[1])
	if err != nil {
		return time.Time{}
	}
	minute := 0
	if m[2] != "" {
		minute, _ = strconv.Atoi(m[2])
	}
	switch strings.ToLower(m[3]) {
	case "am":
		if hour == 12 {
			hour = 0
		}
	case "pm":
		if hour != 12 {
			hour += 12
		}
	}
	if hour > 23 || minute > 59 {
		return time.Time{}
	}
	loc := now.Location()
	if z := strings.TrimSpace(m[4]); z != "" {
		if l, err := time.LoadLocation(z); err == nil {
			loc = l
		}
	}
	n := now.In(loc)
	at := time.Date(n.Year(), n.Month(), n.Day(), hour, minute, 0, 0, loc)
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}

// limitError : err (ou stderr) annonce-t-il une limite d'usage ? Si oui,
// l'erreur typée, sinon err.
func limitError(err error, stderr string, now time.Time) error {
	if err == nil {
		return nil
	}
	if le, ok := ParseUsageLimit(err.Error()+"\n"+stderr, now); ok {
		return le
	}
	return err
}
