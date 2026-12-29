package projects

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Service : les opérations de l'interface et de l'assistant sur les
// projets. Même forme que notes.Service : journal, changeset, portée.
type Service struct {
	Store Store
	// Changes journalise les modifications faites par un humain.
	Changes *changes.Recorder
	// Staged et Stager, s'ils sont donnés, mettent rattachements,
	// détachements et champs texte en attente dans le changeset du user.
	Staged changes.ChangesetStore
	Stager *changes.Stager
	// DefaultScope : la portée quand le contexte n'en porte pas.
	DefaultScope tenancy.Scope
	Now          func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) scope(ctx context.Context) tenancy.Scope {
	scope, ok := tenancy.FromContext(ctx)
	if !ok {
		scope = s.DefaultScope
		if scope.Env == "" {
			scope = tenancy.Scope{Env: tenancy.Local, Role: tenancy.RoleOwner}
		}
	}
	return scope
}

// db : la persistance vue depuis la portée de l'opération (overlay du
// changeset pour une session, base directe pour le travail de fond).
func (s *Service) db(ctx context.Context) Store {
	scope := s.scope(ctx)
	if s.Staged != nil && s.Stager != nil && !scope.Background() {
		return NewOverlay(s.Store, s.Staged, s.Stager, scope)
	}
	return s.Store.For(scope)
}

// DB : la persistance vue depuis la portée de cette requête (lectures de
// l'interface et de l'assistant).
func (s *Service) DB(ctx context.Context) Store { return s.db(ctx) }

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("projets: identifiant : %w", err)
	}
	return hex.EncodeToString(b), nil
}

// clean nettoie et vérifie les champs texte d'un projet.
func clean(name, description, instructions string) (string, string, string, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	instructions = strings.TrimSpace(instructions)
	if name == "" {
		return "", "", "", ErrInvalidName
	}
	for _, c := range []struct {
		label string
		v     string
		max   int
	}{{"le nom", name, MaxName}, {"la description", description, MaxDescription}, {"les consignes", instructions, MaxInstructions}} {
		if n := len([]rune(c.v)); n > c.max {
			return "", "", "", fmt.Errorf("%w : %s dépasse %d caractères (%d)", ErrTooLong, c.label, c.max, n)
		}
	}
	return name, description, instructions, nil
}

// Create crée un projet — une action, immédiate même avec un changeset.
func (s *Service) Create(ctx context.Context, name, description, instructions string) (Project, error) {
	name, description, instructions, err := clean(name, description, instructions)
	if err != nil {
		return Project{}, err
	}
	id, err := newID()
	if err != nil {
		return Project{}, err
	}
	now := s.now()
	p := Project{ID: id, Name: name, Description: description, Instructions: instructions,
		CreatedAt: now, UpdatedAt: now, CreatedBy: s.scope(ctx).User, Version: 1}
	if err := s.db(ctx).CreateProject(ctx, p); err != nil {
		return Project{}, err
	}
	p.Env = s.scope(ctx).Env
	s.Changes.Record(ctx, projectOp(p, changes.Create))
	return p, nil
}

func (s *Service) Get(ctx context.Context, id string) (Project, bool, error) {
	return s.db(ctx).GetProject(ctx, id)
}

func (s *Service) List(ctx context.Context) ([]Project, error) {
	return s.db(ctx).ListProjects(ctx)
}

func (s *Service) mustGet(ctx context.Context, db Store, id string) (Project, error) {
	p, ok, err := db.GetProject(ctx, id)
	if err != nil {
		return Project{}, err
	}
	if !ok {
		return Project{}, fmt.Errorf("%w : projet %s", ErrNotFound, id)
	}
	return p, nil
}

// Save enregistre les champs texte : une opération par champ réellement
// modifié (en attente dans le changeset s'il y en a un).
func (s *Service) Save(ctx context.Context, id, name, description, instructions string) (Project, error) {
	name, description, instructions, err := clean(name, description, instructions)
	if err != nil {
		return Project{}, err
	}
	db := s.db(ctx)
	p, err := s.mustGet(ctx, db, id)
	if err != nil {
		return Project{}, err
	}
	want := Project{Name: name, Description: description, Instructions: instructions}
	now := s.now()
	for _, f := range Fields {
		before, after := p.Get(f), want.Get(f)
		if before == after {
			continue
		}
		if err := db.SetProjectText(ctx, id, f, after, now); err != nil {
			return Project{}, err
		}
		s.Changes.Record(ctx, projectFieldOp(p, f, before, after))
	}
	return s.mustGet(ctx, db, id)
}

// Delete supprime un projet et ses rattachements — jamais les éléments.
func (s *Service) Delete(ctx context.Context, id string) error {
	db := s.db(ctx)
	p, err := s.mustGet(ctx, db, id)
	if err != nil {
		return err
	}
	if err := db.DeleteProject(ctx, id); err != nil {
		return err
	}
	s.Changes.Record(ctx, projectOp(p, changes.Delete))
	return nil
}

// Attach rattache un élément à un projet. label : le libellé de l'élément,
// gardé pour l'afficher s'il est supprimé ensuite.
func (s *Service) Attach(ctx context.Context, projectID string, kind LinkKind, target, label string) error {
	if !ValidKind(kind) {
		return fmt.Errorf("%w : %q", ErrInvalidKind, kind)
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("projets: élément invalide %q", target)
	}
	db := s.db(ctx)
	p, err := s.mustGet(ctx, db, projectID)
	if err != nil {
		return err
	}
	l := Link{ID: LinkID(projectID, kind, target), ProjectID: projectID, Kind: kind, Target: target,
		Label: strings.TrimSpace(label), CreatedAt: s.now(), CreatedBy: s.scope(ctx).User}
	if err := db.AddLink(ctx, l); err != nil {
		return err
	}
	s.Changes.Record(ctx, linkOp(p, l, changes.Create))
	return nil
}

// Detach détache un élément d'un projet.
func (s *Service) Detach(ctx context.Context, projectID string, kind LinkKind, target string) error {
	db := s.db(ctx)
	links, err := db.ListLinks(ctx, LinkQuery{ProjectID: projectID, Kind: kind, Target: target})
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return fmt.Errorf("%w : rattachement %s", ErrNotFound, LinkID(projectID, kind, target))
	}
	p, _, err := db.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	if err := db.RemoveLink(ctx, projectID, kind, target); err != nil {
		return err
	}
	s.Changes.Record(ctx, linkOp(p, links[0], changes.Delete))
	return nil
}

// Links : les éléments rattachés à un projet, le plus récent d'abord.
func (s *Service) Links(ctx context.Context, projectID string) ([]Link, error) {
	return s.db(ctx).ListLinks(ctx, LinkQuery{ProjectID: projectID})
}

// ProjectsOf : les projets auxquels un élément est rattaché, par nom.
func (s *Service) ProjectsOf(ctx context.Context, kind LinkKind, target string) ([]Project, error) {
	db := s.db(ctx)
	links, err := db.ListLinks(ctx, LinkQuery{Kind: kind, Target: target})
	if err != nil {
		return nil, err
	}
	out := []Project{}
	for _, l := range links {
		p, ok, err := db.GetProject(ctx, l.ProjectID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, p)
		}
	}
	SortProjects(out)
	return out, nil
}
