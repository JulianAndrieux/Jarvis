package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// fileTools : créer un fichier (tableur ou document) rangé dans Documents.
// Une action directe : déposer un fichier n'est pas une modification de
// données, il s'applique tout de suite, même en mode validation.
func (t *Toolbox) fileTools() []toolDef {
	return []toolDef{{
		name: "create_file", action: true, direct: true,
		desc: "Crée un fichier rangé dans Documents (tag assistant) : tableur xlsx ou csv (columns, rows : texte et nombres, jamais de formule — une formule reste du texte) ou document docx ou pdf (markdown ; images et HTML non repris, liens écrits en texte). Limites : 5000 lignes, 50 colonnes, 200 000 caractères. Donne ensuite le lien du document.",
		props: map[string]any{
			"format":   map[string]any{"type": "string", "enum": []string{"xlsx", "csv", "docx", "pdf"}, "description": "xlsx ou csv : un tableur ; docx ou pdf : un document."},
			"filename": str("Nom du fichier, sans extension."),
			"title":    str("Titre du document (docx, pdf) ; absent : le nom du fichier."),
			"columns":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Noms des colonnes du tableur (ligne d'en-tête)."},
			"rows": map[string]any{"type": "array", "description": "Lignes du tableur : chaque ligne est un tableau de cellules (texte, nombre, booléen ou null).",
				"items": map[string]any{"type": "array", "items": map[string]any{"type": []string{"string", "number", "boolean", "null"}}}},
			"markdown": str("Contenu du document (docx, pdf) en Markdown : titres, listes, tableaux, gras, italique, code."),
			"folder":   str("Chemin d'un dossier existant (ex. /Finances) ; absent ou « / » : la racine."),
		},
		required: []string{"format", "filename"},
		run: func(ctx context.Context, raw json.RawMessage) (any, outcome, error) {
			var in struct {
				Format   string   `json:"format"`
				Filename string   `json:"filename"`
				Title    string   `json:"title"`
				Columns  []string `json:"columns"`
				Rows     [][]any  `json:"rows"`
				Markdown *string  `json:"markdown"`
				Folder   string   `json:"folder"`
			}
			if err := args(raw, &in); err != nil {
				return nil, outcome{}, err
			}
			format := strings.ToLower(strings.TrimSpace(in.Format))
			sheet := format == "xlsx" || format == "csv"
			switch {
			case format != "xlsx" && format != "csv" && format != "docx" && format != "pdf":
				return nil, outcome{}, fmt.Errorf("format %q inconnu : xlsx, csv, docx ou pdf", in.Format)
			case sheet && in.Markdown != nil:
				return nil, outcome{}, fmt.Errorf("un tableur (%s) se remplit avec columns et rows, pas markdown", format)
			case !sheet && (in.Columns != nil || in.Rows != nil):
				return nil, outcome{}, fmt.Errorf("un document (%s) se remplit avec markdown, pas columns ni rows", format)
			}
			tree, err := t.Jobs.FolderTree(ctx)
			if err != nil {
				return nil, outcome{}, err
			}
			folderID := ""
			if strings.Trim(strings.TrimSpace(in.Folder), "/") != "" {
				if folderID, err = resolveFolder(tree, in.Folder); err != nil {
					return nil, outcome{}, err
				}
			}
			var made filegen.Output
			if sheet {
				s, err := filegen.ParseCells(in.Columns, in.Rows)
				if err != nil {
					return nil, outcome{}, err
				}
				made, err = t.Files.Spreadsheet(ctx, in.Filename, format, s)
				if err != nil {
					return nil, outcome{}, err
				}
			} else {
				md := ""
				if in.Markdown != nil {
					md = *in.Markdown
				}
				made, err = t.Files.Document(ctx, in.Filename, format, in.Title, md)
				if err != nil {
					return nil, outcome{}, err
				}
			}
			res, err := t.Jobs.CreateGenerated(ctx, webapp.GeneratedFile{
				Filename: made.Filename, Content: made.Content, PDF: made.PDF,
				Preview: made.Preview, PreviewMIME: made.PreviewMIME, Text: made.Text,
				Tags: []string{"assistant"}, FolderID: folderID,
			})
			if err != nil {
				return nil, outcome{}, err
			}
			if tree, err = t.Jobs.FolderTree(ctx); err != nil {
				return nil, outcome{}, err
			}
			link := "/documents/" + res.Job.ID
			download := link + "/original"
			out := map[string]any{"document": docOf(res.Job, tree), "duplicate": res.Duplicate, "download": download, "link": link}
			if made.Warning != "" {
				out["warning"] = made.Warning
			}
			summary := fmt.Sprintf("Fichier créé : %s (%s)", res.Job.Filename, res.Path)
			if res.Duplicate {
				summary = fmt.Sprintf("Fichier déjà présent : %s (%s)", res.Job.Filename, res.Path)
			}
			return out, outcome{summary: summary, link: link, download: download}, nil
		},
	}}
}
