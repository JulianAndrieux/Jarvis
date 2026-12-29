package calendar

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Freq : fréquence d'une règle de récurrence. Seules les fréquences d'un
// agenda personnel sont gérées ; HOURLY et en dessous ne le sont pas.
type Freq int

const (
	Daily Freq = iota + 1
	Weekly
	Monthly
	Yearly
)

// WeekdayNum : un jour de BYDAY, avec son rang éventuel dans le mois
// (« -1FR » : le dernier vendredi ; N = 0 : tous les vendredis).
type WeekdayNum struct {
	N   int
	Day time.Weekday
}

// RRule : le sous-ensemble de RFC 5545 §3.3.10 que Jarvis développe —
// FREQ (DAILY, WEEKLY, MONTHLY, YEARLY), INTERVAL, COUNT, UNTIL, BYDAY,
// BYMONTHDAY, BYMONTH, WKST. Le reste (BYSETPOS, BYWEEKNO, BYYEARDAY,
// BYHOUR…) est refusé par ErrUnsupported : l'événement garde alors sa seule
// première occurrence, plutôt qu'une série inventée.
type RRule struct {
	Freq     Freq
	Interval int
	Count    int
	// Until : borne incluse ; UntilDate : UNTIL était une date (comparée
	// au jour près).
	Until      time.Time
	UntilDate  bool
	ByDay      []WeekdayNum
	ByMonthDay []int
	ByMonth    []int
	WeekStart  time.Weekday
}

// ErrUnsupported : règle (ou partie de règle) non prise en charge.
var ErrUnsupported = errors.New("calendar: règle de récurrence non prise en charge")

var weekdays = map[string]time.Weekday{"MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday,
	"TH": time.Thursday, "FR": time.Friday, "SA": time.Saturday, "SU": time.Sunday}

func unsupported(format string, a ...any) error {
	return fmt.Errorf("%w : %s", ErrUnsupported, fmt.Sprintf(format, a...))
}

// ParseRRule lit une règle (« FREQ=WEEKLY;BYDAY=MO,WE »). loc : fuseau
// d'un UNTIL flottant ou en date.
func ParseRRule(s string, loc *time.Location) (RRule, error) {
	r := RRule{Interval: 1, WeekStart: time.Monday}
	for _, part := range strings.Split(strings.TrimSpace(s), ";") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		k, v = strings.ToUpper(strings.TrimSpace(k)), strings.ToUpper(strings.TrimSpace(v))
		switch k {
		case "FREQ":
			switch v {
			case "DAILY":
				r.Freq = Daily
			case "WEEKLY":
				r.Freq = Weekly
			case "MONTHLY":
				r.Freq = Monthly
			case "YEARLY":
				r.Freq = Yearly
			default:
				return r, unsupported("FREQ=%s", v)
			}
		case "INTERVAL":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return r, unsupported("INTERVAL=%s", v)
			}
			r.Interval = n
		case "COUNT":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return r, unsupported("COUNT=%s", v)
			}
			r.Count = n
		case "UNTIL":
			t, allDay, err := parseDateTime(v, nil, loc)
			if err != nil {
				return r, unsupported("UNTIL=%s", v)
			}
			r.Until, r.UntilDate = t, allDay
		case "WKST":
			d, ok := weekdays[v]
			if !ok {
				return r, unsupported("WKST=%s", v)
			}
			r.WeekStart = d
		case "BYDAY":
			for _, item := range strings.Split(v, ",") {
				if len(item) < 2 {
					return r, unsupported("BYDAY=%s", v)
				}
				d, ok := weekdays[item[len(item)-2:]]
				if !ok {
					return r, unsupported("BYDAY=%s", v)
				}
				n := 0
				if num := item[:len(item)-2]; num != "" {
					var err error
					if n, err = strconv.Atoi(num); err != nil || n == 0 || n < -5 || n > 5 {
						return r, unsupported("BYDAY=%s", v)
					}
				}
				r.ByDay = append(r.ByDay, WeekdayNum{N: n, Day: d})
			}
		case "BYMONTHDAY":
			for _, item := range strings.Split(v, ",") {
				n, err := strconv.Atoi(item)
				if err != nil || n == 0 || n < -31 || n > 31 {
					return r, unsupported("BYMONTHDAY=%s", v)
				}
				r.ByMonthDay = append(r.ByMonthDay, n)
			}
		case "BYMONTH":
			for _, item := range strings.Split(v, ",") {
				n, err := strconv.Atoi(item)
				if err != nil || n < 1 || n > 12 {
					return r, unsupported("BYMONTH=%s", v)
				}
				r.ByMonth = append(r.ByMonth, n)
			}
		default:
			return r, unsupported("%s", k)
		}
	}
	if r.Freq == 0 {
		return r, unsupported("FREQ absent")
	}
	for _, d := range r.ByDay {
		if d.N != 0 && r.Freq != Monthly && r.Freq != Yearly {
			return r, unsupported("BYDAY ordinal hors MONTHLY/YEARLY")
		}
	}
	if r.Freq == Yearly && len(r.ByDay) > 0 && len(r.ByMonth) == 0 {
		return r, unsupported("BYDAY annuel sans BYMONTH")
	}
	return r, nil
}

