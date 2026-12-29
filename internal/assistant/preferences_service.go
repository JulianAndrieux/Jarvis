package assistant

import (
	"context"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// preferencesSection : ce que le code ajoute aux consignes quand les
// préférences sont disponibles — la règle des propositions, puis les
// préférences retenues par celui qui pose la question. Une base illisible
// fait répondre sans elles (journalisé) : une préférence manquante ne fait
// rien d'irréversible.
func (s *Service) preferencesSection(base context.Context, scope tenancy.Scope) string {
	if s.Preferences == nil {
		return ""
	}
	out := "\n\n" + PreferenceNotice
	ctx, cancel := context.WithTimeout(base, 15*time.Second)
	defer cancel()
	prefs, err := s.Preferences.For(scope).List(ctx, PreferenceQuery{Status: PreferenceRetained})
	if err != nil {
		s.logf("assistant: préférences illisibles (%v) : réponse sans elles", err)
		return out
	}
	if block := PreferencesBlock(prefs); block != "" {
		out += "\n\n" + block
	}
	return out
}

func (s *Service) prefs(ctx context.Context) (PreferenceStore, error) {
	if s.Preferences == nil {
		return nil, errPreferencesOff
	}
	return s.Preferences.For(s.scope(ctx)), nil
}

// PreferencesEnabled : les préférences sont disponibles.
func (s *Service) PreferencesEnabled() bool { return s.Preferences != nil }

// Proposals : les préférences proposées dans une conversation, pas encore
// retenues ni ignorées.
func (s *Service) Proposals(ctx context.Context, convID string) ([]Preference, error) {
	store, err := s.prefs(ctx)
	if err != nil {
		return nil, err
	}
	return store.List(ctx, PreferenceQuery{Status: PreferenceProposed, ConversationID: convID})
}

// RetainedPreferences : les préférences retenues, la plus ancienne d'abord.
func (s *Service) RetainedPreferences(ctx context.Context) ([]Preference, error) {
	store, err := s.prefs(ctx)
	if err != nil {
		return nil, err
	}
	return store.List(ctx, PreferenceQuery{Status: PreferenceRetained})
}

// proposal : la proposition id de la conversation convID
// (ErrPreferenceNotFound sinon).
func proposal(ctx context.Context, store PreferenceStore, convID, id string) (Preference, error) {
	p, ok, err := store.Get(ctx, id)
	if err != nil {
		return Preference{}, err
	}
	if !ok || p.ConversationID != convID || p.Status != PreferenceProposed {
		return Preference{}, ErrPreferenceNotFound
	}
	return p, nil
}

// RetainPreference : l'utilisateur retient une proposition — elle entre
// dans les consignes à partir de la réponse suivante.
func (s *Service) RetainPreference(ctx context.Context, convID, id string) error {
	store, err := s.prefs(ctx)
	if err != nil {
		return err
	}
	s.prefMu.Lock()
	defer s.prefMu.Unlock()
	p, err := proposal(ctx, store, convID, id)
	if err != nil {
		return err
	}
	kept, err := store.List(ctx, PreferenceQuery{Status: PreferenceRetained})
	if err != nil {
		return err
	}
	if len(kept) >= MaxPreferences {
		return ErrPreferenceLimit
	}
	key := preferenceKey(p.Text)
	for _, k := range kept {
		if preferenceKey(k.Text) == key {
			return ErrPreferenceDuplicate
		}
	}
	return store.Retain(ctx, id, s.now())
}

// IgnorePreference : l'utilisateur écarte une proposition (supprimée).
func (s *Service) IgnorePreference(ctx context.Context, convID, id string) error {
	store, err := s.prefs(ctx)
	if err != nil {
		return err
	}
	if _, err := proposal(ctx, store, convID, id); err != nil {
		return err
	}
	return store.Delete(ctx, id)
}

// UpdatePreference : modifie le texte d'une préférence retenue.
func (s *Service) UpdatePreference(ctx context.Context, id, text string) error {
	store, err := s.prefs(ctx)
	if err != nil {
		return err
	}
	text, err = CleanPreference(text)
	if err != nil {
		return err
	}
	s.prefMu.Lock()
	defer s.prefMu.Unlock()
	kept, err := store.List(ctx, PreferenceQuery{Status: PreferenceRetained})
	if err != nil {
		return err
	}
	found := false
	key := preferenceKey(text)
	for _, k := range kept {
		if k.ID == id {
			found = true
			continue
		}
		if preferenceKey(k.Text) == key {
			return ErrPreferenceDuplicate
		}
	}
	if !found {
		return ErrPreferenceNotFound
	}
	return store.SetText(ctx, id, text, s.now())
}

// DeletePreference : supprime une préférence retenue.
func (s *Service) DeletePreference(ctx context.Context, id string) error {
	store, err := s.prefs(ctx)
	if err != nil {
		return err
	}
	p, ok, err := store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok || p.Status != PreferenceRetained {
		return ErrPreferenceNotFound
	}
	return store.Delete(ctx, id)
}
