package tickets

import (
	"context"
	"log/slog"

	"github.com/JulianAndrieux/Jarvis/internal/logging"
)

// log rend le journal du Manager (audit QUA-09).
func (m *Manager) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

// logErr journalise une erreur non bloquante du ticket id : le ticket passe
// par le contexte (jamais en attribut explicite, pour ne pas le doubler).
func (m *Manager) logErr(ctx context.Context, id, msg string, err error) {
	m.log().ErrorContext(logging.WithTicket(ctx, id), msg, "err", err)
}
