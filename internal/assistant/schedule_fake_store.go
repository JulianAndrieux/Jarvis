package assistant

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FakeScheduleStore : ScheduleStore en mémoire, cloisonné par environnement
// et par user comme MongoScheduleStore.
type FakeScheduleStore struct {
	shared *fakeSchedules
	scope  tenancy.Scope
}

type fakeSchedules struct {
	mu    sync.Mutex
	items map[string]Schedule
}

// NewFakeScheduleStore rend une fake scopée sur l'identité locale.
func NewFakeScheduleStore() *FakeScheduleStore {
	return &FakeScheduleStore{shared: &fakeSchedules{items: map[string]Schedule{}}, scope: tenancy.LocalScope()}
}

func (s *FakeScheduleStore) For(scope tenancy.Scope) ScheduleStore {
	return &FakeScheduleStore{shared: s.shared, scope: scope}
}

// Directory : la vue du planificateur (cf. ScheduleDirectory).
func (s *FakeScheduleStore) Directory() ScheduleDirectory { return fakeScheduleDirectory{s.shared} }

func (s *FakeScheduleStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("assistant: fake schedules: %w", err)
	}
	return nil
}

func (s *FakeScheduleStore) key(id string) string {
	return string(s.scope.Env) + "\x00" + string(s.scope.User) + "\x00" + id
}

func notFoundSchedule(id string) error { return fmt.Errorf("%w : %s", ErrScheduleNotFound, id) }

func (s *FakeScheduleStore) mine(sc Schedule) bool {
	return sc.Env == s.scope.Env && sc.User == s.scope.User
}

func (s *FakeScheduleStore) CreateSchedule(ctx context.Context, sc Schedule) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.items[s.key(sc.ID)]; ok {
		return fmt.Errorf("assistant: consigne %s déjà créée", sc.ID)
	}
	n := 0
	for _, it := range s.shared.items {
		if s.mine(it) {
			n++
		}
	}
	if n >= MaxSchedulesPerUser {
		return ErrTooManySchedules
	}
	sc.Env, sc.User = s.scope.Env, s.scope.User
	s.shared.items[s.key(sc.ID)] = normalizeSchedule(sc)
	return nil
}

func (s *FakeScheduleStore) GetSchedule(ctx context.Context, id string) (Schedule, bool, error) {
	if err := s.ensure(); err != nil {
		return Schedule{}, false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	sc, ok := s.shared.items[s.key(id)]
	if !ok {
		return Schedule{}, false, nil
	}
	return normalizeSchedule(sc), true, nil
}

func (s *FakeScheduleStore) ListSchedules(ctx context.Context) ([]Schedule, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	var out []Schedule
	for _, sc := range s.shared.items {
		if s.mine(sc) {
			out = append(out, normalizeSchedule(sc))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// update applique f à la consigne id, sous le verrou.
func (s *FakeScheduleStore) update(id string, f func(*Schedule)) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	sc, ok := s.shared.items[s.key(id)]
	if !ok {
		return notFoundSchedule(id)
	}
	f(&sc)
	s.shared.items[s.key(id)] = normalizeSchedule(sc)
	return nil
}

func (s *FakeScheduleStore) UpdateSchedule(ctx context.Context, in Schedule) error {
	return s.update(in.ID, func(sc *Schedule) {
		sc.Text, sc.Title, sc.Freq, sc.Active = in.Text, in.Title, in.Freq, in.Active
		sc.NextRun, sc.RetrySlot, sc.UpdatedAt = in.NextRun, in.RetrySlot, in.UpdatedAt
	})
}

func (s *FakeScheduleStore) DeleteSchedule(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.items[s.key(id)]; !ok {
		return notFoundSchedule(id)
	}
	delete(s.shared.items, s.key(id))
	return nil
}

func (s *FakeScheduleStore) Claim(ctx context.Context, id string, expect, next, retrySlot time.Time) (bool, error) {
	if err := s.ensure(); err != nil {
		return false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	sc, ok := s.shared.items[s.key(id)]
	if !ok || !sc.NextRun.Equal(storedTime(expect)) {
		return false, nil
	}
	sc.NextRun, sc.RetrySlot = next, retrySlot
	s.shared.items[s.key(id)] = normalizeSchedule(sc)
	return true, nil
}

func (s *FakeScheduleStore) SetLastRun(ctx context.Context, id string, run ScheduleRun) error {
	return s.update(id, func(sc *Schedule) { sc.LastRun = &run })
}

func (s *FakeScheduleStore) SetConversation(ctx context.Context, id, conversationID string) error {
	return s.update(id, func(sc *Schedule) { sc.ConversationID = conversationID })
}

func (s *FakeScheduleStore) MarkSeen(ctx context.Context, id string, at time.Time) error {
	return s.update(id, func(sc *Schedule) { sc.SeenAt = at })
}

type fakeScheduleDirectory struct{ shared *fakeSchedules }

func (d fakeScheduleDirectory) Due(ctx context.Context, now time.Time) ([]ScheduleRef, error) {
	d.shared.mu.Lock()
	defer d.shared.mu.Unlock()
	var out []ScheduleRef
	for _, sc := range d.shared.items {
		if sc.Active && !sc.NextRun.IsZero() && !sc.NextRun.After(now) {
			out = append(out, ScheduleRef{Env: sc.Env, User: sc.User, ID: sc.ID, NextRun: sc.NextRun})
		}
	}
	sortRefs(out)
	return out, nil
}

// sortRefs : la plus anciennement échue d'abord.
func sortRefs(refs []ScheduleRef) {
	sort.SliceStable(refs, func(i, j int) bool {
		if !refs[i].NextRun.Equal(refs[j].NextRun) {
			return refs[i].NextRun.Before(refs[j].NextRun)
		}
		return refs[i].ID < refs[j].ID
	})
}
