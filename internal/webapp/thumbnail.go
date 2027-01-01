// Miniatures des documents, extraites de jobs.go (audit QUA-02).

package webapp

import (
	"context"
	"fmt"
	"os"
)

// ThumbnailDPI est la résolution de rendu des miniatures : ~330x470 px
// pour une page A4, assez net pour une carte de la grille (affichée
// ~160 px de large, x2 pour les écrans Retina) et quelques dizaines de Ko.
const ThumbnailDPI = 40

// Thumbnail retourne la miniature PNG de la première page du job id,
// en la générant (puis la persistant) au premier appel — les documents
// existants avant le jalon 22 n'en ont pas, et la générer à la demande
// évite toute migration. ok=false (err=nil) si le job n'existe pas.
// Un échec de rendu n'est jamais mémorisé : l'appel suivant réessaie.
func (m *JobManager) Thumbnail(ctx context.Context, id string) ([]byte, bool, error) {
	job, ok, err := m.db(ctx).Get(ctx, id)
	if err != nil || !ok {
		return nil, ok, err
	}
	if len(job.Thumbnail) > 0 {
		return job.Thumbnail, true, nil
	}
	if m.Renderer == nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: no renderer configured", id)
	}

	// Page 1 du PDF : l'original, ou la version PDF d'un fichier converti
	// (pas encore produite tant que le job n'a pas été traité).
	fam := familyOf(job)
	if !fam.Pipeline() {
		return nil, true, ErrNoThumbnail
	}
	source := FileOriginal
	if fam.NeedsRendition() {
		source = FileRendition
	}
	pdf, found, err := m.db(ctx).ReadFile(ctx, id, source)
	if err != nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: %w", id, err)
	}
	if !found {
		return nil, true, ErrNoThumbnail
	}

	path, cleanup, err := m.materialize(pdf, ".pdf")
	if err != nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: write temp file: %w", id, err)
	}
	defer cleanup()

	png, err := m.Renderer.RenderPage(ctx, path, 1, ThumbnailDPI)
	if err != nil {
		return nil, true, fmt.Errorf("webapp: thumbnail %s: %w", id, err)
	}
	if err := m.db(ctx).SetThumbnail(ctx, id, png); err != nil {
		// La miniature est valide, seule sa mise en cache a échoué : on
		// la sert quand même, elle sera regénérée au prochain appel.
		fmt.Fprintf(os.Stderr, "webapp: store thumbnail %s: %v\n", id, err)
	}
	return png, true, nil
}
