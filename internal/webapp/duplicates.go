package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/changes"

	"golang.org/x/text/unicode/norm"
)

// Doublons (ticket « Utilise Claude pour trier les documents ») : l'import
// refuse un fichier dont le SHA-256 existe déjà (FindByHash), mais la base
// garde des copies importées avant ce contrôle, et des copies au contenu
// identique dont les octets diffèrent. L'assistant les trouve (Duplicates)
// et ne peut en supprimer une que si un contrôle déterministe la reconnaît
// comme la copie d'un autre document (SameContent) — jamais sur la seule
// foi du modèle.

// DuplicateReason : pourquoi deux documents sont des doublons.
type DuplicateReason string

const (
	// ReasonHash : même fichier, octet pour octet (SHA-256).
	ReasonHash DuplicateReason = "hash"
	// ReasonNameSize : même nom (sans casse) et même taille, quand l'un
	// des deux n'a pas d'empreinte (document importé avant son calcul).
	ReasonNameSize DuplicateReason = "name_size"
)

// DefaultDuplicateLimit / MaxDuplicateLimit bornent Store.Duplicates.
const (
	DefaultDuplicateLimit = 50
	MaxDuplicateLimit     = 200
)

// DuplicateGroup : des documents du même environnement reconnus comme
// copies les uns des autres, du plus ancien au plus récent. Les jobs sont
// des résumés (ni fichier, ni résultat, ni miniature, ni texte).
type DuplicateGroup struct {
	Reason DuplicateReason
	Key    string
	Jobs   []Job
}

var (
	// ErrNotDuplicate : le contrôle déterministe ne reconnaît pas le
	// document comme une copie de celui à garder.
	ErrNotDuplicate = errors.New("webapp: ce document n'est pas un doublon avéré du document à garder")
	// ErrDeleteNeedsChangeset : la suppression d'un doublon passe toujours
	// par la validation de l'utilisateur, donc par le changeset.
	ErrDeleteNeedsChangeset = errors.New("webapp: supprimer un doublon demande le changeset (validation par l'utilisateur)")
)

// normalizeName : un nom de fichier comparable (NFC, sans casse, sans
// espaces autour).
func normalizeName(s string) string {
	return strings.ToLower(norm.NFC.String(strings.TrimSpace(s)))
}

// SameContent dit si b est une copie de a, et pourquoi — le contrôle
// déterministe des suppressions. Un document n'est jamais le doublon de
// lui-même.
//
// Deux empreintes connues tranchent seules : égales, c'est le même
// fichier ; différentes, les octets diffèrent de façon prouvée (deux
// classeurs du même modèle, deux IMG_0001.JPG, un contrat signé et son
// brouillon) et ce n'est jamais un doublon, quels que soient le nom, la
// taille ou le texte. Le nom et la taille ne servent que si une empreinte
// manque. Le texte seul n'est jamais une preuve : une version signée et
// son brouillon ont la même couche texte.
func SameContent(a, b Job) (DuplicateReason, bool) {
	if a.ID == b.ID {
		return "", false
	}
	if a.SourceHash != "" && b.SourceHash != "" {
		if a.SourceHash == b.SourceHash {
			return ReasonHash, true
		}
		return "", false
	}
	if a.Size > 0 && a.Size == b.Size && normalizeName(a.Filename) != "" && normalizeName(a.Filename) == normalizeName(b.Filename) {
		return ReasonNameSize, true
	}
	return "", false
}

// CheckDuplicate : le contrôle complet avant de supprimer doomed comme
// copie de keep — refait au commit, car l'un ou l'autre a pu changer
// entre-temps. Refusé si l'un est en traitement, si ce n'est pas un
// doublon avéré, ou si doomed porte un commentaire ou des tags que keep
// n'a pas (ils seraient perdus).
func CheckDuplicate(doomed, keep Job) (DuplicateReason, error) {
	for _, j := range []Job{doomed, keep} {
		if j.Status == StatusPending || j.Status == StatusRunning {
			return "", fmt.Errorf("webapp: %s est en traitement : réessaie quand il sera terminé", j.Filename)
		}
	}
	reason, same := SameContent(keep, doomed)
	if !same {
		return "", fmt.Errorf("%w (%s / %s)", ErrNotDuplicate, doomed.Filename, keep.Filename)
	}
	if c := strings.TrimSpace(doomed.Comment); c != "" && c != strings.TrimSpace(keep.Comment) {
		return "", fmt.Errorf("webapp: %s porte un commentaire que %s n'a pas : il serait perdu", doomed.Filename, keep.Filename)
	}
	kept := map[string]bool{}
	for _, t := range keep.Tags {
		kept[strings.ToLower(strings.TrimSpace(t))] = true
	}
	for _, t := range doomed.Tags {
		if !kept[strings.ToLower(strings.TrimSpace(t))] {
			return "", fmt.Errorf("webapp: %s porte le tag %q que %s n'a pas : il serait perdu", doomed.Filename, t, keep.Filename)
		}
	}
	return reason, nil
}

// duplicateOf : ce que porte (After) l'opération de suppression d'un
// doublon, pour que le commit refasse le contrôle.
type duplicateOf struct {
	Keep string `json:"duplicate_of"`
}

// duplicateKeep : le document à garder d'une suppression de doublon (""
// pour une suppression ordinaire).
func duplicateKeep(op changes.Op) string {
	if op.After == "" {
		return ""
	}
	var d duplicateOf
	if json.Unmarshal([]byte(op.After), &d) != nil {
		return ""
	}
	return d.Keep
}

