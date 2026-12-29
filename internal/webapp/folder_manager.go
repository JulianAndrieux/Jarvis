package webapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Dossiers : les opérations du JobManager. Toutes passent par la portée de
// la requête (foldersDB), comme les documents.

func (m *JobManager) scopeOf(ctx context.Context) tenancy.Scope {
	scope, ok := tenancy.FromContext(ctx)
	if !ok {
		scope = m.DefaultScope
	}
	return scope
}

// foldersDB : les dossiers vus depuis la portée (changeset appliqué pour
// un humain), ou ErrFoldersDisabled.
func (m *JobManager) foldersDB(ctx context.Context) (FolderStore, error) {
	if m.Folders == nil {
		return nil, ErrFoldersDisabled
	}
	scope := m.scopeOf(ctx)
	if m.Staged != nil && m.Stager != nil && !scope.Background() {
		return NewFolderOverlay(m.Folders, m.Staged, m.Stager, scope), nil
	}
	return m.Folders.For(scope), nil
}

// FolderTree : l'arbre des dossiers tel que je le vois. Sans dossiers
// configurés : un arbre vide (tout est à la racine).
func (m *JobManager) FolderTree(ctx context.Context) (*FolderTree, error) {
	fdb, err := m.foldersDB(ctx)
	if errors.Is(err, ErrFoldersDisabled) {
		return NewFolderTree(nil), nil
	}
	if err != nil {
		return nil, err
	}
	all, err := fdb.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	return NewFolderTree(all), nil
}

// CountByFolder : le nombre de documents par dossier, tel que je le vois.
func (m *JobManager) CountByFolder(ctx context.Context) (map[string]int, error) {
	return m.db(ctx).CountByFolder(ctx)
}

func folderOp(id, label, field string, action changes.Action) changes.Op {
	return changes.Op{Kind: changes.KindFolder, Target: id, Label: label, Field: field, Action: action}
}

// CreateFolder crée le dossier name sous parentID ("" : la racine) —
// immédiat (pas de changeset), journalisé.
func (m *JobManager) CreateFolder(ctx context.Context, parentID, name string) (Folder, error) {
	name, err := CleanFolderName(name)
	if err != nil {
		return Folder{}, err
	}
	fdb, err := m.foldersDB(ctx)
	if err != nil {
		return Folder{}, err
	}
	m.folderMu.Lock()
	defer m.folderMu.Unlock()
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return Folder{}, err
	}
	if _, ok := tree.Get(parentID); parentID != "" && !ok {
		return Folder{}, ErrFolderNotFound
	}
	if _, exists := tree.Child(parentID, name); exists {
		return Folder{}, ErrFolderExists
	}
	return m.createFolder(ctx, fdb, tree, parentID, name)
}

// createFolder (folderMu tenu) : la création elle-même.
func (m *JobManager) createFolder(ctx context.Context, fdb FolderStore, tree *FolderTree, parentID, name string) (Folder, error) {
	id, err := m.newID()
	if err != nil {
		return Folder{}, fmt.Errorf("webapp: identifiant de dossier : %w", err)
	}
	f, err := fdb.CreateFolder(ctx, Folder{ID: id, ParentID: parentID, Name: name, CreatedAt: time.Now()})
	if err != nil {
		return Folder{}, err
	}
	path := strings.TrimSuffix(tree.Path(parentID), "/") + "/" + name
	m.Changes.Record(ctx, folderOp(f.ID, path, "", changes.Create))
	return f, nil
}

// EnsureFolderPath rend l'identifiant du dossier au chemin donné, en créant
// ce qui manque (« /Factures/2025 »). Insensible à la casse : « /factures »
// réutilise « /Factures ». « / » ou "" : la racine ("").
func (m *JobManager) EnsureFolderPath(ctx context.Context, path string) (string, error) {
	names, err := ParseFolderPath(path)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", nil
	}
	fdb, err := m.foldersDB(ctx)
	if err != nil {
		return "", err
	}
	m.folderMu.Lock()
	defer m.folderMu.Unlock()
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return "", err
	}
	cur := ""
	for _, name := range names {
		if f, ok := tree.Child(cur, name); ok {
			cur = f.ID
			continue
		}
		f, err := m.createFolder(ctx, fdb, tree, cur, name)
		if errors.Is(err, ErrFolderExists) {
			// Créé entre-temps par un autre processus : on le relit.
			if tree, err = m.FolderTree(ctx); err != nil {
				return "", err
			}
			existing, ok := tree.Child(cur, name)
			if !ok {
				return "", fmt.Errorf("webapp: dossier %q : %w", name, ErrFolderExists)
			}
			cur = existing.ID
			continue
		}
		if err != nil {
			return "", err
		}
		tree = NewFolderTree(append(treeFolders(tree), f))
		cur = f.ID
	}
	return cur, nil
}

