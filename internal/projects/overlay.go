package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Overlay est un Store qui met en attente, dans le changeset de son user,
// les modifications humaines d'un projet — rattacher, détacher, changer un
// champ texte — et les applique à ses propres lectures. Créer et supprimer
// un projet sont des actions : déléguées directement à la base.
type Overlay struct {
	Base   Store
	Staged changes.ChangesetStore
	Stager *changes.Stager
	scope  tenancy.Scope
}

// NewOverlay construit l'overlay d'une portée.
func NewOverlay(base Store, staged changes.ChangesetStore, stager *changes.Stager, scope tenancy.Scope) *Overlay {
	return &Overlay{Base: base.For(scope), Staged: staged, Stager: stager, scope: scope}
}

func (o *Overlay) For(scope tenancy.Scope) Store {
	return &Overlay{Base: o.Base.For(scope), Staged: o.Staged, Stager: o.Stager, scope: scope}
}

func (o *Overlay) pending(ctx context.Context) ([]changes.Op, error) {
	if err := o.scope.Valid(); err != nil {
		return nil, fmt.Errorf("projets: overlay: %w", err)
	}
	return o.Staged.Pending(ctx, o.scope.Env, o.scope.User)
}

// projectFieldOp : l'opération (mise en attente ou journalisée) qui change
// le champ f de p de before à after.
func projectFieldOp(p Project, f Field, before, after string) changes.Op {
	return changes.Op{
		Kind: changes.KindProject, Target: p.ID, Label: p.Name, Field: string(f),
		Action: changes.Set, Before: changes.JSON(before), After: changes.JSON(after), BaseVer: p.Version,
	}
}

// linkOp : l'opération qui rattache (Create) ou détache (Delete) l.
func linkOp(p Project, l Link, action changes.Action) changes.Op {
	op := changes.Op{Kind: changes.KindProjectLink, Target: l.ID, Label: p.Name + " ← " + l.Label, Action: action}
	if action == changes.Delete {
		op.Before = changes.JSON(l)
	} else {
		op.After = changes.JSON(l)
	}
	return op
}

// projectOp : la création ou la suppression d'un projet (journal seulement).
func projectOp(p Project, action changes.Action) changes.Op {
	return changes.Op{Kind: changes.KindProject, Target: p.ID, Label: p.Name, Action: action}
}

// applyProjectOps superpose mes modifications de champs au projet p.
func applyProjectOps(p Project, ops []changes.Op) Project {
	for _, op := range ops {
		if op.Kind != changes.KindProject || op.Target != p.ID || op.Action != changes.Set {
			continue
		}
		var v string
		if json.Unmarshal([]byte(op.After), &v) == nil {
			p.set(Field(op.Field), v)
		}
	}
	return p
}

func (o *Overlay) CreateProject(ctx context.Context, p Project) error {
	return o.Base.CreateProject(ctx, p)
}

func (o *Overlay) DeleteProject(ctx context.Context, id string) error {
	return o.Base.DeleteProject(ctx, id)
}

func (o *Overlay) GetProject(ctx context.Context, id string) (Project, bool, error) {
	p, ok, err := o.Base.GetProject(ctx, id)
	if err != nil || !ok {
		return p, ok, err
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return Project{}, false, err
	}
	return applyProjectOps(p, ops), true, nil
}

func (o *Overlay) ListProjects(ctx context.Context) ([]Project, error) {
	list, err := o.Base.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	ops, err := o.pending(ctx)
	if err != nil || len(ops) == 0 {
		return list, err
	}
	for i := range list {
		list[i] = applyProjectOps(list[i], ops)
	}
	SortProjects(list) // un nom en attente change l'ordre
	return list, nil
}

func (o *Overlay) SetProjectText(ctx context.Context, id string, f Field, value string, at time.Time) error {
	if !ValidField(f) {
		return fmt.Errorf("%w : %s", ErrInvalidField, f)
	}
	base, ok, err := o.Base.GetProject(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w : projet %s", ErrNotFound, id)
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return err
	}
	// Par rapport à ce que je vois : une seconde modification du même champ
	// ne doit pas être prise pour un retour en arrière.
	seen := applyProjectOps(base, ops)
	if seen.Get(f) == value {
		return nil
	}
	return o.Stager.Stage(ctx, projectFieldOp(seen, f, base.Get(f), value))
}

func (o *Overlay) ListLinks(ctx context.Context, q LinkQuery) ([]Link, error) {
	ops, err := o.pending(ctx)
	if err != nil {
		return nil, err
	}
	base, err := o.Base.ListLinks(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return base, nil // rien en attente : le cas courant
	}
	byID := map[string]Link{}
	for _, l := range base {
		byID[l.ID] = l
	}
	// Dans l'ordre : détacher puis rattacher le même élément doit le
	// laisser rattaché.
	for _, op := range ops {
		if op.Kind != changes.KindProjectLink {
			continue
		}
		switch op.Action {
		case changes.Create:
			var l Link
			if json.Unmarshal([]byte(op.After), &l) == nil && q.Matches(l) {
				byID[l.ID] = l
			}
		case changes.Delete:
			delete(byID, op.Target)
		}
	}
	out := make([]Link, 0, len(byID))
	for _, l := range byID {
		out = append(out, l)
	}
	SortLinks(out)
	return out, nil
}

func (o *Overlay) AddLink(ctx context.Context, l Link) error {
	p, ok, err := o.GetProject(ctx, l.ProjectID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w : projet %s", ErrNotFound, l.ProjectID)
	}
	l.ID = LinkID(l.ProjectID, l.Kind, l.Target)
	l.Env = o.scope.Env
	existing, err := o.ListLinks(ctx, LinkQuery{ProjectID: l.ProjectID})
	if err != nil {
		return err
	}
	for _, x := range existing {
		if x.ID == l.ID {
			return fmt.Errorf("%w : %s", ErrLinkExists, l.ID)
		}
	}
	if len(existing) >= MaxLinksPerProject {
		return fmt.Errorf("%w (%d au plus)", ErrTooManyLinks, MaxLinksPerProject)
	}
	return o.Stager.Stage(ctx, linkOp(p, l, changes.Create))
}

func (o *Overlay) RemoveLink(ctx context.Context, projectID string, kind LinkKind, target string) error {
	id := LinkID(projectID, kind, target)
	links, err := o.ListLinks(ctx, LinkQuery{ProjectID: projectID, Kind: kind, Target: target})
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return fmt.Errorf("%w : rattachement %s", ErrNotFound, id)
	}
	p, _, err := o.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	if p.ID == "" {
		p.ID = projectID
	}
	return o.Stager.Stage(ctx, linkOp(p, links[0], changes.Delete))
}
