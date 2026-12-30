package main

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
)

// Ticket « Assistant : retenir mes préférences » : l'assistant propose une
// préférence sous sa réponse ; elle n'entre dans ses consignes que si
// l'utilisateur la retient. Les retenues se modifient et se suppriment
// depuis l'onglet Assistant.

// prefsEnabled : l'assistant et ses préférences sont disponibles (404
// sinon).
func (s *Server) prefsEnabled(w http.ResponseWriter, r *http.Request) bool {
	if !s.assistantEnabled(w, r) {
		return false
	}
	if !s.Assistant.PreferencesEnabled() {
		http.NotFound(w, r)
		return false
	}
	return true
}

// withPreferences : la section « Préférences retenues » de la page.
func (s *Server) withPreferences(r *http.Request, v *templates.AssistantView) error {
	if !s.Assistant.PreferencesEnabled() {
		return nil
	}
	list, err := s.Assistant.RetainedPreferences(r.Context())
	if err != nil {
		return err
	}
	v.PreferencesOn, v.PreferenceMax, v.PreferenceChars = true, assistant.MaxPreferences, assistant.MaxPreferenceChars
	for _, p := range list {
		v.Preferences = append(v.Preferences, templates.AssistantPreferenceRow{
			ID: p.ID, Text: p.Text, When: p.UpdatedAt.Local().Format("02/01/2006"),
		})
	}
	return nil
}

// attachProposals rattache chaque proposition à la réponse qui l'a faite.
func attachProposals(t *templates.AssistantThread, props []assistant.Preference) {
	for i := range t.Messages {
		m := &t.Messages[i]
		if m.User || m.ReplyID == "" {
			continue
		}
		for _, p := range props {
			if p.ReplyID == m.ReplyID {
				m.Proposals = append(m.Proposals, templates.AssistantProposal{ID: p.ID, Text: p.Text})
			}
		}
	}
}

// preferenceAction : Retenir ou Ignorer une proposition de la conversation
// de l'URL. Une proposition d'une autre conversation (ou d'un autre user)
// répond 404 ; un refus (limite, doublon) réaffiche la conversation avec la
// raison.
func (s *Server) preferenceAction(w http.ResponseWriter, r *http.Request, act func(convID, id string) error) {
	if !s.prefsEnabled(w, r) {
		return
	}
	convID, id := chi.URLParam(r, "id"), chi.URLParam(r, "pref")
	err := act(convID, id)
	switch {
	case err == nil:
		http.Redirect(w, r, "/assistant/"+convID, http.StatusSeeOther)
	case errors.Is(err, assistant.ErrPreferenceNotFound):
		http.NotFound(w, r)
	case errors.Is(err, assistant.ErrPreferenceLimit), errors.Is(err, assistant.ErrPreferenceDuplicate):
		conv, ok, gerr := s.Assistant.Get(r.Context(), convID)
		if gerr != nil {
			serverError(w, gerr)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if t, ok := s.threadWithPending(w, r, conv, nil); ok {
			t.PreferenceError = err.Error()
			renderPage(w, r, http.StatusConflict, templates.AssistantConversationPage(t), "assistant conversation")
		}
	default:
		serverError(w, err)
	}
}

func (s *Server) handleAssistantPreferenceRetain(w http.ResponseWriter, r *http.Request) {
	s.preferenceAction(w, r, func(convID, id string) error { return s.Assistant.RetainPreference(r.Context(), convID, id) })
}

func (s *Server) handleAssistantPreferenceIgnore(w http.ResponseWriter, r *http.Request) {
	s.preferenceAction(w, r, func(convID, id string) error { return s.Assistant.IgnorePreference(r.Context(), convID, id) })
}

// preferenceEdit : modifier ou supprimer une préférence retenue ; un texte
// refusé réaffiche la page Assistant avec la raison (400).
func (s *Server) preferenceEdit(w http.ResponseWriter, r *http.Request, act func(id string) error) {
	if !s.prefsEnabled(w, r) {
		return
	}
	err := act(chi.URLParam(r, "pref"))
	switch {
	case err == nil:
		http.Redirect(w, r, "/assistant/settings#preferences", http.StatusSeeOther)
	case errors.Is(err, assistant.ErrPreferenceNotFound):
		http.NotFound(w, r)
	case errors.Is(err, assistant.ErrPreferenceEmpty), errors.Is(err, assistant.ErrPreferenceTooLong), errors.Is(err, assistant.ErrPreferenceDuplicate):
		v, verr := s.assistantView(r, "", "")
		if verr != nil {
			serverError(w, verr)
			return
		}
		v.PreferenceError = err.Error()
		renderPage(w, r, http.StatusBadRequest, templates.AssistantSettingsPage(v), "assistant settings")
	default:
		serverError(w, err)
	}
}

func (s *Server) handleAssistantPreferenceUpdate(w http.ResponseWriter, r *http.Request) {
	s.preferenceEdit(w, r, func(id string) error { return s.Assistant.UpdatePreference(r.Context(), id, r.FormValue("text")) })
}

func (s *Server) handleAssistantPreferenceDelete(w http.ResponseWriter, r *http.Request) {
	s.preferenceEdit(w, r, func(id string) error { return s.Assistant.DeletePreference(r.Context(), id) })
}
