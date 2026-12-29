package calendar

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Unfold découpe un fichier iCalendar en lignes logiques (RFC 5545
// §3.1) : une ligne qui commence par une espace ou une tabulation
// continue la précédente. Le recollage se fait octet par octet : un
// caractère multi-octets coupé par le repli est ainsi reconstitué.
func Unfold(data []byte) []string {
	var out []string
	var cur []byte
	started := false
	for _, raw := range bytes.Split(data, []byte("\n")) {
		raw = bytes.TrimSuffix(raw, []byte("\r"))
		if len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t') && started {
			cur = append(cur, raw[1:]...)
			continue
		}
		if started && len(cur) > 0 {
			out = append(out, string(cur))
		}
		cur = append([]byte(nil), raw...)
		started = true
	}
	if started && len(cur) > 0 {
		out = append(out, string(cur))
	}
	return out
}

// contentLine : une ligne « NOM;PARAM=valeur:VALEUR ».
type contentLine struct {
	Name   string
	Params map[string]string
	Value  string
}

// parseLine découpe une ligne logique. Les guillemets protègent « : » et
// « ; » dans la valeur d'un paramètre. Noms et clés de paramètres sont mis
// en majuscules (ils sont insensibles à la casse).
func parseLine(s string) (contentLine, error) {
	l := contentLine{Params: map[string]string{}}
	inQuote := false
	segStart := 0
	var segs []string
	valueAt := -1
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			inQuote = !inQuote
		case !inQuote && c == ';':
			segs = append(segs, s[segStart:i])
			segStart = i + 1
		case !inQuote && c == ':':
			segs = append(segs, s[segStart:i])
			valueAt = i + 1
		}
		if valueAt >= 0 {
			break
		}
	}
	if valueAt < 0 || len(segs) == 0 || segs[0] == "" {
		return l, fmt.Errorf("ligne illisible %q", clipLine(s))
	}
	l.Name = strings.ToUpper(segs[0])
	for _, p := range segs[1:] {
		k, v, _ := strings.Cut(p, "=")
		v = strings.Trim(v, `"`)
		l.Params[strings.ToUpper(k)] = v
	}
	if v, ok := l.Params["VALUE"]; ok {
		l.Params["VALUE"] = strings.ToUpper(v)
	}
	l.Value = s[valueAt:]
	return l, nil
}

func clipLine(s string) string {
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}

// unescape : échappements d'une valeur TEXT (\n, \N, \, \; \\).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// ErrNotCalendar : le document n'est pas un VCALENDAR (page d'erreur HTML,
// adresse qui ne mène pas à un agenda…).
var ErrNotCalendar = errors.New("calendar: le document n'est pas un agenda iCalendar")

// Parse lit les VEVENT d'un agenda. loc est le fuseau « local » : celui
// des heures flottantes et des fuseaux inconnus. Un événement illisible
// (début absent ou illisible, jamais fermé) est ignoré et compté dans
// skipped — il ne fait pas échouer tout l'agenda. Les autres composants
// (VTIMEZONE, VTODO, VALARM imbriqués…) sont ignorés.
func Parse(data []byte, loc *time.Location) (events []VEvent, skipped int, err error) {
	if loc == nil {
		loc = time.Local
	}
	lines := Unfold(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	first := ""
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			first = strings.ToUpper(strings.TrimSpace(l))
			break
		}
	}
	if first != "BEGIN:VCALENDAR" {
		return nil, 0, ErrNotCalendar
	}
	var (
		cur    *VEvent
		bad    bool
		nested int // composants ouverts à l'intérieur du VEVENT courant
	)
	for _, raw := range lines {
		l, perr := parseLine(raw)
		if perr != nil {
			if cur != nil && nested == 0 {
				bad = true
			}
			continue
		}
		switch {
		case l.Name == "BEGIN" && strings.EqualFold(l.Value, "VEVENT") && cur == nil:
			cur, bad, nested = &VEvent{}, false, 0
		case cur == nil:
			// Hors d'un VEVENT : rien à lire.
		case l.Name == "BEGIN":
			nested++
		case l.Name == "END" && nested > 0:
			nested--
		case l.Name == "END" && strings.EqualFold(l.Value, "VEVENT"):
			if bad || cur.Start.IsZero() {
				skipped++
			} else {
				cur.finish(loc)
				events = append(events, *cur)
			}
			cur = nil
		case nested > 0:
			// Propriété d'une alarme ou d'un autre composant imbriqué.
		default:
			if err := cur.set(l, loc); err != nil {
				bad = true
			}
		}
	}
	if cur != nil {
		skipped++ // jamais fermé
	}
	return events, skipped, nil
}

// set applique une propriété au VEVENT.
func (e *VEvent) set(l contentLine, loc *time.Location) error {
	switch l.Name {
	case "UID":
		e.UID = l.Value
	case "SUMMARY":
		e.Summary = unescape(l.Value)
	case "LOCATION":
		e.Location = unescape(l.Value)
	case "DESCRIPTION":
		e.Description = unescape(l.Value)
	case "STATUS":
		e.Status = strings.ToUpper(strings.TrimSpace(l.Value))
	case "DTSTART":
		t, allDay, err := parseDateTime(l.Value, l.Params, loc)
		if err != nil {
			return err
		}
		e.Start, e.AllDay = t, allDay
	case "DTEND":
		t, _, err := parseDateTime(l.Value, l.Params, loc)
		if err != nil {
			return err
		}
		e.End = t
	case "DURATION":
		d, err := parseDuration(l.Value)
		if err != nil {
			return err
		}
		e.Duration, e.hasDuration = d, true
	case "RRULE":
		e.rruleRaw = l.Value
	case "EXDATE":
		for _, v := range strings.Split(l.Value, ",") {
			t, _, err := parseDateTime(strings.TrimSpace(v), l.Params, loc)
			if err != nil {
				return err
			}
			e.ExDates = append(e.ExDates, t)
		}
	case "RECURRENCE-ID":
		t, _, err := parseDateTime(l.Value, l.Params, loc)
		if err != nil {
			return err
		}
		e.RecurrenceID = t
	}
	return nil
}
