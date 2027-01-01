package tickets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Proposal est un ticket à créer s'il n'existe pas déjà : Key (« Audit 01 »)
// l'identifie, Title commence par Key suivie de « — ».
type Proposal struct {
	Key, Title, Need, Acceptance string
	// Origin : d'où vient la proposition, dans le fil (« l'agent
	// sécurité ») ; vide = l'audit sécurité et qualité.
	Origin string
	// Kind : le type du ticket créé (audit, sécurité…).
	Kind Kind
}

// SeedResult : les identifiants des tickets créés, les clés déjà présentes,
// et les tickets créés mais pas lancés (restés brouillons : la relève les
// prendra).
type SeedResult struct {
	Created    []string
	Skipped    []string
	NotStarted []string
}

// Seed crée et lance, dans l'ordre, les propositions dont aucun ticket
// n'existe encore (tous statuts confondus : un ticket annulé ou déployé
// n'est jamais recréé). L'existence est vérifiée par Store.HasTitlePrefix,
// sans borne — List est limitée à MaxList et ferait recréer les plus
// anciens. Un ticket à la fois : le premier part en analyse, les suivants
// sont mis en file. Une erreur de création arrête la boucle (un nouvel
// appel reprend où elle s'est arrêtée) ; un lancement impossible ne
// l'arrête pas : le ticket reste brouillon et l'échec est rendu à la fin.
func (m *Manager) Seed(ctx context.Context, props []Proposal) (SeedResult, error) {
	var res SeedResult
	for _, p := range props {
		if strings.TrimSpace(p.Key) == "" || strings.TrimSpace(p.Title) == "" {
			return res, fmt.Errorf("tickets: proposition sans clé ou sans titre (%q)", p.Key)
		}
	}
	var launchErrs []error
	for i, p := range props {
		exists, err := m.Store.HasTitlePrefix(ctx, p.Key+" —")
		if err != nil {
			return res, errors.Join(append(launchErrs, err)...)
		}
		if exists {
			res.Skipped = append(res.Skipped, p.Key)
			continue
		}
		if i > 0 && m.Now == nil {
			// L'ordre de la file suit ResumeAt, gardé à la milliseconde.
			time.Sleep(2 * time.Millisecond)
		}
		t, err := m.CreateWith(ctx, NewTicket{Title: p.Title, Need: p.Need, Acceptance: p.Acceptance, Kind: p.Kind})
		if err != nil {
			return res, errors.Join(append(launchErrs, err)...)
		}
		res.Created = append(res.Created, t.ID)
		origin := strings.TrimSpace(p.Origin)
		if origin == "" {
			origin = "l'audit sécurité et qualité"
		}
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent, Text: "Créé depuis " + origin + " (" + p.Key + ")"})
		if err := m.StartAnalysis(ctx, t.ID); err != nil {
			res.NotStarted = append(res.NotStarted, t.ID)
			launchErrs = append(launchErrs, fmt.Errorf("%s non lancé : %w", p.Key, err))
		}
	}
	return res, errors.Join(launchErrs...)
}
