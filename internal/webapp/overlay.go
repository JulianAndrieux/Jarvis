package webapp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Overlay met en attente ce qu'un humain modifie sur un document, et
// applique ces modifications à ses propres lectures — le changeset du
// jalon 48, étendu aux documents.
//
// Ce qui est mis en attente est volontairement étroit : les tags, le
// commentaire, le dossier, et la suppression. Tout le reste passe
// directement.
//
//   - Les écritures de la machine (statut, avancement, résultat
//     d'extraction, texte de recherche, miniature) ne sont jamais mises en
//     attente : un commit qui retiendrait un résultat d'OCR serait absurde,
//     et le premier redémarrage le perdrait. Elles arrivent de toute façon
//     avec une portée de fond.
//   - Déposer un fichier et relancer une extraction sont des **actions**,
//     pas des modifications de données : elles ont des effets hors base
//     (fichier stocké, modèles sollicités) qu'on ne peut ni retenir ni
//     rejouer. Elles s'exécutent tout de suite.
//   - La suppression, elle, est bien une donnée : mise en attente, et les
//     fichiers ne sont purgés qu'au commit.
type Overlay struct {
	Base   Store
	Staged changes.ChangesetStore
	Stager *changes.Stager

	scope tenancy.Scope
}

// NewOverlay construit l'overlay d'une portée.
func NewOverlay(base Store, staged changes.ChangesetStore, stager *changes.Stager, scope tenancy.Scope) *Overlay {
	return &Overlay{Base: base.For(scope), Staged: staged, Stager: stager, scope: scope}
}

func (o *Overlay) For(scope tenancy.Scope) Store {
	return &Overlay{Base: o.Base.For(scope), Staged: o.Staged, Stager: o.Stager, scope: scope}
}

func (o *Overlay) pending(ctx context.Context) ([]changes.Op, error) {
	return o.Staged.Pending(ctx, o.scope.Env, o.scope.User)
}

// --- Écritures mises en attente ---

func (o *Overlay) SetTags(ctx context.Context, id string, tags []string) error {
	return o.stageSet(ctx, id, "tags", func(j Job) any { return j.Tags }, tags)
}

func (o *Overlay) SetComment(ctx context.Context, id, comment string) error {
	return o.stageSet(ctx, id, "comment", func(j Job) any { return j.Comment }, comment)
}

// SetFolder : ranger un document est une modification humaine, mise en
// attente comme les tags.
func (o *Overlay) SetFolder(ctx context.Context, id, folderID string) error {
	return o.stageSet(ctx, id, "folder_id", func(j Job) any { return j.FolderID }, folderID)
}

// stageSet met en attente « ce champ prend cette valeur », si elle diffère
// de ce que je vois déjà.
func (o *Overlay) stageSet(ctx context.Context, id, field string, get func(Job) any, value any) error {
	base, ok, err := o.Base.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("webapp: document %s introuvable", id)
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return err
	}
	seen, exists := applyJobOps(base, true, id, ops)
	if !exists {
		return fmt.Errorf("webapp: document %s introuvable", id)
	}
	if changes.JSON(get(seen)) == changes.JSON(value) {
		return nil
	}
	return o.Stager.Stage(ctx, changes.Op{
		Kind: changes.KindDocument, Target: id, Label: base.Filename, Field: field,
		Action: changes.Set, Before: changes.JSON(get(base)), After: changes.JSON(value),
		BaseVer: base.Version,
	})
}

func (o *Overlay) Delete(ctx context.Context, id string) error {
	job, ok, err := o.Get(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("webapp: document %s introuvable", id)
	}
	return o.Stager.Stage(ctx, changes.Op{
		Kind: changes.KindDocument, Target: id, Label: job.Filename,
		Action: changes.Delete, BaseVer: job.Version,
	})
}

// deleteDuplicate met en attente la suppression de job comme copie de
// keepID : l'opération garde keepID pour que le commit refasse le
// contrôle (le document gardé a pu disparaître, ou le doublon recevoir un
// tag, entre-temps).
func (o *Overlay) deleteDuplicate(ctx context.Context, job Job, keepID string) error {
	return o.Stager.Stage(ctx, changes.Op{
		Kind: changes.KindDocument, Target: job.ID, Label: job.Filename,
		Action: changes.Delete, BaseVer: job.Version,
		After: changes.JSON(duplicateOf{Keep: keepID}),
	})
}

