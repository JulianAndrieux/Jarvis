package assistant

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FakePreferenceStore : PreferenceStore en mémoire, cloisonné par
// environnement et par user comme MongoPreferenceStore.
type FakePreferenceStore struct {
	shared *fakePreferences
	scope  tenancy.Scope
}

type fakePreferences struct {
	mu    sync.Mutex
	items map[string]Preference
}

// NewFakePreferenceStore rend une fake scopée sur l'identité locale.
func NewFakePreferenceStore() *FakePreferenceStore {
	return &FakePreferenceStore{shared: &fakePreferences{items: map[string]Preference{}}, scope: tenancy.LocalScope()}
}

func (s *FakePreferenceStore) For(scope tenancy.Scope) PreferenceStore {
	return &FakePreferenceStore{shared: s.shared, scope: scope}
}

func (s *FakePreferenceStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("assistant: fake preferences: %w", err)
	}
	return nil
}

func (s *FakePreferenceStore) prefix() string {
	return string(s.scope.Env) + "\x00" + string(s.scope.User) + "\x00"
}

func (s *FakePreferenceStore) key(id string) string { return s.prefix() + id }

func (s *FakePreferenceStore) Create(ctx context.Context, p Preference) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p.Env, p.User = s.scope.Env, s.scope.User
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.items[s.key(p.ID)]; ok {
		return fmt.Errorf("assistant: préférence %s déjà enregistrée", p.ID)
	}
	s.shared.items[s.key(p.ID)] = p
	return nil
}

func (s *FakePreferenceStore) Get(ctx context.Context, id string) (Preference, bool, error) {
	if err := s.ensure(); err != nil {
		return Preference{}, false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	p, ok := s.shared.items[s.key(id)]
	return p, ok, nil
}

func (s *FakePreferenceStore) List(ctx context.Context, q PreferenceQuery) ([]Preference, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	var out []Preference
	for _, p := range s.shared.items {
		if p.Env != s.scope.Env || p.User != s.scope.User {
			continue
		}
		if (q.Status != "" && p.Status != q.Status) || (q.ConversationID != "" && p.ConversationID != q.ConversationID) {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *FakePreferenceStore) Count(ctx context.Context, status PreferenceStatus) (int, error) {
	list, err := s.List(ctx, PreferenceQuery{Status: status})
	return len(list), err
}

// update modifie une préférence au statut from.
func (s *FakePreferenceStore) update(id string, from PreferenceStatus, change func(*Preference)) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	p, ok := s.shared.items[s.key(id)]
	if !ok || p.Status != from {
		return ErrPreferenceNotFound
	}
	change(&p)
	s.shared.items[s.key(id)] = p
	return nil
}

func (s *FakePreferenceStore) Retain(ctx context.Context, id string, at time.Time) error {
	return s.update(id, PreferenceProposed, func(p *Preference) { p.Status, p.UpdatedAt = PreferenceRetained, at })
}

func (s *FakePreferenceStore) SetText(ctx context.Context, id, text string, at time.Time) error {
	return s.update(id, PreferenceRetained, func(p *Preference) { p.Text, p.UpdatedAt = text, at })
}

func (s *FakePreferenceStore) Delete(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.items[s.key(id)]; !ok {
		return ErrPreferenceNotFound
	}
	delete(s.shared.items, s.key(id))
	return nil
}