func treeFolders(t *FolderTree) []Folder {
	out := make([]Folder, 0, len(t.byID))
	for _, f := range t.byID {
		out = append(out, f)
	}
	return out
}

// RenameFolder renomme un dossier — une modification humaine : journalisée
// et mise en attente (changeset). Ses sous-dossiers et ses documents
// suivent d'eux-mêmes : leur chemin est calculé, aucun n'est réécrit.
func (m *JobManager) RenameFolder(ctx context.Context, id, name string) error {
	name, err := CleanFolderName(name)
	if err != nil {
		return err
	}
	fdb, err := m.foldersDB(ctx)
	if err != nil {
		return err
	}
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return err
	}
	f, ok := tree.Get(id)
	if !ok {
		return ErrFolderNotFound
	}
	if f.Name == name {
		return nil
	}
	if other, exists := tree.Child(f.ParentID, name); exists && other.ID != id {
		return ErrFolderExists
	}
	if err := fdb.SetFolderName(ctx, id, name); err != nil {
		return err
	}
	op := folderOp(id, tree.Path(id), "name", changes.Set)
	op.Before, op.After = changes.JSON(f.Name), changes.JSON(name)
	m.Changes.Record(ctx, op)
	return nil
}

// MoveFolder place le dossier id sous parentID ("" : la racine). Refusé
// sous lui-même ou un de ses sous-dossiers (ErrFolderCycle).
func (m *JobManager) MoveFolder(ctx context.Context, id, parentID string) error {
	fdb, err := m.foldersDB(ctx)
	if err != nil {
		return err
	}
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return err
	}
	f, ok := tree.Get(id)
	if !ok {
		return ErrFolderNotFound
	}
	if _, ok := tree.Get(parentID); parentID != "" && !ok {
		return ErrFolderNotFound
	}
	if parentID != "" && tree.IsDescendant(parentID, id) {
		return ErrFolderCycle
	}
	if f.ParentID == parentID {
		return nil
	}
	if other, exists := tree.Child(parentID, f.Name); exists && other.ID != id {
		return ErrFolderExists
	}
	if err := fdb.SetFolderParent(ctx, id, parentID); err != nil {
		return err
	}
	op := folderOp(id, f.Name, "parent", changes.Set)
	op.Before, op.After = changes.JSON(tree.Path(f.ParentID)), changes.JSON(tree.Path(parentID))
	m.Changes.Record(ctx, op)
	return nil
}

// DeleteFolder supprime un dossier vide — immédiat, journalisé.
//
// Règle choisie : la suppression d'un dossier non vide est refusée (plutôt
// que faire remonter son contenu au parent). Avec des dizaines de milliers
// de documents importés, remonter le contenu effacerait d'un clic une
// arborescence qu'on ne saurait pas refaire ; un refus ne détruit rien.
// La vacuité est vérifiée dans la base ET dans ma vue (changeset) : un
// document que je viens de sortir en attente est encore dedans pour les
// autres.
func (m *JobManager) DeleteFolder(ctx context.Context, id string) error {
	if _, err := m.foldersDB(ctx); err != nil {
		return err
	}
	scope := m.scopeOf(ctx)
	mine, err := m.FolderTree(ctx)
	if err != nil {
		return err
	}
	if _, ok := mine.Get(id); !ok {
		return ErrFolderNotFound
	}
	baseFolders, err := m.Folders.For(scope).ListFolders(ctx)
	if err != nil {
		return err
	}
	base := NewFolderTree(baseFolders)
	subs := max(len(mine.Children(id)), len(base.Children(id)))
	q := ListQuery{FolderFilter: true, Folders: []string{id}}
	docsMine, err := m.db(ctx).Count(ctx, q)
	if err != nil {
		return err
	}
	docsBase, err := m.store.For(scope).Count(ctx, q)
	if err != nil {
		return err
	}
	docs := max(docsMine, docsBase)
	if subs > 0 || docs > 0 {
		var parts []string
		if docs > 0 {
			parts = append(parts, plural(docs, "document"))
		}
		if subs > 0 {
			parts = append(parts, plural(subs, "sous-dossier"))
		}
		return fmt.Errorf("%w : il contient %s (vide-le d'abord)", ErrFolderNotEmpty, strings.Join(parts, ", "))
	}
	path := mine.Path(id)
	if err := m.Folders.For(scope).DeleteFolder(ctx, id); err != nil {
		return err
	}
	m.Changes.Record(ctx, folderOp(id, path, "", changes.Delete))
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// SetFolder range le document docID dans folderID ("" : la racine) — une
// modification humaine, comme les tags : écriture ciblée, changeset,
// journal (en chemins lisibles).
func (m *JobManager) SetFolder(ctx context.Context, docID, folderID string) error {
	job, ok, err := m.db(ctx).Get(ctx, docID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("webapp: document %s introuvable", docID)
	}
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return err
	}
	if _, ok := tree.Get(folderID); folderID != "" && !ok {
		return ErrFolderNotFound
	}
	if job.FolderID == folderID {
		return nil
	}
	if err := m.db(ctx).SetFolder(ctx, docID, folderID); err != nil {
		return fmt.Errorf("webapp: set folder %s: %w", docID, err)
	}
	m.recordSet(ctx, job, "dossier", tree.Path(job.FolderID), tree.Path(folderID))
	return nil
}

