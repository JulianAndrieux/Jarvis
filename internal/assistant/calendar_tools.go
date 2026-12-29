package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

const (
	// calendarMaxDays : la plus longue période lue d'un coup.
	calendarMaxDays = 31
	// calendarDefaultDays : période lue sans dates (aujourd'hui compris).
	calendarDefaultDays = 8
	// calendarMaxEvents : événements rendus, au plus.
	calendarMaxEvents = 200
)

type calendarEvent struct {
	Title    string `json:"title"`
	Start    string `json:"start"`
	End      string `json:"end,omitempty"`
	AllDay   bool   `json:"all_day,omitempty"`
	Location string `json:"location,omitempty"`
	Calendar string `json:"calendar,omitempty"`
	Notes    string `json:"description,omitempty"`
}

// calendarTools : lire l'agenda (en mémoire, aucun accès réseau). Ce n'est
// pas une action : hors changeset. L'agenda est celui du propriétaire de
// l'instance : une autre portée (ou aucune) n'y a pas accès.
func (t *Toolbox) calendarTools() []toolDef {
	return []toolDef{{
		name: "read_calendar",
		desc: "Lit l'agenda de l'utilisateur (rendez-vous, événements) entre deux dates incluses, heures locales. Sans dates : aujourd'hui et les 7 jours suivants. 31 jours au plus.",
		props: map[string]any{
			"from": str("Premier jour, AAAA-MM-JJ (défaut : aujourd'hui)."),
			"to":   str("Dernier jour inclus, AAAA-MM-JJ (défaut : from + 7 jours)."),
		},
		run: func(ctx context.Context, raw json.RawMessage) (any, outcome, error) {
			var in struct {
				From string `json:"from"`
				To   string `json:"to"`
			}
			if len(raw) > 0 && string(raw) != "null" {
				if err := args(raw, &in); err != nil {
					return nil, outcome{}, err
				}
			}
			if sc, ok := tenancy.FromContext(ctx); !ok || !sc.IsOwner() {
				return nil, outcome{}, errors.New("agenda non disponible : il n'est lu que pour le propriétaire de Jarvis")
			}
			if !t.Calendar.Configured() {
				return nil, outcome{}, errors.New("aucun agenda configuré (Emails › Agenda dans l'application)")
			}
			now := t.now().Local()
			from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
			if s := strings.TrimSpace(in.From); s != "" {
				d, err := time.ParseInLocation("2006-01-02", s, time.Local)
				if err != nil {
					return nil, outcome{}, fmt.Errorf("from %q : date AAAA-MM-JJ attendue", in.From)
				}
				from = d
			}
			last := from.AddDate(0, 0, calendarDefaultDays-1)
			if s := strings.TrimSpace(in.To); s != "" {
				d, err := time.ParseInLocation("2006-01-02", s, time.Local)
				if err != nil {
					return nil, outcome{}, fmt.Errorf("to %q : date AAAA-MM-JJ attendue", in.To)
				}
				last = d
			}
			if last.Before(from) {
				return nil, outcome{}, errors.New("to est avant from")
			}
			end := last.AddDate(0, 0, 1)
			if end.After(from.AddDate(0, 0, calendarMaxDays)) {
				return nil, outcome{}, fmt.Errorf("période trop longue : %d jours au plus", calendarMaxDays)
			}
			evs := t.Calendar.Between(from, end)
			truncated := len(evs) > calendarMaxEvents
			if truncated {
				evs = evs[:calendarMaxEvents]
			}
			out := make([]calendarEvent, 0, len(evs))
			for _, e := range evs {
				ce := calendarEvent{Title: e.Title, AllDay: e.AllDay, Location: e.Location, Calendar: e.Calendar, Notes: clip(strings.TrimSpace(e.Description), 300)}
				if e.AllDay {
					ce.Start = e.Start.Format("2006-01-02")
					if lastDay := e.End.AddDate(0, 0, -1); lastDay.After(e.Start) {
						ce.End = lastDay.Format("2006-01-02")
					}
				} else {
					ce.Start = e.Start.Local().Format("2006-01-02 15:04")
					if e.End.After(e.Start) {
						ce.End = e.End.Local().Format("2006-01-02 15:04")
					}
				}
				out = append(out, ce)
			}
			res := map[string]any{"from": from.Format("2006-01-02"), "to": last.Format("2006-01-02"), "events": out}
			if truncated {
				res["truncated"] = true
			}
			return res, outcome{summary: fmt.Sprintf("Agenda du %s au %s : %d", from.Format("02/01"), last.Format("02/01"), len(out))}, nil
		},
	}}
}
