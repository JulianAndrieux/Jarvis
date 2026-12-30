package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Consignes planifiées de l'assistant : la section « Planifiées » de
// l'onglet Assistant (internal/assistant.Scheduler).

func (s *Server) scheduleRoutes(r chi.Router) {
	r.Post("/assistant/schedules", s.handleScheduleCreate)
	r.Get("/assistant/schedules/{id}", s.handleScheduleEdit)
	r.Post("/assistant/schedules/{id}", s.handleScheduleSave)
	r.Post("/assistant/schedules/{id}/toggle", s.handleScheduleToggle)
	r.Post("/assistant/schedules/{id}/run", s.handleScheduleRun)
	r.Post("/assistant/schedules/{id}/delete", s.handleScheduleDelete)
}

func (s *Server) schedulesEnabled(w http.ResponseWriter, r *http.Request) bool {
	if s.Assistant == nil || s.Schedules == nil {
		http.NotFound(w, r)
		return false
	}
	return true
}

// defaultScheduleForm : le formulaire vide — chaque jour à 07:30.
func defaultScheduleForm() templates.AssistantScheduleForm {
	return templates.AssistantScheduleForm{Action: "/assistant/schedules", Kind: string(assistant.FreqDaily), Time: "07:30", Day: "1"}
}

// scheduleFormOf : la consigne, prête à modifier.
func scheduleFormOf(sc assistant.Schedule) templates.AssistantScheduleForm {
	f := templates.AssistantScheduleForm{
		Action: "/assistant/schedules/" + sc.ID, ID: sc.ID, Text: sc.Text,
		Kind: string(sc.Freq.Kind), Time: sc.Freq.HHMM(), Day: "1",
	}
	for _, d := range sc.Freq.Weekdays {
		if d >= 0 && d <= 6 {
			f.Days[d] = true
		}
	}
	if sc.Freq.Day > 0 {
		f.Day = strconv.Itoa(sc.Freq.Day)
	}
	return f
}

// readScheduleForm : la saisie (rendue telle quelle après un refus) et la
// fréquence qu'elle décrit.
func readScheduleForm(r *http.Request, action string) (templates.AssistantScheduleForm, assistant.Frequency, error) {
	r.ParseForm()
	f := templates.AssistantScheduleForm{
		Action: action, Text: r.FormValue("text"), Kind: r.FormValue("kind"),
		Time: r.FormValue("time"), Day: r.FormValue("day"),
	}
	for _, raw := range r.Form["weekday"] {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 6 {
			f.Days[n] = true
		}
	}
	freq, err := assistant.ParseFrequency(f.Kind, f.Time, r.Form["weekday"], f.Day)
	return f, freq, err
}

var runLabels = map[assistant.RunStatus]string{
	assistant.RunOK:       "Réussie",
	assistant.RunError:    "En échec",
	assistant.RunSkipped:  "Sautée",
	assistant.RunDeferred: "Reportée",
}

func scheduleRows(list []assistant.Schedule) []templates.AssistantScheduleRow {
	out := make([]templates.AssistantScheduleRow, 0, len(list))
	for _, sc := range list {
		row := templates.AssistantScheduleRow{ID: sc.ID, Title: sc.Title, Label: sc.Freq.Label(), Active: sc.Active, ConvID: sc.ConversationID}
		if !sc.NextRun.IsZero() {
			row.Next = sc.NextRun.Local().Format("02/01 15:04")
		}
		if r := sc.LastRun; r != nil {
			row.Last, row.LastOK = runLabels[r.Status], r.Status == assistant.RunOK
			if row.Last == "" {
				row.Last = string(r.Status)
			}
			row.LastWhen = r.At.Local().Format("02/01 15:04")
			row.LastError, row.LastErrorFull = firstLine(r.Error, 120), r.Error
		}
		out = append(out, row)
	}
	return out
}

// withSchedules complète la page d'accueil de l'assistant.
func (s *Server) withSchedules(r *http.Request, v *templates.AssistantView) error {
	if s.Schedules == nil {
		return nil
	}
	list, err := s.Schedules.List(r.Context())
	if err != nil {
		return err
	}
	v.SchedulesOn, v.Schedules = true, scheduleRows(list)
	if v.ScheduleForm.Action == "" {
		v.ScheduleForm = defaultScheduleForm()
	}
	return nil
}

func (s *Server) handleScheduleCreate(w http.ResponseWriter, r *http.Request) {
	if !s.schedulesEnabled(w, r) {
		return
	}
	form, freq, err := readScheduleForm(r, "/assistant/schedules")
	if err == nil {
		_, err = s.Schedules.Create(r.Context(), form.Text, freq, true)
	}
	if err != nil {
		form.Error = err.Error()
		v, lerr := s.assistantView(r, "", "")
		if lerr != nil {
			serverError(w, lerr)
			return
		}
		v.ScheduleForm = form
		renderPage(w, r, http.StatusBadRequest, templates.AssistantSettingsPage(v), "assistant settings")
		return
	}
	http.Redirect(w, r, schedulesURL, http.StatusSeeOther)
}

// schedulesURL : la section des consignes planifiées, dans l'onglet
// Paramètres et historique de l'assistant.
const schedulesURL = "/assistant/settings#schedules"

