// Traitement IA à la demande (document, dossier), extrait de jobs.go
// (audit QUA-02).

package webapp

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/gate"
)

// ProcessWithAI lance le traitement complet (VLM, classification,
// extraction) d'un document déjà stocké — typiquement indexé par l'import
// en masse — dans la file des modèles, **en priorité basse** : un import
// normal, le tri des emails et les tickets passent devant. Asynchrone.
// Seulement un document indexé ou en échec : déjà traité, ErrNotIndexed ;
// en attente ou en cours, ErrBusy.
func (m *JobManager) ProcessWithAI(ctx context.Context, id string) error {
	return m.processWithAI(ctx, id, true)
}

// processWithAI : ProcessWithAI ; notify dit si le demandeur sera prévenu
// à la fin (pas pour le traitement d'un dossier entier).
func (m *JobManager) processWithAI(ctx context.Context, id string, notify bool) error {
	job, ok, err := m.db(ctx).Get(ctx, id)
	if err != nil {
		return fmt.Errorf("webapp: traitement IA %s : %w", id, err)
	}
	if !ok {
		return fmt.Errorf("webapp: traitement IA %s : %w", id, ErrNotFound)
	}
	switch job.Status {
	case StatusPending, StatusRunning:
		return ErrBusy
	case StatusIndexed, StatusFailed:
		// Indexé : le cas prévu. En échec : un traitement à retenter.
	default:
		// Déjà traité : la ré-extraction (changer le type) existe pour ça ;
		// relancer ici referait tout le pipeline en priorité basse, sans
		// rien de plus.
		return ErrNotIndexed
	}
	wasIndexOnly := job.IndexOnly
	job.IndexOnly = false
	job.Status = StatusPending
	job.StartedAt = time.Time{}
	job.Err = ""
	if err := m.db(ctx).Update(ctx, job); err != nil {
		return fmt.Errorf("webapp: traitement IA %s : %w", id, err)
	}
	if err := m.db(ctx).SetProgress(ctx, job.ID, nil); err != nil {
		fmt.Fprintf(os.Stderr, "webapp: clear progress %s: %v\n", job.ID, err)
	}
	// Demander le traitement IA est une décision de l'humain.
	m.recordSet(ctx, job, "traitement_ia", wasIndexOnly, false)

	if notify {
		m.rememberRequester(ctx, job.ID)
	} else {
		m.forgetRequester(job.ID)
	}
	go m.process(job, m.runner.RunAuto, gate.PriorityLow)
	return nil
}

// CountFolderForAI compte les documents indexés (pas encore traités par
// l'IA) du dossier folderID et de ses sous-dossiers.
func (m *JobManager) CountFolderForAI(ctx context.Context, folderID string) (int, error) {
	q, err := m.folderAIQuery(ctx, folderID)
	if err != nil {
		return 0, err
	}
	return m.db(ctx).Count(ctx, q)
}

// folderAIQuery : les documents indexés du dossier folderID et de ses
// sous-dossiers. La racine ("") est refusée : jamais toute la
// bibliothèque par accident.
func (m *JobManager) folderAIQuery(ctx context.Context, folderID string) (ListQuery, error) {
	if folderID == "" {
		return ListQuery{}, fmt.Errorf("webapp: traitement IA d'un dossier : racine refusée (choisis un dossier)")
	}
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return ListQuery{}, err
	}
	if _, ok := tree.Get(folderID); !ok {
		return ListQuery{}, fmt.Errorf("webapp: dossier %s : %w", folderID, ErrFolderNotFound)
	}
	return ListQuery{FolderFilter: true, Folders: tree.Descendants(folderID), Status: StatusIndexed}, nil
}

// ProcessFolderWithAI lance le traitement IA (priorité basse) de tous les
// documents indexés du dossier folderID et de ses sous-dossiers ; rend le
// nombre de documents mis en file. La racine est refusée : jamais toute la
// bibliothèque par accident.
func (m *JobManager) ProcessFolderWithAI(ctx context.Context, folderID string) (int, error) {
	q, err := m.folderAIQuery(ctx, folderID)
	if err != nil {
		return 0, err
	}
	q.SummaryOnly, q.Limit = true, maxRecover
	jobs, err := m.db(ctx).List(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("webapp: traitement IA du dossier %s : %w", folderID, err)
	}
	n := 0
	var first error
	for _, j := range jobs {
		// Par identifiant : ProcessWithAI relit le job complet (un job
		// chargé en SummaryOnly ne doit jamais repasser par Update).
		if err := m.processWithAI(ctx, j.ID, false); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		n++
	}
	return n, first
}
