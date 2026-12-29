package main

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Agenda (ticket « Agenda ») : les agendas ICS configurés, lus en mémoire
// par calendar.Service. L'agenda est celui du propriétaire de l'instance :
// il n'est montré qu'à une portée propriétaire (barre latérale, réglages,
// fiche d'une tâche, outil de l'assistant).

func (s *Server) calendarRoutes(r chi.Router) {
	r.Get("/calendar/settings", s.handleCalendarSettings)
	r.Post("/calendar/settings", s.handleCalendarSettingsSave)
}

// calendarVisible : un agenda configuré, et la portée est celle du
// propriétaire.
func (s *Server) calendarVisible(ctx context.Context) bool {
	if s.Calendar == nil {
		return false
	}
	sc, ok := tenancy.FromContext(ctx)
	if !ok || !sc.IsOwner() {
		return false
	}
	return s.Calendar.Configured()
}

// calendarLink : la page de réglages de l'agenda est accessible (agenda
// activé, portée du propriétaire), configuré ou non.
func (s *Server) calendarLink(r *http.Request) bool {
	return s.Calendar != nil && scopeOf(r).IsOwner()
}

// calendarAllowed : réponse déjà écrite si l'agenda est désactivé (503) ou
// si la portée n'est pas celle du propriétaire (403).
func (s *Server) calendarAllowed(w http.ResponseWriter, r *http.Request) bool {
	if s.Calendar == nil {
		http.Error(w, "agenda désactivé (--calendar-config vide)", http.StatusServiceUnavailable)
		return false
	}
	if !scopeOf(r).IsOwner() {
		http.Error(w, "l'agenda est réservé au propriétaire de Jarvis", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Server) calendarSettingsView(errMsg, name string) templates.CalendarSettingsView {
	st := s.Calendar.Status()
	v := templates.CalendarSettingsView{Error: errMsg, Name: name, ConfigError: st.Error}
	for _, src := range st.Sources {
		sv := templates.CalendarSourceView{Name: src.Name, Masked: src.Masked, Error: src.Error, Events: src.Events,
			Skipped: src.Skipped, Unsupported: src.Unsupported}
		if !src.LastOK.IsZero() {
			sv.LastOK = src.LastOK.Local().Format("02/01 15:04")
		}
		v.Sources = append(v.Sources, sv)
	}
	return v
}

func (s *Server) handleCalendarSettings(w http.ResponseWriter, r *http.Request) {
	if !s.calendarAllowed(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	renderPage(w, r, http.StatusOK, templates.CalendarSettingsPage(s.calendarSettingsView("", "")), "calendar settings")
}

// handleCalendarSettingsSave : ajouter (action=add, name, url) ou retirer
// (action=remove, index) un agenda. L'adresse saisie n'est jamais renvoyée
// à la page, même refusée.
func (s *Server) handleCalendarSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !s.calendarAllowed(w, r) {
		return
	}
	var err error
	name := r.FormValue("name")
	switch r.FormValue("action") {
	case "add":
		err = s.Calendar.AddSource(r.Context(), name, r.FormValue("url"))
	case "remove":
		i, perr := strconv.Atoi(r.FormValue("index"))
		if perr != nil {
			i = -1
		}
		err = s.Calendar.RemoveSource(r.Context(), i)
		name = ""
	default:
		http.Error(w, "action inconnue", http.StatusBadRequest)
		return
	}
	if err != nil {
		renderPage(w, r, http.StatusUnprocessableEntity, templates.CalendarSettingsPage(s.calendarSettingsView(err.Error(), name)), "calendar settings")
		return
	}
	http.Redirect(w, r, "/calendar/settings", http.StatusSeeOther)
}

// sidebarCalendar : le bloc « Aujourd'hui / demain » de la barre ; nil si
// l'agenda n'est pas visible.
func (s *Server) sidebarCalendar(r *http.Request, now time.Time) ([]templates.SideItem, bool) {
	if !s.calendarVisible(r.Context()) {
		return nil, false
	}
	start := dayStart(now)
	return buildCalendarItems(now, s.Calendar.Between(start, start.AddDate(0, 0, 2))), true
}

func dayStart(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// buildCalendarItems : les événements pas encore finis d'aujourd'hui, puis
// ceux de demain (sidebarMax au plus) ; les journées entières d'abord.
func buildCalendarItems(now time.Time, events []calendar.Event) []templates.SideItem {
	today := dayStart(now)
	tomorrow := today.AddDate(0, 0, 1)
	after := today.AddDate(0, 0, 2)
	type entry struct {
		day    int
		allDay bool
		start  time.Time
		item   templates.SideItem
	}
	var list []entry
	for _, e := range events {
		end := e.End
		if !end.After(e.Start) {
			end = e.Start.Add(time.Minute)
		}
		if !end.After(now) || !e.Start.Before(after) {
			continue
		}
		day, label := 0, "aujourd'hui"
		if !e.Start.Before(tomorrow) {
			day, label = 1, "demain"
		}
		detail := label + " " + e.Start.Local().Format("15:04")
		if e.AllDay {
			detail = label + " · toute la journée"
		}
		list = append(list, entry{day: day, allDay: e.AllDay, start: e.Start,
			item: templates.SideItem{Href: "/calendar/settings", Icon: "📅", Title: e.Title, Detail: detail, Full: e.Location}})
	}
	// Jour, journées entières d'abord, puis heure.
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.day != b.day {
			return a.day < b.day
		}
		if a.allDay != b.allDay {
			return a.allDay
		}
		return a.start.Before(b.start)
	})
	var out []templates.SideItem
	for _, e := range list {
		if len(out) == sidebarMax {
			break
		}
		out = append(out, e.item)
	}
	return out
}

// taskAgenda : les événements de l'agenda le jour d'échéance d'une tâche
// (nil sans échéance, ou si l'agenda n'est pas visible).
func (s *Server) taskAgenda(ctx context.Context, due string) []templates.SideItem {
	if due == "" || !s.calendarVisible(ctx) {
		return nil
	}
	day, err := time.ParseInLocation("2006-01-02", due, time.Local)
	if err != nil {
		return nil
	}
	var out []templates.SideItem
	for _, e := range s.Calendar.Between(day, day.AddDate(0, 0, 1)) {
		detail := "toute la journée"
		if !e.AllDay {
			detail = e.Start.Local().Format("15:04")
			if e.End.After(e.Start) {
				detail += "–" + e.End.Local().Format("15:04")
			}
		}
		out = append(out, templates.SideItem{Icon: "📅", Title: e.Title, Detail: detail, Full: e.Location})
	}
	return out
}
