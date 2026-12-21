package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// FolderOverlay : le changeset des dossiers. Renommer et déplacer un
// dossier sont des modifications humaines, mises en attente (un champ
// chacune : name, parent_id) ; créer et supprimer sont immédiats — un
// import, qui est une action, doit pouvoir déposer ses fichiers dans le
// dossier qu'il vient de créer, et la suppression n'est permise que sur un
// dossier vide.
type FolderOverlay struct {
	Base   FolderStore
	Staged changes.ChangesetStore
	Stager *changes.Stager
	scope  tenancy.Scope
}

// NewFolderOverlay : l'overlay des dossiers d'une portée.
func NewFolderOverlay(base FolderStore, staged changes.ChangesetStore, stager *changes.Stager, scope tenancy.Scope) *FolderOverlay {
	return &FolderOverlay{Base: base.For(scope), Staged: staged, Stager: stager, scope: scope}
}

func (o *FolderOverlay) For(scope tenancy.Scope) FolderStore {
	return &FolderOverlay{Base: o.Base.For(scope), Staged: o.Staged, Stager: o.Stager, scope: scope}
}

func (o *FolderOverlay) pending(ctx context.Context) ([]changes.Op, error) {
	return o.Staged.Pending(ctx, o.scope.Env, o.scope.User)
}

// applyFolderOps superpose mes opérations visant f.
func applyFolderOps(f Folder, ops []changes.Op) Folder {
	for _, op := range ops {
		if op.Kind != changes.KindFolder || op.Target != f.ID || op.Action != changes.Set {
			continue
		}
		switch op.Field {
		case "name":
			_ = json.Unmarshal([]byte(op.After), &f.Name)
		case "parent_id":
			_ = json.Unmarshal([]byte(op.After), &f.ParentID)
		}
	}
	return f
}

func (o *FolderOverlay) GetFolder(ctx context.Context, id string) (Folder, bool, error) {
	f, ok, err := o.Base.GetFolder(ctx, id)
	if err != nil || !ok {
		return f, ok, err
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return Folder{}, false, err
	}
	return applyFolderOps(f, ops), true, nil
}

func (o *FolderOverlay) ListFolders(ctx context.Context) ([]Folder, error) {
	all, err := o.Base.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i] = applyFolderOps(all[i], ops)
	}
	return all, nil
}

func (o *FolderOverlay) SetFolderName(ctx context.Context, id, name string) error {
	return o.stage(ctx, id, "name", func(f Folder) string { return f.Name }, name)
}

func (o *FolderOverlay) SetFolderParent(ctx context.Context, id, parentID string) error {
	return o.stage(ctx, id, "parent_id", func(f Folder) string { return f.ParentID }, parentID)
}

func (o *FolderOverlay) stage(ctx context.Context, id, field string, get func(Folder) string, value string) error {
	base, ok, err := o.Base.GetFolder(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrFolderNotFound
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return err
	}
	if get(applyFolderOps(base, ops)) == value {
		return nil
	}
	label := base.Name
	if all, err := o.ListFolders(ctx); err == nil {
		label = NewFolderTree(all).Path(id)
	}
	return o.Stager.Stage(ctx, changes.Op{
		Kind: changes.KindFolder, Target: id, Label: label, Field: field, Action: changes.Set,
		Before: changes.JSON(get(base)), After: changes.JSON(value), BaseVer: base.Version,
	})
}

func (o *FolderOverlay) CreateFolder(ctx context.Context, f Folder) (Folder, error) {
	return o.Base.CreateFolder(ctx, f)
}

func (o *FolderOverlay) DeleteFolder(ctx context.Context, id string) error {
	return o.Base.DeleteFolder(ctx, id)
}

// FolderApplier applique les renommages et déplacements de dossiers en
// attente, champ par champ, avec les contrôles qui comptent au moment du
// commit : le dossier existe encore, le champ n'a pas bougé, le parent
// existe, aucune boucle, aucun frère du même nom.
type FolderApplier struct {
	Base FolderStore
}

func (a FolderApplier) Kinds() []changes.Kind { return []changes.Kind{changes.KindFolder} }

func (a FolderApplier) Apply(ctx context.Context, scope tenancy.Scope, ops []changes.Op) ([]changes.Op, []changes.Conflict, error) {
	base := a.Base.For(scope)
	var applied []changes.Op
	var conflicts []changes.Conflict
	for _, op := range ops {
		if op.Action != changes.Set || (op.Field != "name" && op.Field != "parent_id") {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: fmt.Sprintf("modification de dossier inconnue (%s %s)", op.Action, op.Field)})
			continue
		}
		current, ok, err := base.GetFolder(ctx, op.Target)
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "dossier supprimé entre-temps"})
			continue
		}
		var value string
		if err := json.Unmarshal([]byte(op.After), &value); err != nil {
			return nil, nil, fmt.Errorf("webapp: commit dossier %s: %w", op.Target, err)
		}
		now := current.Name
		if op.Field == "parent_id" {
			now = current.ParentID
		}
		if cur := changes.JSON(now); !changes.FieldUnchanged(op, cur) {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "ce champ a été modifié entre-temps", Current: cur})
			continue
		}
		if op.Field == "parent_id" {
			all, err := base.ListFolders(ctx)
			if err != nil {
				return nil, nil, err
			}
			tree := NewFolderTree(all)
			if _, ok := tree.Get(value); value != "" && !ok {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "dossier parent supprimé entre-temps"})
				continue
			}
			if tree.IsDescendant(value, op.Target) {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "ce déplacement créerait une boucle (le dossier de destination est passé dessous entre-temps)"})
				continue
			}
			err = base.SetFolderParent(ctx, op.Target, value)
			if errors.Is(err, ErrFolderExists) {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: ErrFolderExists.Error()})
				continue
			}
			if err != nil {
				return nil, nil, err
			}
		} else {
			err := base.SetFolderName(ctx, op.Target, value)
			if errors.Is(err, ErrFolderExists) {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: ErrFolderExists.Error()})
				continue
			}
			if err != nil {
				return nil, nil, err
			}
		}
		applied = append(applied, op)
	}
	return applied, conflicts, nil
}