// civil : une date sans heure ni fuseau.
type civil struct {
	y int
	m time.Month
	d int
}

func civilOf(t time.Time) civil { return civil{t.Year(), t.Month(), t.Day()} }

// add : date décalée de n jours.
func (c civil) add(days int) civil {
	return civilOf(time.Date(c.y, c.m, c.d+days, 12, 0, 0, 0, time.UTC))
}

func (c civil) weekday() time.Weekday {
	return time.Date(c.y, c.m, c.d, 12, 0, 0, 0, time.UTC).Weekday()
}

func (c civil) before(o civil) bool {
	if c.y != o.y {
		return c.y < o.y
	}
	if c.m != o.m {
		return c.m < o.m
	}
	return c.d < o.d
}

// daysBetween : nombre de jours de a à b.
func daysBetween(a, b civil) int {
	ta := time.Date(a.y, a.m, a.d, 12, 0, 0, 0, time.UTC)
	tb := time.Date(b.y, b.m, b.d, 12, 0, 0, 0, time.UTC)
	return int(tb.Sub(ta).Hours() / 24)
}

// maxPeriods : garde-fou contre une règle qui ne produirait jamais rien
// (« le 30 février ») ou une série démesurée.
const maxPeriods = 50000

// Occurrences : débuts des occurrences de la série qui commence à start
// (première occurrence, toujours comptée) et qui chevauchent [from, to) —
// dur, la durée d'une occurrence, sert au chevauchement. Les occurrences
// sont calculées en heure murale dans le fuseau de start : un rendez-vous
// à 10:00 reste à 10:00 après un changement d'heure ; une heure qui
// n'existe pas ce jour-là (02:30 au passage à l'heure d'été) est
// normalisée par time.Date (03:30).
func (r RRule) Occurrences(start time.Time, allDay bool, dur time.Duration, from, to time.Time) []time.Time {
	loc := start.Location()
	h, mi, s := start.Clock()
	base := civilOf(start)
	interval := r.Interval
	if interval < 1 {
		interval = 1
	}
	var out []time.Time
	n := 0
	done := false
	emit := func(t time.Time) {
		if r.Until.IsZero() == false {
			if r.UntilDate && civilOf(r.Until).before(civilOf(t)) || !r.UntilDate && t.After(r.Until) {
				done = true
				return
			}
		}
		n++
		if r.Count > 0 && n > r.Count {
			done = true
			return
		}
		if !t.Before(to) {
			done = true
			return
		}
		if t.Add(dur).After(from) || !t.Before(from) {
			out = append(out, t)
		}
	}
	emit(start)
	k0 := 0
	if r.Count == 0 {
		k0 = r.skip(base, civilOf(from.In(loc).Add(-dur-48*time.Hour)), interval)
	}
	last := civilOf(to.In(loc)).add(1)
	for k := k0; k < k0+maxPeriods && !done; k++ {
		first, cands := r.period(base, k*interval)
		if last.before(first) {
			break
		}
		for _, c := range cands {
			if done {
				break
			}
			t := time.Date(c.y, c.m, c.d, h, mi, s, 0, loc)
			if !t.After(start) {
				continue
			}
			emit(t)
		}
	}
	return out
}

