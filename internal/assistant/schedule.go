package assistant

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Consignes planifiées : une consigne récurrente (« chaque matin à 7 h 30,
// résume ce que je dois payer ») que Jarvis fait exécuter par l'assistant,
// avec la portée de son auteur, dans une conversation dédiée.

// FrequencyKind : le genre de récurrence.
type FrequencyKind string

const (
	// FreqDaily : chaque jour à HH:MM.
	FreqDaily FrequencyKind = "daily"
	// FreqWeekdays : les jours de la semaine choisis, à HH:MM.
	FreqWeekdays FrequencyKind = "weekdays"
	// FreqWeekly : un jour de la semaine, à HH:MM.
	FreqWeekly FrequencyKind = "weekly"
	// FreqMonthly : le N de chaque mois (le dernier jour si le mois est
	// plus court), à HH:MM.
	FreqMonthly FrequencyKind = "monthly"
)

// Frequency : quand une consigne s'exécute. Les heures sont celles du
// fuseau du serveur (l'application est locale).
type Frequency struct {
	Kind   FrequencyKind `bson:"kind"`
	Hour   int           `bson:"hour"`
	Minute int           `bson:"minute"`
	// Weekdays : FreqWeekdays (un ou plusieurs, triés) et FreqWeekly
	// (exactement un).
	Weekdays []time.Weekday `bson:"weekdays"`
	// Day : FreqMonthly, de 1 à 31.
	Day int `bson:"day"`
}

// Validate refuse une fréquence incohérente.
func (f Frequency) Validate() error {
	if f.Hour < 0 || f.Hour > 23 || f.Minute < 0 || f.Minute > 59 {
		return fmt.Errorf("heure invalide : %02d:%02d", f.Hour, f.Minute)
	}
	checkDays := func() error {
		for i, d := range f.Weekdays {
			if d < time.Sunday || d > time.Saturday {
				return fmt.Errorf("jour de la semaine invalide : %d", d)
			}
			if i > 0 && d <= f.Weekdays[i-1] {
				return errors.New("jours de la semaine en double ou non triés")
			}
		}
		return nil
	}
	switch f.Kind {
	case FreqDaily:
		return nil
	case FreqWeekdays:
		if len(f.Weekdays) == 0 {
			return errors.New("choisis au moins un jour de la semaine")
		}
		return checkDays()
	case FreqWeekly:
		if len(f.Weekdays) != 1 {
			return errors.New("choisis un seul jour de la semaine")
		}
		return checkDays()
	case FreqMonthly:
		if f.Day < 1 || f.Day > 31 {
			return fmt.Errorf("jour du mois invalide : %d (de 1 à 31)", f.Day)
		}
		return nil
	default:
		return fmt.Errorf("fréquence inconnue : %q", f.Kind)
	}
}

// ParseFrequency lit une fréquence saisie dans un formulaire : hhmm au
// format « 07:30 », weekdays des chiffres de 0 (dimanche) à 6, day le jour
// du mois. Ce qui ne concerne pas le genre choisi est ignoré.
func ParseFrequency(kind, hhmm string, weekdays []string, day string) (Frequency, error) {
	f := Frequency{Kind: FrequencyKind(strings.TrimSpace(kind))}
	h, m, ok := parseHHMM(strings.TrimSpace(hhmm))
	if !ok {
		return Frequency{}, fmt.Errorf("heure invalide : %q (au format HH:MM)", hhmm)
	}
	f.Hour, f.Minute = h, m
	switch f.Kind {
	case FreqWeekdays, FreqWeekly:
		seen := map[time.Weekday]bool{}
		for _, raw := range weekdays {
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || n < 0 || n > 6 {
				return Frequency{}, fmt.Errorf("jour de la semaine invalide : %q", raw)
			}
			if !seen[time.Weekday(n)] {
				seen[time.Weekday(n)] = true
				f.Weekdays = append(f.Weekdays, time.Weekday(n))
			}
		}
		sort.Slice(f.Weekdays, func(i, j int) bool { return f.Weekdays[i] < f.Weekdays[j] })
	case FreqMonthly:
		n, err := strconv.Atoi(strings.TrimSpace(day))
		if err != nil {
			return Frequency{}, fmt.Errorf("jour du mois invalide : %q", day)
		}
		f.Day = n
	}
	if err := f.Validate(); err != nil {
		return Frequency{}, err
	}
	return f, nil
}

func parseHHMM(s string) (int, int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// HHMM : l'heure au format du formulaire.
func (f Frequency) HHMM() string { return fmt.Sprintf("%02d:%02d", f.Hour, f.Minute) }

var shortDays = []string{"dim", "lun", "mar", "mer", "jeu", "ven", "sam"}

// Label : la fréquence en français.
func (f Frequency) Label() string {
	hm := " à " + f.HHMM()
	switch f.Kind {
	case FreqDaily:
		return "Chaque jour" + hm
	case FreqWeekdays:
		// Du lundi au dimanche, comme un calendrier français.
		days := append([]time.Weekday(nil), f.Weekdays...)
		sort.Slice(days, func(i, j int) bool { return (days[i]+6)%7 < (days[j]+6)%7 })
		names := make([]string, 0, len(days))
		for _, d := range days {
			if d >= 0 && int(d) < len(shortDays) {
				names = append(names, shortDays[d])
			}
		}
		s := strings.Join(names, ", ")
		if s != "" {
			s = strings.ToUpper(s[:1]) + s[1:]
		}
		return s + hm
	case FreqWeekly:
		if len(f.Weekdays) == 1 && f.Weekdays[0] >= 0 && f.Weekdays[0] <= 6 {
			return "Chaque " + weekdays[f.Weekdays[0]] + hm
		}
	case FreqMonthly:
		return fmt.Sprintf("Le %d de chaque mois%s", f.Day, hm)
	}
	return string(f.Kind) + hm
}

func (f Frequency) matches(y int, m time.Month, d int, wd time.Weekday) bool {
	switch f.Kind {
	case FreqDaily:
		return true
	case FreqWeekdays, FreqWeekly:
		for _, w := range f.Weekdays {
			if w == wd {
				return true
			}
		}
		return false
	case FreqMonthly:
		last := time.Date(y, m+1, 0, 12, 0, 0, 0, time.UTC).Day()
		return d == min(f.Day, last)
	}
	return false
}

// Next : la première exécution strictement après after, dans le fuseau
// loc. Changement d'heure : une heure qui n'existe pas (passage à l'heure
// d'été) est normalisée par time.Date (02:30 → 03:30 ce jour-là) ; une
// heure ambiguë (passage à l'heure d'hiver) est prise une seule fois.
// Zéro si aucune exécution n'est trouvée en 400 jours (fréquence invalide).
func (f Frequency) Next(after time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	if f.Validate() != nil {
		return time.Time{}
	}
	y, m, d := after.In(loc).Date()
	for i := 0; i <= 400; i++ {
		// Midi : jamais touché par un changement d'heure, donc la bonne date.
		day := time.Date(y, m, d+i, 12, 0, 0, 0, loc)
		cy, cm, cd := day.Date()
		if !f.matches(cy, cm, cd, day.Weekday()) {
			continue
		}
		c := time.Date(cy, cm, cd, f.Hour, f.Minute, 0, 0, loc)
		if ny, nm, nd := c.Date(); ny != cy || nm != cm || nd != cd {
			continue // normalisée sur un autre jour : pas ce jour-là
		}
		if c.After(after) {
			return c.Truncate(time.Second)
		}
	}
	return time.Time{}
}

// lastSlot : le dernier créneau prévu au plus tard à now, à partir du
// créneau next (déjà passé). Seul ce créneau compte au rattrapage : trois
// jours d'arrêt ne font pas trois résumés.
func lastSlot(f Frequency, next, now time.Time, loc *time.Location) time.Time {
	slot := next
	for i := 0; i < 1000; i++ {
		n := f.Next(slot, loc)
		if n.IsZero() || n.After(now) {
			break
		}
		slot = n
	}
	return slot
}

// RunStatus : l'issue d'une exécution.
type RunStatus string

const (
	RunOK       RunStatus = "ok"
	RunError    RunStatus = "error"
	RunSkipped  RunStatus = "skipped"
	RunDeferred RunStatus = "deferred"
)

// ScheduleRun : la dernière exécution d'une consigne.
type ScheduleRun struct {
	// At : quand elle a eu lieu ; Slot : le créneau prévu qu'elle couvre.
	At     time.Time `bson:"at"`
	Slot   time.Time `bson:"slot"`
	Status RunStatus `bson:"status"`
	Error  string    `bson:"error"`
}

// Schedule : une consigne planifiée, privée à son auteur.
type Schedule struct {
	ID string `bson:"_id"`
	// Env et User : renseignés par le Store, jamais par l'appelant.
	Env    tenancy.EnvID  `bson:"env_id"`
	User   tenancy.UserID `bson:"user_id"`
	Text   string         `bson:"text"`
	Title  string         `bson:"title"`
	Freq   Frequency      `bson:"freq"`
	Active bool           `bson:"active"`
	// ConversationID : la conversation où chaque exécution ajoute un
	// échange (créée au premier passage).
	ConversationID string `bson:"conversation_id"`
	// NextRun : la prochaine exécution ; RetrySlot : le créneau qu'elle
	// rattrape après un report (zéro sinon).
	NextRun   time.Time    `bson:"next_run"`
	RetrySlot time.Time    `bson:"retry_slot"`
	LastRun   *ScheduleRun `bson:"last_run"`
	// SeenAt : la dernière fois que l'auteur a ouvert la conversation.
	SeenAt    time.Time `bson:"seen_at"`
	CreatedAt time.Time `bson:"created_at"`
	UpdatedAt time.Time `bson:"updated_at"`
}

// ScheduleRef : une consigne à exécuter, sans son texte — ce que voit le
// planificateur avant de repasser par la portée de son propriétaire.
type ScheduleRef struct {
	Env     tenancy.EnvID
	User    tenancy.UserID
	ID      string
	NextRun time.Time
}

// ErrDeferred : l'exécution est reportée (limite d'usage de Claude…).
var ErrDeferred = errors.New("assistant: exécution reportée")

// DeferredError : le modèle ne peut pas répondre avant Until.
type DeferredError struct {
	Until  time.Time
	Reason string
}

func (e *DeferredError) Error() string {
	msg := "exécution reportée : " + e.Reason
	if !e.Until.IsZero() {
		msg += " — nouvel essai après " + e.Until.Local().Format("02/01 15:04")
	}
	return msg
}

func (e *DeferredError) Is(target error) bool { return target == ErrDeferred }

var (
	// ErrScheduleNotFound : consigne inconnue (ou celle d'un autre).
	ErrScheduleNotFound = errors.New("assistant: consigne planifiée introuvable")
	// ErrTooManySchedules : MaxSchedulesPerUser atteint.
	ErrTooManySchedules = fmt.Errorf("assistant: %d consignes planifiées au plus", MaxSchedulesPerUser)
)

const (
	// CatchUpWindow : une exécution manquée (application arrêtée) est
	// faite au redémarrage si elle date de moins que cela, sautée sinon.
	CatchUpWindow = 12 * time.Hour
	// MaxSchedulesPerUser : chaque exécution envoie des données à
	// Anthropic et coûte — la liste reste courte.
	MaxSchedulesPerUser = 20
	// MaxScheduleText : longueur maximale d'une consigne.
	MaxScheduleText = MaxQuestion
)
