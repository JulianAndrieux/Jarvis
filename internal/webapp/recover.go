// Reprise au démarrage des jobs orphelins, extraite de jobs.go
// (audit QUA-02).

package webapp

import (
	"context"
	"fmt"
	"os"
	"time"
)

// maxRecover borne les listes parcourues par RecoverOrphaned et le
// traitement d'un dossier : bien au-delà des ~17 000 documents de l'import
// en masse (DefaultListLimit, 200, n'y suffirait pas).
const maxRecover = 100000

// RecoverOrphaned marque en échec tout job resté StatusPending ou
// StatusRunning — trouvé au redémarrage (jalon 20), après un incident
// réel où un job restait bloqué "running" pour toujours : la goroutine
// qui l'aurait terminé appartenait à un process précédent, disparue
// avec lui. Aucun état de reprise n'est persisté, donc ces jobs ne
// peuvent par construction jamais aboutir — les laisser tels quels
// affiche un fragment qui sonde indéfiniment dans le vide plutôt qu'un
// message actionnable. Retourne le nombre de jobs récupérés, pour le
// journaliser au démarrage.
func (m *JobManager) RecoverOrphaned(ctx context.Context) (int, error) {
	n, requeued := 0, 0
	defer func() {
		if requeued > 0 {
			fmt.Fprintf(os.Stderr, "webapp: %d indexation(s) de l'import en masse relancée(s) après redémarrage\n", requeued)
		}
	}()
	// Les deux listes d'abord : un job relancé repasse en attente et serait
	// sinon retrouvé une seconde fois dans la liste suivante.
	var orphans []Job
	for _, status := range []Status{StatusRunning, StatusPending} {
		jobs, err := m.db(ctx).List(ctx, ListQuery{Status: status, Limit: maxRecover})
		if err != nil {
			return n, fmt.Errorf("webapp: recover orphaned (%s): %w", status, err)
		}
		orphans = append(orphans, jobs...)
	}
	var toIndex []Job
	defer func() { m.indexAll(toIndex) }()
	for _, job := range orphans {
		if job.IndexOnly {
			// L'indexation n'appelle aucun modèle et ne coûte que du CPU :
			// relancée plutôt que marquée en échec (des milliers de fichiers
			// de l'import en masse attendent peut-être encore).
			//
			// Seul un job qui était en cours est réécrit : un job déjà en
			// attente a le bon statut, et RecoverOrphaned tourne avant que le
			// serveur écoute — une écriture Atlas par job, pour des milliers
			// de jobs, retarderait chaque redémarrage de plusieurs minutes
			// (au-delà du délai d'attente du lanceur).
			if job.Status != StatusPending {
				job.Status = StatusPending
				job.StartedAt = time.Time{}
				if err := m.db(ctx).Update(ctx, job); err != nil {
					fmt.Fprintf(os.Stderr, "webapp: requeue index job %s: %v\n", job.ID, err)
					continue
				}
			}
			if job.Env == "" {
				job.Env = m.scopeOf(ctx).Env
			}
			if m.markQueued(job.ID) {
				job.Content = nil
				toIndex = append(toIndex, job)
			}
			requeued++
			n++
			continue
		}
		job.Status = StatusFailed
		job.Err = "traitement interrompu par un redémarrage du serveur — relance-le (changer le type relance l'extraction)"
		job.FinishedAt = time.Now()
		if err := m.db(ctx).Update(ctx, job); err != nil {
			fmt.Fprintf(os.Stderr, "webapp: recover orphaned job %s: %v\n", job.ID, err)
			continue
		}
		n++
	}
	return n, nil
}
