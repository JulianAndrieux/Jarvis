package assistant

import (
	"context"
	"fmt"
	"sync"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FakeSettingsStore : SettingsStore en mémoire, cloisonné par environnement
// et par user comme MongoSettingsStore.
type FakeSettingsStore struct {
	shared *fakeSettings
	scope  tenancy.Scope
}

type fakeSettings struct {
	mu    sync.Mutex
	items map[string]Settings
}

// NewFakeSettingsStore rend une fake scopée sur l'identité locale.
func NewFakeSettingsStore() *FakeSettingsStore {
	return &FakeSettingsStore{shared: &fakeSettings{items: map[string]Settings{}}, scope: tenancy.LocalScope()}
}

func (s *FakeSettingsStore) For(scope tenancy.Scope) SettingsStore {
	return &FakeSettingsStore{shared: s.shared, scope: scope}
}

func (s *FakeSettingsStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("assistant: fake settings: %w", err)
	}
	return nil
}

func (s *FakeSettingsStore) key() string { return string(s.scope.Env) + "\x00" + string(s.scope.User) }

func (s *FakeSettingsStore) Get(ctx context.Context) (Settings, bool, error) {
	if err := s.ensure(); err != nil {
		return Settings{}, false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	v, ok := s.shared.items[s.key()]
	return v, ok, nil
}

func (s *FakeSettingsStore) Set(ctx context.Context, v Settings) error {
	if err := s.ensure(); err != nil {
		return err
	}
	v.Env, v.User = s.scope.Env, s.scope.User
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	s.shared.items[s.key()] = v
	return nil
}