// --- Lectures, superposées ---

func (o *Overlay) Get(ctx context.Context, id string) (Job, bool, error) {
	job, ok, err := o.Base.Get(ctx, id)
	if err != nil {
		return Job{}, false, err
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return Job{}, false, err
	}
	job, ok = applyJobOps(job, ok, id, ops)
	return job, ok, nil
}

// targeted : les documents visés par mes opérations en attente, tels qu'en
// base (base) et tels que je les vois (mine ; absent si supprimé en
// attente). Ce sont les seuls dont l'appartenance à un filtre peut différer
// entre la base et moi.
type targetedDoc struct {
	base, mine         Job
	inBase, existsMine bool
}

func (o *Overlay) targeted(ctx context.Context, ops []changes.Op) (map[string]targetedDoc, error) {
	out := map[string]targetedDoc{}
	for _, op := range ops {
		if op.Kind != changes.KindDocument {
			continue
		}
		if _, done := out[op.Target]; done {
			continue
		}
		base, ok, err := o.Base.Get(ctx, op.Target)
		if err != nil {
			return nil, err
		}
		mine, exists := applyJobOps(base, ok, op.Target, ops)
		out[op.Target] = targetedDoc{base: base, mine: mine, inBase: ok, existsMine: exists}
	}
	return out, nil
}

// Count compte ce que je vois : la base, plus mes modifications en
// attente. Un document que je viens de supprimer ne compte plus pour moi,
// et il compte encore pour les autres.
//
// Exact quel que soit le volume : le compte de la base pour la requête,
// corrigé des seuls documents visés par mes opérations (ceux qui sortaient
// du filtre en base et y entrent pour moi, et l'inverse). La version
// d'avant relisait la base sans limite explicite — donc 200 documents au
// plus — avant de filtrer en Go.
func (o *Overlay) Count(ctx context.Context, q ListQuery) (int, error) {
	ops, err := o.pending(ctx)
	if err != nil {
		return 0, err
	}
	n, err := o.Base.Count(ctx, q)
	if err != nil || len(ops) == 0 {
		return n, err
	}
	docs, err := o.targeted(ctx, ops)
	if err != nil {
		return 0, err
	}
	for _, d := range docs {
		if d.inBase && q.Matches(d.base) {
			n--
		}
		if d.existsMine && q.Matches(d.mine) {
			n++
		}
	}
	return n, nil
}

// List : même principe que Count. La base est interrogée avec la requête
// (et une marge égale au nombre de documents visés, qu'on retire), puis
// les documents visés sont ajoutés tels que je les vois s'ils
// correspondent ; tri et limite appliqués ensuite.
func (o *Overlay) List(ctx context.Context, q ListQuery) ([]Job, error) {
	ops, err := o.pending(ctx)
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return o.Base.List(ctx, q) // rien en attente : le cas courant
	}
	docs, err := o.targeted(ctx, ops)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultListLimit
	}
	wide := q
	wide.Limit = limit + len(docs)
	baseList, err := o.Base.List(ctx, wide)
	if err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(baseList)+len(docs))
	for _, j := range baseList {
		if _, mine := docs[j.ID]; !mine {
			out = append(out, j)
		}
	}
	for _, d := range docs {
		if !d.existsMine || !q.Matches(d.mine) {
			continue
		}
		j := d.mine
		if q.SummaryOnly {
			j.Content, j.Result, j.Thumbnail, j.Progress = nil, nil, nil, nil
		}
		out = append(out, j)
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].CreatedAt.After(out[k].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// FindByHash : un document que je supprime n'est plus un doublon pour moi.
func (o *Overlay) FindByHash(ctx context.Context, hash string) (Job, bool, error) {
	job, ok, err := o.Base.FindByHash(ctx, hash)
	if err != nil || !ok {
		return job, ok, err
	}
	ops, err := o.pending(ctx)
	if err != nil {
		return Job{}, false, err
	}
	job, ok = applyJobOps(job, ok, job.ID, ops)
	return job, ok, nil
}

// CountByFolder : la base, corrigée de mes déplacements et suppressions en
// attente.
func (o *Overlay) CountByFolder(ctx context.Context) (map[string]int, error) {
	counts, err := o.Base.CountByFolder(ctx)
	if err != nil {
		return nil, err
	}
	ops, err := o.pending(ctx)
	if err != nil || len(ops) == 0 {
		return counts, err
	}
	docs, err := o.targeted(ctx, ops)
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		if d.inBase {
			counts[d.base.FolderID]--
		}
		if d.existsMine {
			counts[d.mine.FolderID]++
		}
	}
	return counts, nil
}

