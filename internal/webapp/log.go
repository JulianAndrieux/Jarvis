package webapp

import (
	"context"
	"log/slog"

	"github.com/JulianAndrieux/Jarvis/internal/logging"
)

// log rend le journal du JobManager (audit QUA-09).
func (m *JobManager) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

// logErr journalise une erreur non bloquante du job id : le job passe par
// le contexte (jamais en attribut explicite, pour ne pas le doubler), env
// et user par la portée.
func (m *JobManager) logErr(ctx context.Context, id, msg string, err error) {
	m.log().ErrorContext(logging.WithJob(ctx, id), msg, "err", err)
}