// MoveDocuments range plusieurs documents ; rend le nombre déplacé et une
// erreur qui nomme chaque échec.
func (m *JobManager) MoveDocuments(ctx context.Context, ids []string, folderID string) (int, error) {
	n := 0
	var errs []error
	for _, id := range ids {
		if err := m.SetFolder(ctx, id, folderID); err != nil {
			errs = append(errs, fmt.Errorf("%s : %w", id, err))
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// Submission : un fichier à importer, avec son dossier de destination
// (chemin, « / » ou "" : la racine).
type Submission struct {
	Filename string
	Content  []byte
	Tags     []string
	Folder   string
	// IndexOnly : import en masse « stocker et indexer » — stocké, converti,
	// miniature, texte natif cherchable, sans aucun modèle ni la file des
	// modèles (statut StatusIndexed ; le traitement IA se lance ensuite à la
	// demande, JobManager.ProcessWithAI).
	IndexOnly bool
}

// SubmitResult : le job créé, ou — Duplicate — le document déjà présent
// avec le même contenu. Path est le chemin de son dossier.
type SubmitResult struct {
	Job       Job
	Duplicate bool
	Path      string
}

// SubmitFile importe un fichier dans un dossier (créé si besoin). Un
// fichier dont le SHA-256 existe déjà dans l'environnement n'est ni
// réimporté ni retraité : le résultat le signale (« déjà présent dans
// /X »). Chercher puis créer est fait sous submitMu.
//
// Atlas plein (ErrStorageFull) arme une pause de StorageFullPause pendant
// laquelle les dépôts « stocker et indexer » sont refusés sans rien écrire.
// En mode IndexOnly, un fichier déjà présent mais resté en échec (Atlas
// plein...) ou en attente sans être en file dans ce processus est repris
// (même job) plutôt que signalé comme doublon.
func (m *JobManager) SubmitFile(ctx context.Context, sub Submission) (SubmitResult, error) {
	if sub.IndexOnly && m.storageFull() {
		return SubmitResult{}, ErrStorageFull
	}
	hash := sourceHash(sub.Content)
	m.submitMu.Lock()
	defer m.submitMu.Unlock()

	if existing, ok, err := m.db(ctx).FindByHash(ctx, hash); err != nil {
		return SubmitResult{}, fmt.Errorf("webapp: contrôle des doublons : %w", err)
	} else if ok {
		tree, err := m.FolderTree(ctx)
		if err != nil {
			return SubmitResult{}, err
		}
		if sub.IndexOnly {
			requeued, ok, err := m.requeueIndex(ctx, existing)
			if err != nil {
				return SubmitResult{}, err
			}
			if ok {
				return SubmitResult{Job: requeued, Path: tree.Path(requeued.FolderID)}, nil
			}
		}
		return SubmitResult{Job: existing, Duplicate: true, Path: tree.Path(existing.FolderID)}, nil
	}

	folderID, err := m.EnsureFolderPath(ctx, sub.Folder)
	if err != nil {
		return SubmitResult{}, err
	}
	job, err := m.newJob(sub.Filename, sub.Content, sub.Tags)
	if err != nil {
		return SubmitResult{}, err
	}
	job.FolderID = folderID
	job.IndexOnly = sub.IndexOnly
	created, err := m.createAndProcess(ctx, job)
	if err != nil {
		return SubmitResult{}, err
	}
	tree, err := m.FolderTree(ctx)
	if err != nil {
		return SubmitResult{}, err
	}
	return SubmitResult{Job: created, Path: tree.Path(folderID)}, nil
}