// Duplicates : les groupes de la base, sans les documents que je supprime
// (en attente) et avec mes modifications (dossier, tags) ; un groupe réduit
// à un seul membre disparaît. La base est interrogée avec une marge égale
// au nombre de documents visés, comme List.
func (o *Overlay) Duplicates(ctx context.Context, limit int) ([]DuplicateGroup, bool, error) {
	ops, err := o.pending(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(ops) == 0 {
		return o.Base.Duplicates(ctx, limit)
	}
	docs, err := o.targeted(ctx, ops)
	if err != nil {
		return nil, false, err
	}
	limit = duplicateLimit(limit)
	groups, more, err := o.Base.Duplicates(ctx, limit+len(docs))
	if err != nil {
		return nil, false, err
	}
	out := make([]DuplicateGroup, 0, len(groups))
	for _, g := range groups {
		var members []Job
		for _, j := range g.Jobs {
			if d, mine := docs[j.ID]; mine {
				if !d.existsMine {
					continue
				}
				j = summarizeDuplicate(d.mine)
			}
			members = append(members, j)
		}
		if len(members) < 2 {
			continue
		}
		g.Jobs = members
		out = append(out, g)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, more, nil
}

// --- Tout le reste : la machine écrit directement ---

func (o *Overlay) Create(ctx context.Context, job Job) (Job, error) {
	return o.Base.Create(ctx, job)
}
func (o *Overlay) Update(ctx context.Context, job Job) error { return o.Base.Update(ctx, job) }
func (o *Overlay) SetThumbnail(ctx context.Context, id string, png []byte) error {
	return o.Base.SetThumbnail(ctx, id, png)
}
func (o *Overlay) SetProgress(ctx context.Context, id string, p *pipeline.Progress) error {
	return o.Base.SetProgress(ctx, id, p)
}
func (o *Overlay) WriteFile(ctx context.Context, id string, name FileName, data []byte) error {
	return o.Base.WriteFile(ctx, id, name, data)
}
func (o *Overlay) ReadFile(ctx context.Context, id string, name FileName) ([]byte, bool, error) {
	return o.Base.ReadFile(ctx, id, name)
}

// --- Application des opérations ---

type jobField struct {
	name string
	get  func(Job) any
	set  func(*Job, json.RawMessage) error
}

// jobFields : les champs d'un document qu'un humain modifie. Volontairement
// court — voir l'en-tête du type.
var jobFields = []jobField{
	{"tags", func(j Job) any { return j.Tags }, func(j *Job, v json.RawMessage) error { return json.Unmarshal(v, &j.Tags) }},
	{"comment", func(j Job) any { return j.Comment }, func(j *Job, v json.RawMessage) error { return json.Unmarshal(v, &j.Comment) }},
	{"folder_id", func(j Job) any { return j.FolderID }, func(j *Job, v json.RawMessage) error { return json.Unmarshal(v, &j.FolderID) }},
}

func jobFieldByName(name string) (jobField, bool) {
	for _, f := range jobFields {
		if f.name == name {
			return f, true
		}
	}
	return jobField{}, false
}

// applyJobOps superpose les opérations visant id. ok=false en sortie :
// « n'existe pas de mon point de vue » (inexistant, ou supprimé en
// attente).
func applyJobOps(base Job, exists bool, id string, ops []changes.Op) (Job, bool) {
	j := base
	for _, op := range ops {
		if op.Kind != changes.KindDocument || op.Target != id {
			continue
		}
		switch op.Action {
		case changes.Delete:
			exists = false
		case changes.Set:
			if !exists {
				continue
			}
			if f, ok := jobFieldByName(op.Field); ok {
				_ = f.set(&j, json.RawMessage(op.After))
			}
		}
	}
	return j, exists
}

// Applier applique les opérations en attente portant sur des documents.
type Applier struct {
	Base Store
	// Folders, s'il est donné, vérifie qu'un document n'est rangé que dans
	// un dossier qui existe encore au commit (la suppression d'un dossier
	// est immédiate, un déplacement en attente vers lui devient un
	// conflit).
	Folders FolderStore
}

func (a Applier) Kinds() []changes.Kind { return []changes.Kind{changes.KindDocument} }

func (a Applier) Apply(ctx context.Context, scope tenancy.Scope, ops []changes.Op) ([]changes.Op, []changes.Conflict, error) {
	base := a.Base.For(scope)
	id := ops[0].Target
	current, exists, err := base.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}

	var applied []changes.Op
	var conflicts []changes.Conflict
	remove := false
	// Les champs modifiés, dans l'ordre : une écriture ciblée par champ, pas
	// un remplacement du document — la leçon des jalons 23 et 39.
	set := map[string]json.RawMessage{}

	for _, op := range ops {
		switch op.Action {
		case changes.Delete:
			if !exists {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "déjà supprimé"})
				continue
			}
			if keepID := duplicateKeep(op); keepID != "" {
				// Suppression d'un doublon : le contrôle est refait sur
				// l'état de la base au commit, jamais sur celui de la mise
				// en attente.
				keep, ok, err := base.Get(ctx, keepID)
				if err != nil {
					return nil, nil, err
				}
				if !ok {
					conflicts = append(conflicts, changes.Conflict{Op: op,
						Reason: "le document à garder a été supprimé entre-temps : ce n'est plus un doublon"})
					continue
				}
				if _, err := CheckDuplicate(current, keep); err != nil {
					conflicts = append(conflicts, changes.Conflict{Op: op,
						Reason: "ce n'est plus un doublon sans perte : " + err.Error()})
					continue
				}
			}
			remove = true
			applied = append(applied, op)
		case changes.Set:
			if !exists {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "supprimé entre-temps"})
				continue
			}
			f, ok := jobFieldByName(op.Field)
			if !ok {
				conflicts = append(conflicts, changes.Conflict{Op: op, Reason: fmt.Sprintf("champ inconnu (%s)", op.Field)})
				continue
			}
			if now := changes.JSON(f.get(current)); !changes.FieldUnchanged(op, now) {
				conflicts = append(conflicts, changes.Conflict{Op: op,
					Reason: "ce champ a été modifié entre-temps", Current: now})
				continue
			}
			if op.Field == "folder_id" && a.Folders != nil {
				var folderID string
				if err := json.Unmarshal([]byte(op.After), &folderID); err != nil {
					return nil, nil, fmt.Errorf("webapp: commit folder %s: %w", id, err)
				}
				if folderID != "" {
					_, ok, err := a.Folders.For(scope).GetFolder(ctx, folderID)
					if err != nil {
						return nil, nil, err
					}
					if !ok {
						conflicts = append(conflicts, changes.Conflict{Op: op, Reason: "dossier de destination supprimé entre-temps"})
						continue
					}
				}
			}
			set[op.Field] = json.RawMessage(op.After)
			applied = append(applied, op)
		default:
			conflicts = append(conflicts, changes.Conflict{Op: op,
				Reason: fmt.Sprintf("un document ne se crée pas par un commit (%s)", op.Action)})
		}
	}

	if len(applied) == 0 {
		return nil, conflicts, nil
	}
	if remove {
		if err := base.Delete(ctx, id); err != nil {
			return nil, nil, err
		}
		return applied, conflicts, nil
	}
	for field, raw := range set {
		switch field {
		case "tags":
			var tags []string
			if err := json.Unmarshal(raw, &tags); err != nil {
				return nil, nil, fmt.Errorf("webapp: commit tags %s: %w", id, err)
			}
			if err := base.SetTags(ctx, id, tags); err != nil {
				return nil, nil, err
			}
		case "comment":
			var comment string
			if err := json.Unmarshal(raw, &comment); err != nil {
				return nil, nil, fmt.Errorf("webapp: commit comment %s: %w", id, err)
			}
			if err := base.SetComment(ctx, id, comment); err != nil {
				return nil, nil, err
			}
		case "folder_id":
			var folderID string
			if err := json.Unmarshal(raw, &folderID); err != nil {
				return nil, nil, fmt.Errorf("webapp: commit folder %s: %w", id, err)
			}
			if err := base.SetFolder(ctx, id, folderID); err != nil {
				return nil, nil, err
			}
		}
	}
	return applied, conflicts, nil
}