// skip : rang de la première période utile pour une fenêtre qui commence
// à from (série sans COUNT : rien avant n'a d'effet).
func (r RRule) skip(base, from civil, interval int) int {
	if from.before(base) {
		return 0
	}
	var p int
	switch r.Freq {
	case Daily:
		p = daysBetween(base, from)
	case Weekly:
		p = daysBetween(r.weekOf(base), from) / 7
	case Monthly:
		p = (from.y-base.y)*12 + int(from.m-base.m)
	case Yearly:
		p = from.y - base.y
	}
	k := p/interval - 1
	if k < 0 {
		k = 0
	}
	return k
}

// weekOf : premier jour (WKST) de la semaine de c.
func (r RRule) weekOf(c civil) civil {
	return c.add(-((int(c.weekday()) - int(r.WeekStart) + 7) % 7))
}

// period : premier jour de la période décalée de offset unités (jours,
// semaines, mois ou années) depuis base, et ses dates candidates, triées.
func (r RRule) period(base civil, offset int) (civil, []civil) {
	switch r.Freq {
	case Daily:
		c := base.add(offset)
		if r.monthOK(c.m) && r.weekdayOK(c) && r.monthDayOK(c) {
			return c, []civil{c}
		}
		return c, nil
	case Weekly:
		ws := r.weekOf(base).add(7 * offset)
		var out []civil
		for i := 0; i < 7; i++ {
			c := ws.add(i)
			if !r.monthOK(c.m) {
				continue
			}
			if len(r.ByDay) == 0 {
				if c.weekday() == base.weekday() {
					out = append(out, c)
				}
			} else if r.weekdayOK(c) {
				out = append(out, c)
			}
		}
		return ws, out
	case Monthly:
		first := civilOf(time.Date(base.y, base.m+time.Month(offset), 1, 12, 0, 0, 0, time.UTC))
		if !r.monthOK(first.m) {
			return first, nil
		}
		return first, r.inMonth(first, base)
	case Yearly:
		y := base.y + offset
		first := civil{y, time.January, 1}
		months := r.ByMonth
		if len(months) == 0 {
			months = []int{int(base.m)}
		}
		var out []civil
		for _, m := range months {
			out = append(out, r.inMonth(civil{y, time.Month(m), 1}, base)...)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].before(out[j]) })
		return first, out
	}
	return base, nil
}

// inMonth : les dates du mois (first = son premier jour) qui répondent à
// BYMONTHDAY et BYDAY ; sans l'un ni l'autre, le jour de base s'il existe
// dans ce mois (pas de report : un « 31 » saute les mois plus courts).
func (r RRule) inMonth(first, base civil) []civil {
	n := daysIn(first.y, first.m)
	if len(r.ByMonthDay) == 0 && len(r.ByDay) == 0 {
		if base.d > n {
			return nil
		}
		return []civil{{first.y, first.m, base.d}}
	}
	var out []civil
	for d := 1; d <= n; d++ {
		c := civil{first.y, first.m, d}
		if r.monthDayOK(c) && r.monthWeekdayOK(c, n) {
			out = append(out, c)
		}
	}
	return out
}

func (r RRule) monthOK(m time.Month) bool {
	if len(r.ByMonth) == 0 {
		return true
	}
	for _, bm := range r.ByMonth {
		if time.Month(bm) == m {
			return true
		}
	}
	return false
}

func (r RRule) weekdayOK(c civil) bool {
	if len(r.ByDay) == 0 {
		return true
	}
	wd := c.weekday()
	for _, d := range r.ByDay {
		if d.Day == wd {
			return true
		}
	}
	return false
}

func (r RRule) monthDayOK(c civil) bool {
	if len(r.ByMonthDay) == 0 {
		return true
	}
	n := daysIn(c.y, c.m)
	for _, md := range r.ByMonthDay {
		if md == c.d || md < 0 && n+md+1 == c.d {
			return true
		}
	}
	return false
}

// monthWeekdayOK : BYDAY dans un mois de n jours, rang compris.
func (r RRule) monthWeekdayOK(c civil, n int) bool {
	if len(r.ByDay) == 0 {
		return true
	}
	wd := c.weekday()
	for _, d := range r.ByDay {
		if d.Day != wd {
			continue
		}
		switch {
		case d.N == 0:
			return true
		case d.N > 0 && (c.d-1)/7+1 == d.N:
			return true
		case d.N < 0 && (n-c.d)/7+1 == -d.N:
			return true
		}
	}
	return false
}