// schedule charge la consigne de l'URL ; false : la réponse (404 ou
// erreur) est déjà écrite.
func (s *Server) schedule(w http.ResponseWriter, r *http.Request) (assistant.Schedule, bool) {
	sc, ok, err := s.Schedules.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return assistant.Schedule{}, false
	}
	if !ok {
		// Introuvable, ou la consigne d'un autre : même réponse.
		http.NotFound(w, r)
		return assistant.Schedule{}, false
	}
	return sc, true
}

func (s *Server) handleScheduleEdit(w http.ResponseWriter, r *http.Request) {
	if !s.schedulesEnabled(w, r) {
		return
	}
	if sc, ok := s.schedule(w, r); ok {
		renderPage(w, r, http.StatusOK, templates.AssistantSchedulePage(scheduleFormOf(sc)), "assistant schedule")
	}
}

func (s *Server) handleScheduleSave(w http.ResponseWriter, r *http.Request) {
	if !s.schedulesEnabled(w, r) {
		return
	}
	sc, ok := s.schedule(w, r)
	if !ok {
		return
	}
	form, freq, err := readScheduleForm(r, "/assistant/schedules/"+sc.ID)
	form.ID = sc.ID
	if err == nil {
		_, err = s.Schedules.Save(r.Context(), sc.ID, form.Text, freq)
	}
	switch {
	case err == nil:
		http.Redirect(w, r, schedulesURL, http.StatusSeeOther)
	case errors.Is(err, assistant.ErrScheduleNotFound):
		http.NotFound(w, r)
	default:
		form.Error = err.Error()
		renderPage(w, r, http.StatusBadRequest, templates.AssistantSchedulePage(form), "assistant schedule")
	}
}

func (s *Server) handleScheduleToggle(w http.ResponseWriter, r *http.Request) {
	if !s.schedulesEnabled(w, r) {
		return
	}
	sc, ok := s.schedule(w, r)
	if !ok {
		return
	}
	if err := s.Schedules.SetActive(r.Context(), sc.ID, !sc.Active); err != nil {
		scheduleError(w, r, err)
		return
	}
	http.Redirect(w, r, schedulesURL, http.StatusSeeOther)
}

func (s *Server) handleScheduleRun(w http.ResponseWriter, r *http.Request) {
	if !s.schedulesEnabled(w, r) {
		return
	}
	convID, err := s.Schedules.RunNow(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		scheduleError(w, r, err)
		return
	}
	http.Redirect(w, r, "/assistant/"+convID, http.StatusSeeOther)
}

func (s *Server) handleScheduleDelete(w http.ResponseWriter, r *http.Request) {
	if !s.schedulesEnabled(w, r) {
		return
	}
	if err := s.Schedules.Delete(r.Context(), chi.URLParam(r, "id")); err != nil {
		scheduleError(w, r, err)
		return
	}
	http.Redirect(w, r, schedulesURL, http.StatusSeeOther)
}

func scheduleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, assistant.ErrScheduleNotFound):
		http.NotFound(w, r)
	case errors.Is(err, assistant.ErrBusy):
		http.Error(w, "une réponse est déjà en préparation dans la conversation de cette consigne", http.StatusConflict)
	default:
		serverError(w, err)
	}
}

// markScheduleSeen : ouvrir la conversation d'une consigne la marque lue
// (la barre latérale ne signale plus son résumé du jour).
func (s *Server) markScheduleSeen(r *http.Request, conv assistant.Conversation) {
	if s.Schedules == nil || conv.ScheduleID == "" {
		return
	}
	if err := s.Schedules.MarkSeen(r.Context(), conv.ScheduleID); err != nil && !errors.Is(err, assistant.ErrScheduleNotFound) {
		log.Printf("jarvisapp: consigne %s : lecture non enregistrée : %v", conv.ScheduleID, err)
	}
}

// scheduleScopeFor : la portée sous laquelle exécuter la consigne d'un
// propriétaire, son rôle relu à chaque fois. Sans comptes (pas
// d'authentification), seule l'identité locale existe ; avec, il faut être
// encore membre de l'environnement, avec un compte actif.
func scheduleScopeFor(mgr *accounts.Manager) func(context.Context, tenancy.EnvID, tenancy.UserID) (tenancy.Scope, bool, error) {
	return func(ctx context.Context, env tenancy.EnvID, user tenancy.UserID) (tenancy.Scope, bool, error) {
		if mgr == nil {
			if env == tenancy.Local && user == tenancy.LocalUser {
				return tenancy.LocalScope(), true, nil
			}
			return tenancy.Scope{}, false, nil
		}
		role, ok, err := mgr.RoleIn(ctx, user, env)
		if err != nil || !ok {
			return tenancy.Scope{}, false, err
		}
		return tenancy.Scope{Env: env, User: user, Role: role}, true, nil
	}
}

// sidebarBriefs : les résumés du jour pas encore lus.
func (s *Server) sidebarBriefs(r *http.Request) []templates.SideItem {
	if s.Schedules == nil {
		return nil
	}
	list, err := s.Schedules.UnreadToday(r.Context(), s.Schedules.Clock())
	if err != nil {
		return nil
	}
	var out []templates.SideItem
	for _, sc := range list {
		if len(out) == sidebarMax {
			break
		}
		out = append(out, templates.SideItem{Href: "/assistant/" + sc.ConversationID, Icon: "☀", Title: sc.Title,
			Detail: sc.LastRun.At.Local().Format("15:04")})
	}
	return out
}
