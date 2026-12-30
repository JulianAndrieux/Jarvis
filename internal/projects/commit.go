package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Applier applique les opérations en attente sur les projets (champs
// texte, contrôlés par champ) et sur les rattachements (contrôlés par
// existence). Rien n'est appliqué par-dessus la modification de quelqu'un
// d'autre : un conflit reste en attente, avec sa raison.
type Applier struct {
	Base Store
	// Now : horloge (nil : time.Now).
	Now func() time.Time
}

func (a Applier) Kinds() []changes.Kind {
	return []changes.Kind{changes.KindProject, changes.KindProjectLink}
}

func (a Applier) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a Applier) Apply(ctx context.Context, scope tenancy.Scope, ops []changes.Op) ([]changes.Op, []changes.Conflict, error) {
	base := a.Base.For(scope)
	switch ops[0].Kind {
	case changes.KindProject:
		return a.commitProject(ctx, base, ops)
	case changes.KindProjectLink:
		return commitLink(ctx, base, ops)
	}
	return nil, []changes.Conflict{{Op: ops[0], Reason: fmt.Sprintf("type d'entité inconnu (%s)", ops[0].Kind)}}, nil
}

func (a Applier) commitProject(ctx context.Context, base Store, ops []changes.Op) ([]changes.Op, []changes.Conflict, error) {
	current, exists, err := base.GetProject(ctx, ops[0].Target)
	if err != nil {
		return nil, nil, err
	}
	var applied []changes.Op
	var conflicts []changes.Conflict
	final := map[Field]string{}
	var order []Field
	for _, op := range ops {
		if op.Action != changes.Set {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "opération inattendue sur un projet"})
			continue
		}
		if !exists {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "projet supprimé entre-temps"})
			continue
		}
		f := Field(op.Field)
		if !ValidField(f) {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: fmt.Sprintf("champ inconnu (%s)", op.Field)})
			continue
		}
		if now := changes.JSON(current.Get(f)); !changes.FieldUnchanged(op, now) {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "ce champ a été modifié entre-temps", Current: now})
			continue
		}
		var v string
		if err := json.Unmarshal([]byte(op.After), &v); err != nil {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "valeur illisible"})
			continue
		}
		if _, seen := final[f]; !seen {
			order = append(order, f)
		}
		final[f] = v
		applied = append(applied, op)
	}
	at := a.now()
	for _, f := range order {
		if err := base.SetProjectText(ctx, current.ID, f, final[f], at); err != nil {
			return nil, nil, err
		}
	}
	return applied, conflicts, nil
}

// commitLink rejoue les opérations d'un rattachement dans l'ordre, puis
// n'écrit que l'écart entre l'état final et l'état actuel.
func commitLink(ctx context.Context, base Store, ops []changes.Op) ([]changes.Op, []changes.Conflict, error) {
	var first Link
	for _, op := range ops {
		raw := op.After
		if op.Action == changes.Delete {
			raw = op.Before
		}
		if json.Unmarshal([]byte(raw), &first) == nil && first.ProjectID != "" {
			break
		}
	}
	if first.ProjectID == "" {
		var conflicts []changes.Conflict
		for _, op := range ops {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "opération illisible"})
		}
		return nil, conflicts, nil
	}
	current, err := base.ListLinks(ctx, LinkQuery{ProjectID: first.ProjectID, Kind: first.Kind, Target: first.Target})
	if err != nil {
		return nil, nil, err
	}
	initial := len(current) > 0
	_, projectExists, err := base.GetProject(ctx, first.ProjectID)
	if err != nil {
		return nil, nil, err
	}

	exists := initial
	var toAdd Link
	var applied []changes.Op
	var conflicts []changes.Conflict
	for _, op := range ops {
		switch op.Action {
		case changes.Create:
			var l Link
			if err := json.Unmarshal([]byte(op.After), &l); err != nil {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "opération illisible"})
				continue
			}
			if !projectExists {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "projet supprimé entre-temps"})
				continue
			}
			if exists {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "déjà rattaché à ce projet"})
				continue
			}
			exists, toAdd = true, l
			applied = append(applied, op)
		case changes.Delete:
			if !exists {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "déjà détaché"})
				continue
			}
			exists = false
			applied = append(applied, op)
		default:
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "opération inattendue sur un rattachement"})
		}
	}
	switch {
	case exists && !initial:
		if err := base.AddLink(ctx, toAdd); err != nil {
			return nil, nil, err
		}
	case !exists && initial:
		if err := base.RemoveLink(ctx, first.ProjectID, first.Kind, first.Target); err != nil {
			return nil, nil, err
		}
	}
	return applied, conflicts, nil
}