func duplicateLimit(limit int) int {
	if limit <= 0 {
		return DefaultDuplicateLimit
	}
	return min(limit, MaxDuplicateLimit)
}

func nameSizeKey(j Job) string {
	return normalizeName(j.Filename) + "|" + strconv.FormatInt(j.Size, 10)
}

// summarizeDuplicate retire d'un membre de groupe ce qu'on n'affiche pas.
func summarizeDuplicate(j Job) Job {
	j.Content, j.Result, j.Thumbnail, j.Progress, j.SearchText = nil, nil, nil, nil, ""
	return j
}

// groupJobs regroupe des jobs par clé (clé vide : ignoré), groupes de deux
// au moins.
func groupJobs(jobs []Job, reason DuplicateReason, key func(Job) string) []DuplicateGroup {
	by := map[string][]Job{}
	var order []string
	for _, j := range jobs {
		k := key(j)
		if k == "" {
			continue
		}
		if _, seen := by[k]; !seen {
			order = append(order, k)
		}
		by[k] = append(by[k], j)
	}
	var out []DuplicateGroup
	for _, k := range order {
		out = append(out, DuplicateGroup{Reason: reason, Key: k, Jobs: by[k]})
	}
	return out
}

// mergeDuplicateGroups réunit les groupes par hash et par nom+taille : un
// groupe par nom+taille entièrement compris dans un groupe par hash
// n'apprend rien et est retiré. Membres du plus ancien au plus récent,
// groupes de moins de deux retirés, groupes triés par leur plus ancien
// membre, coupés à limit (more : il y en avait d'autres).
func mergeDuplicateGroups(hash, name []DuplicateGroup, limit int) ([]DuplicateGroup, bool) {
	limit = duplicateLimit(limit)
	hashOf := map[string]string{} // id -> clé de son groupe par hash
	var out []DuplicateGroup
	add := func(g DuplicateGroup) {
		if len(g.Jobs) < 2 {
			return
		}
		jobs := make([]Job, len(g.Jobs))
		for i, j := range g.Jobs {
			jobs[i] = summarizeDuplicate(j)
		}
		sort.SliceStable(jobs, func(i, k int) bool {
			if !jobs[i].CreatedAt.Equal(jobs[k].CreatedAt) {
				return jobs[i].CreatedAt.Before(jobs[k].CreatedAt)
			}
			return jobs[i].ID < jobs[k].ID
		})
		g.Jobs = jobs
		out = append(out, g)
	}
	for _, g := range hash {
		if len(g.Jobs) < 2 {
			continue
		}
		for _, j := range g.Jobs {
			hashOf[j.ID] = g.Key
		}
		add(g)
	}
	for _, g := range name {
		// Un groupe par nom et taille dont tous les membres ont une
		// empreinte n'est pas un groupe de doublons : leurs empreintes,
		// différentes ou déjà regroupées, tranchent seules.
		missing := false
		for _, j := range g.Jobs {
			missing = missing || j.SourceHash == ""
		}
		if !missing {
			continue
		}
		covered := len(g.Jobs) > 0
		first := ""
		for i, j := range g.Jobs {
			h, ok := hashOf[j.ID]
			if i == 0 {
				first = h
			}
			if !ok || h != first {
				covered = false
				break
			}
		}
		if !covered {
			add(g)
		}
	}
	sort.SliceStable(out, func(i, k int) bool {
		a, b := out[i].Jobs[0].CreatedAt, out[k].Jobs[0].CreatedAt
		if !a.Equal(b) {
			return a.Before(b)
		}
		return out[i].Key < out[k].Key
	})
	if len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

// Duplicates : les groupes de doublons tels que je les vois (mes
// suppressions en attente comprises).
func (m *JobManager) Duplicates(ctx context.Context, limit int) ([]DuplicateGroup, bool, error) {
	return m.db(ctx).Duplicates(ctx, limit)
}

// DeleteDuplicate met en attente la suppression du document id, copie du
// document keepID — jamais une suppression directe : elle attend le commit
// (et, pour l'assistant, la validation de l'utilisateur). Refusé si le
// contrôle déterministe ne reconnaît pas un doublon, si l'un des deux est
// introuvable, si le document est en traitement, ou s'il porte un
// commentaire ou des tags que l'autre n'a pas (ils seraient perdus).
func (m *JobManager) DeleteDuplicate(ctx context.Context, id, keepID string) (DuplicateReason, error) {
	if m.Staged == nil || m.Stager == nil || m.scopeOf(ctx).Background() {
		return "", ErrDeleteNeedsChangeset
	}
	if id == keepID {
		return "", fmt.Errorf("%w (même document)", ErrNotDuplicate)
	}
	db := m.db(ctx)
	doomed, ok, err := db.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("webapp: document %s introuvable", id)
	}
	keep, ok, err := db.Get(ctx, keepID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("webapp: document à garder %s introuvable", keepID)
	}
	reason, err := CheckDuplicate(doomed, keep)
	if err != nil {
		return "", err
	}
	o, ok := db.(*Overlay)
	if !ok {
		return "", ErrDeleteNeedsChangeset
	}
	if err := o.deleteDuplicate(ctx, doomed, keepID); err != nil {
		return "", err
	}
	m.Changes.Record(ctx, jobOp(doomed, "", changes.Delete))
	return reason, nil
}
