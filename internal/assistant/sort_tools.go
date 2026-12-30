package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Trier les documents (ticket « Utilise Claude pour trier les
// documents ») : parcourir la bibliothèque par lots, créer des dossiers,
// trouver les doublons et en supprimer — une suppression attend toujours la
// validation de l'utilisateur, et seul un doublon avéré (contrôle
// déterministe, webapp.SameContent) peut l'être.

const (
	// maxListDocuments : documents rendus par list_documents, au plus.
	maxListDocuments = 50
	// maxExcerpt : caractères de l'extrait de texte d'un document listé.
	maxExcerpt = 300
	// maxDuplicateGroups : groupes rendus par find_duplicate_documents.
	maxDuplicateGroups = 50
	// maxCreateDepth / maxCreateName bornent create_folder.
	maxCreateDepth = 5
	maxCreateName  = 80
)

type listedDoc struct {
	docSummary
	Excerpt string `json:"excerpt,omitempty"`
}

type duplicateDoc struct {
	docSummary
	Size int64 `json:"size"`
}

func excerptOf(text string) string {
	return clip(strings.Join(strings.Fields(text), " "), maxExcerpt)
}

func (t *Toolbox) sortTools() []toolDef {
	return []toolDef{
		{
			name: "list_documents",
			desc: "Liste les documents d'un dossier par lots, du plus récent au plus ancien, avec un extrait de leur texte — pour trier sans tout relire. Pagination : repasse next_before dans before. Ne se limite pas au projet de la conversation.",
			props: map[string]any{
				"folder":      str("Chemin d'un dossier (ex. /Assurances ; « / » : la racine). Absent : toute la bibliothèque."),
				"direct_only": map[string]any{"type": "boolean", "description": "Seulement les documents rangés directement dans ce dossier, pas dans ses sous-dossiers (avec « / » : les documents non rangés)."},
				"before":      str("Curseur rendu par l'appel précédent (next_before)."),
				"limit":       integer("Nombre de documents (50 au plus)."),
			},
			run: func(ctx context.Context, raw json.RawMessage) (any, outcome, error) {
				var in struct {
					Folder     string `json:"folder"`
					DirectOnly bool   `json:"direct_only"`
					Before     string `json:"before"`
					Limit      int    `json:"limit"`
				}
				if err := args(raw, &in); err != nil {
					return nil, outcome{}, err
				}
				limit := in.Limit
				if limit <= 0 || limit > maxListDocuments {
					limit = maxListDocuments
				}
				q := webapp.ListQuery{Limit: limit, SummaryOnly: true}
				if in.Before != "" {
					before, err := time.Parse(time.RFC3339Nano, in.Before)
					if err != nil {
						return nil, outcome{}, fmt.Errorf("curseur before illisible (repasse next_before tel quel) : %w", err)
					}
					q.CreatedBefore = before
				}
				tree, err := t.Jobs.FolderTree(ctx)
				if err != nil {
					return nil, outcome{}, err
				}
				link := "/documents"
				label := "toute la bibliothèque"
				if strings.TrimSpace(in.Folder) != "" {
					id, err := resolveFolder(tree, in.Folder)
					if err != nil {
						return nil, outcome{}, err
					}
					label = tree.Path(id)
					switch {
					case in.DirectOnly:
						q.FolderFilter, q.Folders = true, []string{id}
					case id != "":
						q.FolderFilter, q.Folders = true, tree.Descendants(id)
					}
					if id != "" {
						link = "/documents?folder=" + id
					}
				}
				jobs, err := t.Jobs.List(ctx, q)
				if err != nil {
					return nil, outcome{}, err
				}
				out := make([]listedDoc, 0, len(jobs))
				for _, j := range jobs {
					out = append(out, listedDoc{docSummary: docOf(j, tree), Excerpt: excerptOf(j.SearchText)})
				}
				res := map[string]any{"documents": out}
				if len(jobs) == limit {
					res["next_before"] = jobs[len(jobs)-1].CreatedAt.UTC().Format(time.RFC3339Nano)
				}
				return res, outcome{summary: fmt.Sprintf("Documents de %s : %d", label, len(out)), link: link}, nil
			},
		},
		{
			name: "create_folder", action: true, direct: true,
			desc: "Crée un dossier dans la bibliothèque (chemin, ex. /Impôts/2025 ; les dossiers parents manquants sont créés). Sans effet s'il existe déjà. S'applique tout de suite. Préfère peu de dossiers parlants (par thème, puis par année).",
			props: map[string]any{
				"path": str("Chemin du dossier à créer (5 niveaux au plus, 80 caractères par nom)."),
			},
			required: []string{"path"},
			run: func(ctx context.Context, raw json.RawMessage) (any, outcome, error) {
				var in struct {
					Path string `json:"path"`
				}
				if err := args(raw, &in); err != nil {
					return nil, outcome{}, err
				}
				names, err := webapp.ParseFolderPath(in.Path)
				if err != nil {
					return nil, outcome{}, err
				}
				switch {
				case len(names) == 0:
					return nil, outcome{}, errors.New("chemin vide : donne le dossier à créer (ex. /Impôts/2025)")
				case len(names) > maxCreateDepth:
					return nil, outcome{}, fmt.Errorf("%d niveaux de dossiers au plus", maxCreateDepth)
				}
				for _, n := range names {
					if utf8.RuneCountInString(n) > maxCreateName {
						return nil, outcome{}, fmt.Errorf("nom de dossier de plus de %d caractères : %q", maxCreateName, clip(n, 40))
					}
				}
				tree, err := t.Jobs.FolderTree(ctx)
				if err != nil {
					return nil, outcome{}, err
				}
				_, existed := tree.Resolve(in.Path)
				id, err := t.Jobs.EnsureFolderPath(ctx, in.Path)
				if err != nil {
					return nil, outcome{}, err
				}
				if tree, err = t.Jobs.FolderTree(ctx); err != nil {
					return nil, outcome{}, err
				}
				path := tree.Path(id)
				summary := "Dossier créé : " + path
				if existed {
					summary = "Dossier déjà présent : " + path
				}
				return map[string]any{"created": !existed, "path": path}, outcome{summary: summary, link: "/documents?folder=" + id}, nil
			},
		},
		{
			name: "find_duplicate_documents",
			desc: "Trouve les groupes de doublons de la bibliothèque : même fichier (hash) ou même nom et même taille. Documents du plus ancien au plus récent. Garde le plus ancien ou le mieux rangé et supprime les autres avec delete_duplicate_document.",
			props: map[string]any{
				"limit": integer("Nombre de groupes (50 au plus)."),
			},
			run: func(ctx context.Context, raw json.RawMessage) (any, outcome, error) {
				var in struct {
					Limit int `json:"limit"`
				}
				if len(raw) > 0 && string(raw) != "null" {
					if err := args(raw, &in); err != nil {
						return nil, outcome{}, err
					}
				}
				limit := in.Limit
				if limit <= 0 || limit > maxDuplicateGroups {
					limit = maxDuplicateGroups
				}
				groups, more, err := t.Jobs.Duplicates(ctx, limit)
				if err != nil {
					return nil, outcome{}, err
				}
				tree, err := t.Jobs.FolderTree(ctx)
				if err != nil {
					return nil, outcome{}, err
				}
				type group struct {
					Reason    string         `json:"reason"`
					Documents []duplicateDoc `json:"documents"`
				}
				out := make([]group, 0, len(groups))
				for _, g := range groups {
					docs := make([]duplicateDoc, 0, len(g.Jobs))
					for _, j := range g.Jobs {
						docs = append(docs, duplicateDoc{docSummary: docOf(j, tree), Size: j.Size})
					}
					out = append(out, group{Reason: string(g.Reason), Documents: docs})
				}
				return map[string]any{"groups": out, "more": more},
					outcome{summary: fmt.Sprintf("Doublons : %d groupe(s)", len(out)), link: "/documents"}, nil
			},
		},
		{
			name: "delete_duplicate_document", action: true, alwaysHold: true,
			desc: "Supprime un document qui est un doublon avéré d'un autre (même fichier, ou même nom et même taille quand l'un des deux n'a pas d'empreinte) — vérifié par Jarvis, refusé sinon, ou si un commentaire ou des tags seraient perdus. Attend TOUJOURS la validation de l'utilisateur.",
			props: map[string]any{
				"id":      str("Identifiant du document à supprimer (la copie)."),
				"keep_id": str("Identifiant du document à garder (l'original)."),
			},
			required: []string{"id", "keep_id"},
			run: func(ctx context.Context, raw json.RawMessage) (any, outcome, error) {
				var in struct {
					ID     string `json:"id"`
					KeepID string `json:"keep_id"`
				}
				if err := args(raw, &in); err != nil {
					return nil, outcome{}, err
				}
				doomed, err := t.job(ctx, in.ID)
				if err != nil {
					return nil, outcome{}, err
				}
				keep, err := t.job(ctx, in.KeepID)
				if err != nil {
					return nil, outcome{}, err
				}
				reason, err := t.Jobs.DeleteDuplicate(ctx, doomed.ID, keep.ID)
				if err != nil {
					return nil, outcome{}, err
				}
				return map[string]any{"deleted": doomed.ID, "kept": keep.ID, "reason": string(reason)},
					outcome{summary: fmt.Sprintf("Doublon supprimé : %s (copie de %s)", doomed.Filename, keep.Filename), link: "/documents/" + keep.ID}, nil
			},
		},
	}
}
