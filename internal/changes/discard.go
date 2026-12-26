package changes

import (
	"context"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Discard abandonne une opération en attente du user. Abandonner une
// création emporte les opérations qui la suivent sur la même entité : elles
// porteraient sur une entité qui n'existera jamais. Rend le nombre
// d'opérations retirées (0 : opération inconnue, ou celle d'un autre).
func Discard(ctx context.Context, store ChangesetStore, env tenancy.EnvID, user tenancy.UserID, opID string) (int, error) {
	ops, err := store.Pending(ctx, env, user)
	if err != nil {
		return 0, err
	}
	var drop []string
	var created *Op
	for i := range ops {
		op := ops[i]
		switch {
		case created == nil && op.ID == opID:
			drop = append(drop, op.ID)
			if op.Action == Create {
				created = &ops[i]
			}
		case created != nil && op.Kind == created.Kind && op.Target == created.Target:
			drop = append(drop, op.ID)
		}
	}
	for _, id := range drop {
		if err := store.Drop(ctx, env, user, id); err != nil {
			return 0, err
		}
	}
	return len(drop), nil
}
