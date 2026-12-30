// Package calendar lit des agendas au format iCalendar (RFC 5545) — par
// exemple l'« adresse secrète au format iCal » d'un agenda Google — en
// lecture seule, et développe leurs événements récurrents sur une fenêtre.
// Bibliothèque standard seule.
package calendar

import (
	"sort"
	"time"
)

// VEvent : un événement tel qu'écrit dans l'agenda (une série, une
// occurrence modifiée, ou un événement simple).
type VEvent struct {
	UID         string
	Summary     string
	Location    string
	Description string
	// Status : CONFIRMED, TENTATIVE, CANCELLED (vide : non précisé).
	Status string
	Start  time.Time
	// End : fin exclusive (zéro : déduite de Duration, ou d'un jour pour un
	// événement sur la journée, ou nulle).
	End    time.Time
	AllDay bool
	// Duration : DURATION, si l'agenda la donne à la place de DTEND.
	Duration    time.Duration
	hasDuration bool
	// Rule : la récurrence ; nil sans RRULE ou si elle n'est pas prise en
	// charge (Unsupported dit alors laquelle — seule la première
	// occurrence est gardée).
	Rule        *RRule
	Unsupported string
	ExDates     []time.Time
	// RecurrenceID : pour une occurrence modifiée, le début d'origine de
	// l'occurrence qu'elle remplace.
	RecurrenceID time.Time

	rruleRaw string
}

// Event : une occurrence datée, prête à afficher.
type Event struct {
	UID         string
	Title       string
	Location    string
	Description string
	// Calendar : le nom de l'agenda d'où vient l'événement.
	Calendar string
	Start    time.Time
	End      time.Time
	AllDay   bool
}

// finish : fin et récurrence déduites, une fois toutes les propriétés lues.
func (e *VEvent) finish(loc *time.Location) {
	if e.rruleRaw != "" {
		if r, err := ParseRRule(e.rruleRaw, loc); err == nil {
			e.Rule = &r
		} else {
			e.Unsupported = e.rruleRaw
		}
	}
	if !e.End.IsZero() && !e.End.After(e.Start) {
		e.End = time.Time{}
	}
	if e.End.IsZero() {
		switch {
		case e.hasDuration:
			e.End = e.Start.Add(e.Duration)
		case e.AllDay:
			e.End = e.Start.AddDate(0, 0, 1)
		default:
			e.End = e.Start
		}
	}
}

// length : durée d'une occurrence — en jours pour un événement sur la
// journée (une journée de changement d'heure dure 23 ou 25 h).
func (e VEvent) length() (days int, d time.Duration) {
	if e.AllDay {
		return daysBetween(civilOf(e.Start), civilOf(e.End)), 0
	}
	return 0, e.End.Sub(e.Start)
}

func (e VEvent) endOf(start time.Time) time.Time {
	days, d := e.length()
	if e.AllDay {
		return start.AddDate(0, 0, days)
	}
	return start.Add(d)
}

func (e VEvent) event(start time.Time, name string) Event {
	return Event{UID: e.UID, Title: e.Summary, Location: e.Location, Description: e.Description,
		Calendar: name, Start: start, End: e.endOf(start), AllDay: e.AllDay}
}

// sameOccurrence : deux débuts désignent la même occurrence (au jour près
// pour un événement sur la journée).
func sameOccurrence(a, b time.Time, allDay bool) bool {
	if allDay {
		return civilOf(a) == civilOf(b)
	}
	return a.Equal(b)
}

// Expand rend les occurrences qui chevauchent [from, to), triées par
// début : récurrences développées, EXDATE retirées, occurrences modifiées
// (RECURRENCE-ID) mises à la place de l'originale, événements annulés
// absents.
func Expand(vevents []VEvent, calendarName string, from, to time.Time) []Event {
	overrides := map[string][]VEvent{}
	for _, e := range vevents {
		if !e.RecurrenceID.IsZero() && e.UID != "" {
			overrides[e.UID] = append(overrides[e.UID], e)
		}
	}
	var out []Event
	add := func(ev Event) {
		if ev.Start.Before(to) && (ev.End.After(from) || !ev.Start.Before(from) && !ev.End.After(ev.Start)) {
			out = append(out, ev)
		}
	}
	for _, e := range vevents {
		if !e.RecurrenceID.IsZero() && e.UID != "" {
			continue // traitée avec sa série
		}
		if e.Status == "CANCELLED" {
			continue
		}
		starts := []time.Time{e.Start}
		if e.Rule != nil {
			_, d := e.length()
			if e.AllDay {
				days, _ := e.length()
				d = time.Duration(days) * 25 * time.Hour
			}
			// Une occurrence déplacée hors de la fenêtre peut y venir (et
			// inversement) : la série est développée un peu plus large.
			starts = e.Rule.Occurrences(e.Start, e.AllDay, d, from.AddDate(0, 0, -31), to.AddDate(0, 0, 31))
		}
	next:
		for _, s := range starts {
			for _, x := range e.ExDates {
				if sameOccurrence(s, x, e.AllDay) {
					continue next
				}
			}
			for _, o := range overrides[e.UID] {
				if sameOccurrence(s, o.RecurrenceID, e.AllDay) {
					continue next
				}
			}
			add(e.event(s, calendarName))
		}
	}
	for _, list := range overrides {
		for _, o := range list {
			if o.Status == "CANCELLED" {
				continue
			}
			add(o.event(o.Start, calendarName))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Title < out[j].Title
	})
	return out
}
