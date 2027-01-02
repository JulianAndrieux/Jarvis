package templates

import (
	"context"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/netwatch"
)

type networkTabKey struct{}

// WithNetworkTab : la page montre le lien « Réseau ».
func WithNetworkTab(ctx context.Context) context.Context {
	return context.WithValue(ctx, networkTabKey{}, true)
}

func hasNetworkTab(ctx context.Context) bool { return ctx.Value(networkTabKey{}) != nil }

// netSummary : la phrase du haut, et s'il y a quelque chose à faire.
func netSummary(s netwatch.Status) (string, bool) {
	n := 0
	for _, f := range s.Findings {
		if f.Level > netwatch.Info {
			n++
		}
	}
	switch {
	case s.CheckedAt.IsZero():
		return "Première lecture en cours.", false
	case n == 0:
		return "Rien à corriger.", false
	case n == 1:
		return "1 point à corriger.", true
	}
	return itoa(n) + " points à corriger.", true
}

func netWhen(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("02/01/2006 15:04")
}

func netDay(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("02/01/2006")
}

func netSeen(d netwatch.Device) string {
	if d.Online || d.Self {
		return "En ligne"
	}
	return netWhen(d.LastSeen)
}

func netExpiry(d netwatch.Device) string {
	switch {
	case d.Expired:
		return "Expiré"
	case d.KeyExpiry.IsZero():
		return "Jamais"
	}
	return d.KeyExpiry.Local().Format("02/01/2006")
}

// netNew : ajouté au réseau depuis moins de 7 jours.
func netNew(d netwatch.Device, now time.Time) bool {
	return !d.Created.IsZero() && now.Sub(d.Created) < 7*24*time.Hour
}

func netLevelClass(l netwatch.Level) string {
	switch l {
	case netwatch.Critical:
		return "net-critical"
	case netwatch.Warning:
		return "net-warning"
	}
	return "net-info"
}
