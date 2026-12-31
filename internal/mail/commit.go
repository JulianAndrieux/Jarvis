package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Les champs d'un email qui passent par le changeset (actions de
// l'assistant à valider, audit SEC-12).
const (
	fieldArchived = "archived"
	fieldPaid     = "paid"
)

// Applier applique au commit l'archivage et la marque « payé » mis en
// attente par Service.Archive/MarkPaid. Rien n'est appliqué par-dessus une
// modification faite entre-temps : un conflit reste en attente, avec sa
// raison.
type Applier struct {
	Base Store
	// Now : horloge (nil : time.Now).
	Now func() time.Time
}

func (a Applier) Kinds() []changes.Kind { return []changes.Kind{changes.KindEmail} }

func (a Applier) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a Applier) Apply(ctx context.Context, scope tenancy.Scope, ops []changes.Op) ([]changes.Op, []changes.Conflict, error) {
	base := a.Base.For(scope)
	m, exists, err := base.Get(ctx, ops[0].Target)
	if err != nil {
		return nil, nil, err
	}
	current := map[string]bool{fieldArchived: m.Archived, fieldPaid: m.Paid}
	var applied []changes.Op
	var conflicts []changes.Conflict
	for _, op := range ops {
		if op.Action != changes.Set {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "opération inattendue sur un email"})
			continue
		}
		if !exists {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "email supprimé entre-temps"})
			continue
		}
		cur, known := current[op.Field]
		if !known {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: fmt.Sprintf("champ inconnu (%s)", op.Field)})
			continue
		}
		if now := changes.JSON(cur); !changes.FieldUnchanged(op, now) {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "ce champ a été modifié entre-temps", Current: now})
			continue
		}
		var v bool
		if err := json.Unmarshal([]byte(op.After), &v); err != nil {
			conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "valeur illisible"})
			continue
		}
		var at time.Time
		if v {
			at = a.now()
		}
		if op.Field == fieldArchived {
			err = base.SetArchived(ctx, m.ID, v, at)
		} else {
			err = base.SetPaid(ctx, m.ID, v, at)
		}
		if err != nil {
			return nil, nil, err
		}
		current[op.Field] = v
		applied = append(applied, op)
	}
	return applied, conflicts, nil
}
