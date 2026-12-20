package webapp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FakeFolderStore : FolderStore en mémoire, cloisonné par environnement
// comme FakeStore. L'unicité d'un nom parmi ses frères est garantie sous
// le mutex, comme l'index unique de MongoFolderStore.
type FakeFolderStore struct {
	shared *fakeFolders
	scope  tenancy.Scope
}

type fakeFolders struct {
	mu      sync.Mutex
	folders map[string]Folder // clé : envKey(env, id)
}

// NewFakeFolderStore rend une fake scopée sur tenancy.Local.
func NewFakeFolderStore() *FakeFolderStore {
	return &FakeFolderStore{
		shared: &fakeFolders{folders: map[string]Folder{}},
		scope:  tenancy.Scope{Env: tenancy.Local, Role: tenancy.RoleOwner},
	}
}

func (s *FakeFolderStore) For(scope tenancy.Scope) FolderStore {
	return &FakeFolderStore{shared: s.shared, scope: scope}
}

func (s *FakeFolderStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("webapp: fake folders: %w", err)
	}
	return nil
}

func (s *FakeFolderStore) key(id string) string { return envKey(s.scope.Env, id) }

// sibling (mutex tenu) : un autre dossier de parent portant ce nom.
func (s *FakeFolderStore) sibling(except, parent, name string) bool {
	prefix := string(s.scope.Env) + "\x00"
	key := NameKey(name)
	for k, f := range s.shared.folders {
		if strings.HasPrefix(k, prefix) && f.ID != except && f.ParentID == parent && NameKey(f.Name) == key {
			return true
		}
	}
	return false
}

func (s *FakeFolderStore) CreateFolder(ctx context.Context, f Folder) (Folder, error) {
	if err := s.ensure(); err != nil {
		return Folder{}, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.folders[s.key(f.ID)]; ok {
		return Folder{}, fmt.Errorf("webapp: fake folders: identifiant %s déjà pris", f.ID)
	}
	if s.sibling(f.ID, f.ParentID, f.Name) {
		return Folder{}, ErrFolderExists
	}
	f.Env = s.scope.Env
	f.Version = 1
	s.shared.folders[s.key(f.ID)] = f
	return f, nil
}

func (s *FakeFolderStore) GetFolder(ctx context.Context, id string) (Folder, bool, error) {
	if err := s.ensure(); err != nil {
		return Folder{}, false, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	f, ok := s.shared.folders[s.key(id)]
	return f, ok, nil
}

func (s *FakeFolderStore) ListFolders(ctx context.Context) ([]Folder, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	prefix := string(s.scope.Env) + "\x00"
	var out []Folder
	for k, f := range s.shared.folders {
		if strings.HasPrefix(k, prefix) {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *FakeFolderStore) SetFolderName(ctx context.Context, id, name string) error {
	return s.mutate(id, func(f *Folder) error {
		if s.sibling(id, f.ParentID, name) {
			return ErrFolderExists
		}
		f.Name = name
		return nil
	})
}

func (s *FakeFolderStore) SetFolderParent(ctx context.Context, id, parentID string) error {
	return s.mutate(id, func(f *Folder) error {
		if s.sibling(id, parentID, f.Name) {
			return ErrFolderExists
		}
		f.ParentID = parentID
		return nil
	})
}

func (s *FakeFolderStore) mutate(id string, apply func(*Folder) error) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	f, ok := s.shared.folders[s.key(id)]
	if !ok {
		return ErrFolderNotFound
	}
	if err := apply(&f); err != nil {
		return err
	}
	f.Version++
	s.shared.folders[s.key(id)] = f
	return nil
}

func (s *FakeFolderStore) DeleteFolder(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	if _, ok := s.shared.folders[s.key(id)]; !ok {
		return ErrFolderNotFound
	}
	delete(s.shared.folders, s.key(id))
	return nil
}
