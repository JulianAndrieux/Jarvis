package notify

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FakeStore : Store en mémoire, cloisonné comme MongoStore.
type FakeStore struct {
	shared *fakeShared
	scope  tenancy.Scope
}

type fakeShared struct {
	mu       sync.Mutex
	events   []Event
	settings map[string]Settings
}

// NewFakeStore rend une fake scopée sur l'identité locale.
func NewFakeStore() *FakeStore {
	return &FakeStore{shared: &fakeShared{settings: map[string]Settings{}}, scope: tenancy.LocalScope()}
}

func (s *FakeStore) For(scope tenancy.Scope) Store { return &FakeStore{shared: s.shared, scope: scope} }

func (s *FakeStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("notify: fake: %w", err)
	}
	return nil
}

func (s *FakeStore) Add(ctx context.Context, e Event) (Event, error) {
	if err := s.ensure(); err != nil {
		return Event{}, err
	}
	e = prepare(e, s.scope.Env)
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	s.shared.events = append(s.shared.events, e)
	return e, nil
}

func (s *FakeStore) visible(since time.Time) []Event {
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	var out []Event
	for _, e := range s.shared.events {
		if e.VisibleTo(s.scope) && !e.At.Before(since) {
			out = append(out, e)
		}
	}
	sortAsc(out)
	return out
}

func (s *FakeStore) Since(ctx context.Context, since time.Time, limit int) ([]Event, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	out := s.visible(since)
	if n := clampLimit(limit); len(out) > n {
		out = out[:n]
	}
	return out, nil
}

func (s *FakeStore) Recent(ctx context.Context, limit int) ([]Event, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	out := s.visible(time.Time{})
	slices.Reverse(out)
	if n := clampLimit(limit); len(out) > n {
		out = out[:n]
	}
	return out, nil
}

func (s *FakeStore) key() string { return string(s.scope.Env) + "\x00" + string(s.scope.User) }

func (s *FakeStore) Settings(ctx context.Context) (Settings, bool, error) {
	if err := s.ensure(); err != nil {
		return Settings{}, false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	v, ok := s.shared.settings[s.key()]
	v.Disabled = slices.Clone(v.Disabled)
	return v, ok, nil
}

func (s *FakeStore) SetSettings(ctx context.Context, v Settings) error {
	if err := s.ensure(); err != nil {
		return err
	}
	v.Env, v.User = s.scope.Env, s.scope.User
	v.Disabled = slices.Clone(v.Disabled)
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	s.shared.settings[s.key()] = v
	return nil
}
