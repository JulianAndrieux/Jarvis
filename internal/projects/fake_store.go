package projects

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FakeStore : Store en mémoire, cloisonné par environnement comme
// MongoStore.
type FakeStore struct {
	shared *fakeShared
	scope  tenancy.Scope
}

type fakeShared struct {
	mu       sync.Mutex
	projects map[string]Project // clé : env + "\x00" + id
	links    map[string]Link    // clé : env + "\x00" + LinkID
}

// NewFakeStore rend une fake scopée sur tenancy.Local.
func NewFakeStore() *FakeStore {
	return &FakeStore{shared: &fakeShared{projects: map[string]Project{}, links: map[string]Link{}}, scope: tenancy.System(tenancy.Local)}
}

func (s *FakeStore) For(scope tenancy.Scope) Store { return &FakeStore{shared: s.shared, scope: scope} }

func (s *FakeStore) key(id string) string { return string(s.scope.Env) + "\x00" + id }

func (s *FakeStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("projets: fake store: %w", err)
	}
	return nil
}

func (s *FakeStore) CreateProject(ctx context.Context, p Project) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.projects[s.key(p.ID)]; ok {
		return fmt.Errorf("projets: le projet %s existe déjà", p.ID)
	}
	p.Env = s.scope.Env
	if p.Version < 1 {
		p.Version = 1
	}
	s.shared.projects[s.key(p.ID)] = p
	return nil
}

func (s *FakeStore) GetProject(ctx context.Context, id string) (Project, bool, error) {
	if err := s.ensure(); err != nil {
		return Project{}, false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	p, ok := s.shared.projects[s.key(id)]
	return p, ok, nil
}

func (s *FakeStore) ListProjects(ctx context.Context) ([]Project, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	out := []Project{}
	for _, p := range s.shared.projects {
		if p.Env == s.scope.Env {
			out = append(out, p)
		}
	}
	SortProjects(out)
	return out, nil
}

func (s *FakeStore) SetProjectText(ctx context.Context, id string, f Field, value string, at time.Time) error {
	if err := s.ensure(); err != nil {
		return err
	}
	if !ValidField(f) {
		return fmt.Errorf("%w : %s", ErrInvalidField, f)
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	p, ok := s.shared.projects[s.key(id)]
	if !ok {
		return fmt.Errorf("%w : projet %s", ErrNotFound, id)
	}
	p.set(f, value)
	p.UpdatedAt = at
	p.Version++
	s.shared.projects[s.key(id)] = p
	return nil
}

func (s *FakeStore) DeleteProject(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.projects[s.key(id)]; !ok {
		return fmt.Errorf("%w : projet %s", ErrNotFound, id)
	}
	delete(s.shared.projects, s.key(id))
	for k, l := range s.shared.links {
		if l.Env == s.scope.Env && l.ProjectID == id {
			delete(s.shared.links, k)
		}
	}
	return nil
}

func (s *FakeStore) AddLink(ctx context.Context, l Link) error {
	if err := s.ensure(); err != nil {
		return err
	}
	l.ID = LinkID(l.ProjectID, l.Kind, l.Target)
	l.Env = s.scope.Env
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.links[s.key(l.ID)]; ok {
		return fmt.Errorf("%w : %s", ErrLinkExists, l.ID)
	}
	s.shared.links[s.key(l.ID)] = l
	return nil
}

func (s *FakeStore) RemoveLink(ctx context.Context, projectID string, kind LinkKind, target string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	id := LinkID(projectID, kind, target)
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.links[s.key(id)]; !ok {
		return fmt.Errorf("%w : rattachement %s", ErrNotFound, id)
	}
	delete(s.shared.links, s.key(id))
	return nil
}

func (s *FakeStore) ListLinks(ctx context.Context, q LinkQuery) ([]Link, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	out := []Link{}
	for _, l := range s.shared.links {
		if l.Env == s.scope.Env && q.Matches(l) {
			out = append(out, l)
		}
	}
	SortLinks(out)
	return out, nil
}
