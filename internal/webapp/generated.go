package webapp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
)

// GeneratedFile : un fichier produit par Jarvis (créé par l'assistant,
// internal/filegen) — l'original, sa version PDF et son aperçu déjà prêts.
type GeneratedFile struct {
	Filename string
	Content  []byte
	// PDF : la version PDF (nil : Content est déjà un PDF, ou indisponible).
	PDF         []byte
	Preview     []byte
	PreviewMIME string
	// Text : le texte cherchable.
	Text     string
	Tags     []string
	FolderID string
}

// CreateGenerated enregistre un fichier produit par Jarvis : directement
// terminé (StatusDone, Job.Generated), sans file, sans pipeline — ni
// classification ni extraction, Jarvis sait ce qu'il contient. Mêmes
// contrôles des doublons (SHA-256) qu'un import : un contenu déjà présent
// n'est pas recréé et le document existant est rendu (Duplicate), sans
// être modifié. Le dossier doit exister. Une action, pas une modification
// de données : immédiate, hors changeset, journalisée comme un dépôt.
func (m *JobManager) CreateGenerated(ctx context.Context, f GeneratedFile) (SubmitResult, error) {
	if strings.TrimSpace(f.Filename) == "" {
		return SubmitResult{}, errors.New("webapp: fichier sans nom")
	}
	if len(f.Content) == 0 {
		return SubmitResult{}, errors.New("webapp: fichier vide")
	}
	hash := sourceHash(f.Content)
	m.submitMu.Lock()
	defer m.submitMu.Unlock()

	tree, err := m.FolderTree(ctx)
	if err != nil {
		return SubmitResult{}, err
	}
	if existing, ok, err := m.db(ctx).FindByHash(ctx, hash); err != nil {
		return SubmitResult{}, fmt.Errorf("webapp: contrôle des doublons : %w", err)
	} else if ok {
		return SubmitResult{Job: existing, Duplicate: true, Path: tree.Path(existing.FolderID)}, nil
	}
	if f.FolderID != "" {
		if _, ok := tree.Get(f.FolderID); !ok {
			return SubmitResult{}, fmt.Errorf("webapp: dossier introuvable")
		}
	}

	job, err := m.newJob(f.Filename, f.Content, f.Tags)
	if err != nil {
		return SubmitResult{}, err
	}
	job.Generated = true
	job.FolderID = f.FolderID
	job.Status = StatusDone
	job.StartedAt, job.FinishedAt = job.CreatedAt, job.CreatedAt
	job.SearchText = f.Text

	db := m.db(ctx)
	created, err := db.Create(ctx, job)
	if err != nil {
		if errors.Is(err, ErrStorageFull) {
			m.markStorageFull()
		}
		return SubmitResult{}, fmt.Errorf("webapp: create job: %w", err)
	}
	write := func(name FileName, data []byte) error {
		if data == nil {
			return nil
		}
		if err := db.WriteFile(ctx, created.ID, name, data); err != nil {
			if errors.Is(err, ErrStorageFull) {
				m.markStorageFull()
			}
			return fmt.Errorf("webapp: write %s: %w", name, err)
		}
		return nil
	}
	err = write(FileRendition, f.PDF)
	if err == nil {
		err = write(FilePreview, f.Preview)
	}
	if err != nil {
		// Un document sans ses fichiers serait trompeur : on le retire,
		// directement dans la base (l'overlay du changeset mettrait la
		// suppression en attente).
		_ = m.store.For(m.scopeOf(ctx)).Delete(ctx, created.ID)
		return SubmitResult{}, err
	}
	m.Changes.Record(ctx, jobOp(created, "", changes.Create))
	created.Content = nil
	return SubmitResult{Job: created, Path: tree.Path(created.FolderID)}, nil
}
