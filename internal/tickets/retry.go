package tickets

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Relance automatique des tickets en échec : par la relève (PickUp), un
// ticket à la fois, après un délai croissant, au plus AutoRetry fois sans
// progrès. Le compte se lit dans le fil — aucun champ nouveau.

// autoRetryPrefix : début du texte de l'événement écrit à chaque relance
// automatique, à l'écriture comme au comptage.
const autoRetryPrefix = "Relance automatique"

// defaultRetryDelay : délai avant la première relance si RetryDelay vaut 0.
const defaultRetryDelay = 10 * time.Minute

// autoRetriesSinceProgress : relances automatiques depuis le dernier plan
// proposé, qui redonne le budget. Un diff prêt ne le redonne pas : un
// déploiement qui échoue toujours relancerait l'agent sans fin.
func autoRetriesSinceProgress(events []Event) int {
	n := 0
	for _, e := range events {
		switch {
		case e.Kind == EventPlan && !strings.HasPrefix(e.Text, summaryPrefix):
			n = 0
		case e.Kind == EventStatus && e.Author == AuthorAgent && strings.HasPrefix(e.Text, autoRetryPrefix):
			n++
		}
	}
	return n
}

// lastFailure : le dernier EventError du fil ; ok=false s'il n'y en a pas.
func lastFailure(events []Event) (e Event, ok bool) {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == EventError {
			return events[i], true
		}
	}
	return Event{}, false
}

// retryKind : ce qu'une relance relancerait.
type retryKind int

const (
	retryNone retryKind = iota
	retryAnalysis
	retryDevelopment
)

func (m *Manager) retryDelay() time.Duration {
	if m.RetryDelay > 0 {
		return m.RetryDelay
	}
	return defaultRetryDelay
}

// retryPlan : l'étape qu'une relance relancerait, selon la règle de
// l'interface (une branche existe : le développement). t doit porter son
// fil (relu par Store.Get).
func (m *Manager) retryPlan(t Ticket) retryKind {
	if t.Branch != "" {
		if !m.canDevelop(t) {
			return retryNone
		}
		if t.Plan != "" {
			return retryDevelopment
		}
	}
	if m.agents(t).Analyst == nil {
		return retryNone
	}
	return retryAnalysis
}

// NextAutoRetry : quand aura lieu la prochaine relance automatique de t
// (ticket complet, avec son fil) et son numéro ; ok=false s'il n'y en aura
// pas (désactivée, pas en échec, impossible pour ce ticket, budget épuisé).
func (m *Manager) NextAutoRetry(t Ticket) (at time.Time, n int, ok bool) {
	if m.AutoRetry <= 0 || t.Status != Failed || m.retryPlan(t) == retryNone {
		return time.Time{}, 0, false
	}
	done := autoRetriesSinceProgress(t.Events)
	if done >= m.AutoRetry {
		return time.Time{}, 0, false
	}
	n = done + 1
	base := t.UpdatedAt
	if e, found := lastFailure(t.Events); found {
		base = e.At
	}
	return base.Add(m.retryDelay() << (n - 1)), n, true
}

// retryFailed relance le plus ancien ticket en échec dont la relance est
// due ; rend son identifiant ("" : aucun).
func (m *Manager) retryFailed(ctx context.Context, failed []Ticket) (string, error) {
	sort.Slice(failed, func(i, j int) bool { return failed[i].CreatedAt.Before(failed[j].CreatedAt) })
	for _, f := range failed {
		t, ok, err := m.Store.Get(ctx, f.ID) // la liste ne porte pas le fil
		if err != nil || !ok {
			continue
		}
		at, n, ok := m.NextAutoRetry(t)
		if !ok || at.After(m.now()) {
			continue
		}
		kind := m.retryPlan(t)
		prev, _ := lastFailure(t.Events)
		reason := strings.TrimSpace(prev.Text + "\n" + prev.Detail)
		label := "analyse"
		if kind == retryDevelopment {
			label = "développement"
		}
		m.event(ctx, t.ID, Event{Kind: EventStatus, Author: AuthorAgent,
			Text:   fmt.Sprintf("%s (%d/%d) : %s", autoRetryPrefix, n, m.AutoRetry, label),
			Detail: clip(reason, m.detailChars())})

		if kind == retryDevelopment {
			feedback := "Relance automatique après un échec :\n" + clip(reason, 4000)
			err = m.startDevelopment(ctx, t.ID, feedback, "Développement relancé automatiquement")
		} else {
			err = m.startAnalysisWith(ctx, t.ID, "Analyse relancée automatiquement", func(t Ticket) AnalysisRequest {
				req := AnalysisRequest{Title: t.Title, Need: t.Need, Acceptance: t.Acceptance}
				if fb := feedbackSinceLastPlan(t.Events); t.Plan != "" && fb != "" {
					req.PreviousPlan, req.Feedback = t.Plan, fb
				}
				return req
			})
		}
		if err != nil {
			// Compte comme dernier échec : repousse la tentative suivante ;
			// l'événement de relance a déjà consommé le budget.
			m.event(ctx, t.ID, Event{Kind: EventError, Author: AuthorAgent, Text: "Relance automatique impossible : " + err.Error()})
			return "", err
		}
		return t.ID, nil
	}
	return "", nil
}
