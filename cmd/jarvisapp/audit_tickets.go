package main

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// seedAuditTickets (ticket « Sécurité et qualité ») crée et lance un ticket
// par ligne du plan de remédiation du document d'audit, s'il n'existe pas
// déjà (clé « Audit NN » dans le titre). Document absent : rien à faire.
func seedAuditTickets(ctx context.Context, m *tickets.Manager, path string) (tickets.SeedResult, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return tickets.SeedResult{}, nil
	}
	if err != nil {
		return tickets.SeedResult{}, err
	}
	items, err := projectinfo.ParseAuditPlan(string(b))
	if err != nil {
		return tickets.SeedResult{}, err
	}
	props := make([]tickets.Proposal, 0, len(items))
	for _, it := range items {
		props = append(props, tickets.Proposal{Key: it.Key, Title: it.Title, Need: it.Need, Acceptance: it.Acceptance, Kind: tickets.KindAudit})
	}
	return m.Seed(ctx, props)
}
