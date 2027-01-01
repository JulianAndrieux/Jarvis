// Package logging fournit le journal structuré de Jarvis (audit QUA-09) :
// un handler log/slog qui ajoute à chaque ligne les attributs de la
// portée lus dans le contexte — env et user depuis tenancy, job et ticket
// depuis WithJob/WithTicket — et une sortie texte ou JSON.
//
// Règle : un attribut est soit dans le contexte, soit explicite dans
// l'appel, jamais les deux (sinon il sort en double).
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Formats de sortie acceptés par New.
const (
	FormatText = "text"
	FormatJSON = "json"
)

type ctxKey int

const (
	jobKey ctxKey = iota
	ticketKey
)

// WithJob attache l'identifiant d'un job au contexte ; vide, rien ne change.
func WithJob(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, jobKey, id)
}

// WithTicket attache l'identifiant d'un ticket au contexte ; vide, rien ne change.
func WithTicket(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, ticketKey, id)
}

// Attrs rend les attributs de portée du contexte, dans l'ordre env, user,
// job, ticket ; seuls les non vides sont rendus.
func Attrs(ctx context.Context) []slog.Attr {
	if ctx == nil {
		return nil
	}
	var out []slog.Attr
	if s, ok := tenancy.FromContext(ctx); ok {
		if s.Env != "" {
			out = append(out, slog.String("env", string(s.Env)))
		}
		if s.User != "" {
			out = append(out, slog.String("user", string(s.User)))
		}
	}
	if id, _ := ctx.Value(jobKey).(string); id != "" {
		out = append(out, slog.String("job", id))
	}
	if id, _ := ctx.Value(ticketKey).(string); id != "" {
		out = append(out, slog.String("ticket", id))
	}
	return out
}

// Handler enveloppe un autre handler et lui passe chaque enregistrement
// complété des attributs de portée du contexte.
type Handler struct{ inner slog.Handler }

// NewHandler enveloppe inner.
func NewHandler(inner slog.Handler) *Handler { return &Handler{inner: inner} }

// Enabled délègue au handler enveloppé.
func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

// Handle ajoute les attributs de portée puis délègue.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	if a := Attrs(ctx); len(a) > 0 {
		r = r.Clone()
		r.AddAttrs(a...)
	}
	return h.inner.Handle(ctx, r)
}

// WithAttrs garde l'enveloppe.
func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	return &Handler{inner: h.inner.WithAttrs(as)}
}

// WithGroup garde l'enveloppe.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{inner: h.inner.WithGroup(name)}
}

// New construit le journal de l'application vers w, au format text (ou
// vide) ou json, niveau Info.
func New(w io.Writer, format string) (*slog.Logger, error) {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	var inner slog.Handler
	switch format {
	case "", FormatText:
		inner = slog.NewTextHandler(w, opts)
	case FormatJSON:
		inner = slog.NewJSONHandler(w, opts)
	default:
		return nil, fmt.Errorf("logging: format de journal %q inconnu (text ou json)", format)
	}
	return slog.New(NewHandler(inner)), nil
}

// Printf adapte un logger aux champs Logf func(format, ...any) existants :
// chaque appel devient une ligne Info. Un logger nil vaut slog.Default().
func Printf(l *slog.Logger) func(string, ...any) {
	return func(format string, args ...any) {
		lg := l
		if lg == nil {
			lg = slog.Default()
		}
		lg.Info(fmt.Sprintf(format, args...))
	}
}
