package assistant

import (
	"context"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// ScheduleStore persiste les consignes planifiées (MongoScheduleStore en
// production, FakeScheduleStore en test). Une consigne appartient à un user
// dans un environnement : celle d'un autre est introuvable.
//
// Hors changeset et hors journal, comme la liste de suivi des marchés : une
// consigne n'est visible que de son auteur. Les actions de l'assistant
// pendant une exécution, elles, passent par le journal et le changeset du
// propriétaire.
type ScheduleStore interface {
	// For rend la même persistance vue depuis une portée. Sans
	// environnement, chaque méthode refuse (tenancy.ErrNoEnv).
	For(scope tenancy.Scope) ScheduleStore
	// CreateSchedule refuse au-delà de MaxSchedulesPerUser
	// (ErrTooManySchedules).
	CreateSchedule(ctx context.Context, s Schedule) error
	GetSchedule(ctx context.Context, id string) (Schedule, bool, error)
	// ListSchedules : dans l'ordre de création.
	ListSchedules(ctx context.Context) ([]Schedule, error)
	// UpdateSchedule écrit texte, titre, fréquence, état, prochaine
	// exécution et créneau à rattraper — jamais la dernière exécution, la
	// lecture ni la conversation (écritures ciblées).
	UpdateSchedule(ctx context.Context, s Schedule) error
	DeleteSchedule(ctx context.Context, id string) error
	// Claim réserve l'exécution prévue à expect : passe la prochaine
	// exécution à next (et le créneau à rattraper à retrySlot) seulement si
	// elle vaut encore expect. false : un autre passage l'a déjà prise (ou
	// la consigne n'existe pas).
	Claim(ctx context.Context, id string, expect, next, retrySlot time.Time) (bool, error)
	SetLastRun(ctx context.Context, id string, run ScheduleRun) error
	SetConversation(ctx context.Context, id, conversationID string) error
	MarkSeen(ctx context.Context, id string, at time.Time) error
}

// ScheduleDirectory : les consignes échues, toutes portées confondues —
// réservé au planificateur. Ne rend que des références : texte et
// conversation se relisent par For(portée du propriétaire).
type ScheduleDirectory interface {
	// Due : les consignes actives dont la prochaine exécution est au plus
	// tard à now.
	Due(ctx context.Context, now time.Time) ([]ScheduleRef, error)
}

// storedTime : les instants sont gardés à la seconde (MongoDB ne garde que
// la milliseconde, et Claim compare exactement).
func storedTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.Truncate(time.Second).UTC()
}

func normalizeSchedule(s Schedule) Schedule {
	s.NextRun, s.RetrySlot = storedTime(s.NextRun), storedTime(s.RetrySlot)
	s.SeenAt, s.CreatedAt, s.UpdatedAt = storedTime(s.SeenAt), storedTime(s.CreatedAt), storedTime(s.UpdatedAt)
	if s.LastRun != nil {
		r := *s.LastRun
		r.At, r.Slot = storedTime(r.At), storedTime(r.Slot)
		s.LastRun = &r
	}
	s.Freq.Weekdays = append([]time.Weekday{}, s.Freq.Weekdays...)
	return s
}
