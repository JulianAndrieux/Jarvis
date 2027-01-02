package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Dossiers de la bibliothèque (ticket « Documents : dossiers ») : l'arbre,
// les actions sur un dossier, le rangement des documents, et l'import qui
// garde l'arborescence (formulaire, dossier entier, API).

func (s *Server) folderRoutes(r chi.Router) {
	r.Post("/folders", s.handleFolderCreate)
	r.Post("/folders/{id}/rename", s.handleFolderRename)
	r.Post("/folders/{id}/move", s.handleFolderMove)
	r.Delete("/folders/{id}", s.handleFolderDelete)
	r.Post("/documents/move", s.handleDocumentsMove)
	r.Post("/documents/{id}/folder", s.handleDocumentFolder)
	// Import par programme (un script sous Windows, un autre poste) : mêmes
	// contrôles que le reste — session, origine (une page d'un autre site ne
	// peut pas l'appeler depuis un navigateur).
	r.Post("/api/documents/import", s.handleAPIImport)
}

// foldersEnabled : les dossiers sont configurés.
func (s *Server) foldersEnabled() bool { return s.Jobs != nil && s.Jobs.Folders != nil }

// folderError traduit l'erreur d'une action de dossier : refus expliqué
// (200, message affiché au-dessus de la grille), dossier inconnu (404),
// le reste (500).
func folderError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, webapp.ErrFolderNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, webapp.ErrFolderExists), errors.Is(err, webapp.ErrFolderNotEmpty),
		errors.Is(err, webapp.ErrFolderCycle), errors.Is(err, webapp.ErrInvalidFolderName),
		errors.Is(err, webapp.ErrFoldersDisabled):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if rerr := templates.FolderMessage(err.Error()).Render(r.Context(), w); rerr != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: render folder message: %v\n", rerr)
		}
	default:
		serverError(w, err)
	}
}

func folderURL(id string) string {
	if id == "" {
		return "/documents"
	}
	return "/documents?folder=" + id
}

func (s *Server) handleFolderCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	f, err := s.Jobs.CreateFolder(r.Context(), r.FormValue("parent"), r.FormValue("name"))
	if err != nil {
		folderError(w, r, err)
		return
	}
	w.Header().Set("HX-Redirect", folderURL(f.ID))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleFolderRename(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.Jobs.RenameFolder(r.Context(), id, r.FormValue("name")); err != nil {
		folderError(w, r, err)
		return
	}
	w.Header().Set("HX-Redirect", folderURL(id))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleFolderMove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.Jobs.MoveFolder(r.Context(), id, r.FormValue("parent")); err != nil {
		folderError(w, r, err)
		return
	}
	s.afterMove(w, r, id)
}

// afterMove : réponse d'un déplacement réussi. Depuis le glisser-déposer
// (then=stay, option features.FolderDragDrop), la page courante est
// rechargée, comme l'Explorateur reste où il est ; sinon, comme avant, on
// ouvre dest.
func (s *Server) afterMove(w http.ResponseWriter, r *http.Request, dest string) {
	if r.FormValue("then") == "stay" && s.Features.Enabled(features.FolderDragDrop) {
		w.Header().Set("HX-Refresh", "true")
	} else {
		w.Header().Set("HX-Redirect", folderURL(dest))
	}
	w.WriteHeader(http.StatusOK)
}

// handleFolderDelete supprime un dossier vide et ramène à son parent.
func (s *Server) handleFolderDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tree, err := s.Jobs.FolderTree(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	f, ok := tree.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.Jobs.DeleteFolder(r.Context(), id); err != nil {
		folderError(w, r, err)
		return
	}
	parent := f.ParentID
	if _, ok := tree.Get(parent); !ok {
		parent = ""
	}
	w.Header().Set("HX-Redirect", folderURL(parent))
	w.WriteHeader(http.StatusOK)
}

// handleDocumentsMove range la sélection de la grille dans un dossier.
func (s *Server) handleDocumentsMove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	ids := r.Form["ids"]
	if len(ids) == 0 {
		http.Error(w, "aucun document sélectionné", http.StatusBadRequest)
		return
	}
	folder := r.FormValue("folder")
	if _, err := s.Jobs.MoveDocuments(r.Context(), ids, folder); err != nil {
		if errors.Is(err, webapp.ErrFolderNotFound) || errors.Is(err, webapp.ErrFoldersDisabled) {
			folderError(w, r, err)
			return
		}
		// Un échec partiel : les autres sont rangés, le message nomme les
		// documents restés en place.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		templates.FolderMessage("Déplacement incomplet : "+err.Error()).Render(r.Context(), w)
		return
	}
	s.afterMove(w, r, folder)
}

// handleDocumentFolder range un document depuis sa fiche.
func (s *Server) handleDocumentFolder(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.Jobs.SetFolder(r.Context(), id, r.FormValue("folder")); err != nil {
		if errors.Is(err, webapp.ErrFolderNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		folderError(w, r, err)
		return
	}
	job, ok, err := s.Jobs.Get(r.Context(), id)
	if err != nil {
		serverError(w, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.FolderForm(id, s.folderInfo(r, job), true).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render folder form %s: %v\n", id, err)
	}
}

// folderInfo : le dossier d'un document pour sa fiche.
func (s *Server) folderInfo(r *http.Request, job webapp.Job) templates.FolderInfo {
	if !s.foldersEnabled() {
		return templates.FolderInfo{}
	}
	tree, err := s.Jobs.FolderTree(r.Context())
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: dossiers : %v\n", err)
		return templates.FolderInfo{}
	}
	id := job.FolderID
	if _, ok := tree.Get(id); !ok {
		id = ""
	}
	return templates.FolderInfo{Enabled: true, ID: id, Path: tree.Path(id), Options: folderOptions(tree)}
}

func folderOptions(tree *webapp.FolderTree) []templates.FolderOption {
	all := tree.All()
	out := make([]templates.FolderOption, len(all))
	for i, e := range all {
		out[i] = templates.FolderOption{ID: e.Folder.ID, Path: e.Path}
	}
	return out
}

// --- Bibliothèque ---

func (s *Server) handleDocuments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typeFilter := q.Get("type")
	filters := templates.DocumentFilters{Search: q.Get("q"), From: q.Get("from"), To: q.Get("to"), Folder: q.Get("folder"), Scope: q.Get("scope")}
	query := webapp.ListQuery{Search: filters.Search, Format: typeFilter, SummaryOnly: true}
	query.CreatedFrom, query.CreatedBefore, filters.Error = importDateRange(filters.From, filters.To)
	// Liste blanche : seul le statut « indexé » (import en masse, sans IA)
	// est exposé comme filtre.
	if q.Get("status") == string(webapp.StatusIndexed) {
		query.Status = webapp.StatusIndexed
		filters.Status = string(webapp.StatusIndexed)
	}

	v := templates.DocumentsView{Filters: filters, Types: typeFilters(typeFilter), Searching: filters.Active(), Assistant: s.Assistant != nil}
	var tree *webapp.FolderTree
	if s.foldersEnabled() {
		var err error
		tree, err = s.Jobs.FolderTree(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		folderID := filters.Folder
		if folderID != "" {
			if _, ok := tree.Get(folderID); !ok {
				http.NotFound(w, r)
				return
			}
		}
		counts, err := s.Jobs.CountByFolder(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		v.Folders = true
		v.FolderID = folderID
		if folderID != "" {
			// « Traiter les N documents de ce dossier avec l'IA » :
			// sous-dossiers compris.
			v.FolderAICount, _ = s.Jobs.CountFolderForAI(r.Context(), folderID)
		}
		for _, f := range tree.Breadcrumb(folderID) {
			v.Breadcrumb = append(v.Breadcrumb, templates.FolderOption{ID: f.ID, Path: tree.Path(f.ID)})
		}
		open := map[string]bool{}
		for _, c := range v.Breadcrumb {
			open[c.ID] = true
		}
		v.Tree = buildFolderNodes(tree, "", counts, open, folderID)
		v.RootCount = counts[""]
		v.Subfolders = buildFolderNodes(tree, folderID, counts, nil, "")
		for i := range v.Subfolders {
			v.Subfolders[i].Children = nil
		}
		v.Options = folderOptions(tree)
		v.DragDrop = s.Features.Enabled(features.FolderDragDrop)

		switch {
		case v.Searching && (filters.Scope == "all" || folderID == ""):
			// Partout : aucun filtre de dossier.
		case v.Searching:
			query.FolderFilter, query.Folders = true, tree.Descendants(folderID)
		default:
			query.FolderFilter, query.Folders = true, []string{folderID}
		}
	}

	jobs, err := s.Jobs.List(r.Context(), query)
	if err != nil {
		http.Error(w, "erreur de lecture des documents : "+err.Error(), http.StatusInternalServerError)
		return
	}
	v.Docs = make([]templates.DocumentRow, len(jobs))
	for i, j := range jobs {
		v.Docs[i] = documentRow(j, "2006-01-02 15:04")
		if tree != nil && v.Searching {
			if _, ok := tree.Get(j.FolderID); ok {
				v.Docs[i].FolderPath = tree.Path(j.FolderID)
			}
		}
	}
	v.Total = len(jobs)
	if limit := webapp.DefaultListLimit; len(jobs) >= limit {
		if n, err := s.Jobs.Count(r.Context(), query); err == nil {
			v.Total = n
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.DocumentsPage(v).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render documents: %v\n", err)
	}
}

// buildFolderNodes : les enfants de parent, chacun avec le nombre de
// documents de tout son sous-arbre. open : les dossiers à déplier.
func buildFolderNodes(tree *webapp.FolderTree, parent string, counts map[string]int, open map[string]bool, current string) []templates.FolderNode {
	var out []templates.FolderNode
	for _, f := range tree.Children(parent) {
		n := templates.FolderNode{ID: f.ID, Parent: parent, Name: f.Name, Open: open[f.ID], Current: f.ID == current && current != ""}
		for _, d := range tree.Descendants(f.ID) {
			n.Count += counts[d]
		}
		n.Children = buildFolderNodes(tree, f.ID, counts, open, current)
		out = append(out, n)
	}
	return out
}

// --- Import ---

// importItem : un fichier reçu et son dossier de destination (chemin).
type importItem struct {
	header *multipart.FileHeader
	folder string
	err    error
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// joinRelative : le dossier d'un fichier dont le chemin relatif est rel
// (« Docs/sous/a.pdf » → dest/Docs/sous). Un chemin qui remonte (« .. »),
// absolu ou vide est refusé.
func joinRelative(dest, rel string) (string, error) {
	rel = strings.ReplaceAll(rel, `\`, "/")
	if rel == "" || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("chemin relatif invalide : %q", rel)
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".." || part == "." {
			return "", fmt.Errorf("chemin relatif invalide : %q", rel)
		}
	}
	dir := path.Dir(rel)
	if dir == "." {
		return dest, nil
	}
	full := strings.TrimSuffix(dest, "/") + "/" + dir
	if !strings.HasPrefix(full, "/") {
		full = "/" + full
	}
	if _, err := webapp.ParseFolderPath(full); err != nil {
		return "", err
	}
	return full, nil
}

// handleSubmitFiles accepte des fichiers de tous types (champ « file »
// répété), un dossier entier (« dirfile » + « path ») et un dossier de
// destination ; une carte par fichier — suivi, doublon ou erreur.
func (s *Server) handleSubmitFiles(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadTotal)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	var items []importItem
	for _, h := range r.MultipartForm.File["file"] {
		items = append(items, importItem{header: h, folder: strings.TrimSpace(first(r.MultipartForm.Value["folder"]))})
	}
	dirItems, err := pairPaths(r.MultipartForm, "dirfile")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	items = append(items, dirItems...)
	if len(items) == 0 {
		http.Error(w, "fichier manquant", http.StatusBadRequest)
		return
	}

	// Import en masse (« stocker et indexer ») : aucun modèle à l'import, le
	// traitement IA se lance ensuite à la demande.
	indexOnly := first(r.MultipartForm.Value["mode"]) == "index"

	// Réponse mise en tampon : le statut (507 si Atlas est plein) n'est
	// connu qu'après avoir essayé.
	var out bytes.Buffer
	bw := &bufferWriter{ResponseWriter: w, buf: &out}
	imported, stopped := 0, false
	for i, it := range items {
		res, err := s.importOne(r, it, indexOnly)
		name := html.EscapeString(it.header.Filename)
		switch {
		case errors.Is(err, webapp.ErrStorageFull):
			// Une seule fois pour tout l'import, pas une erreur par fichier.
			stopped = true
			fmt.Fprintf(&out, `<div class="card"><div class="error-box">%s<br>%d fichier(s) importé(s), %d non importé(s).</div></div>`,
				html.EscapeString(webapp.StorageFullMessage), imported, len(items)-i)
		case err != nil:
			fmt.Fprintf(&out, `<div class="card"><div class="error-box">%s : %s</div></div>`, name, html.EscapeString(err.Error()))
		case res.Duplicate:
			if rerr := templates.DuplicateCard(it.header.Filename, res.Job.ID, res.Job.Filename, res.Job.FolderID, res.Path).Render(r.Context(), bw); rerr != nil {
				fmt.Fprintf(os.Stderr, "jarvisapp: render duplicate: %v\n", rerr)
			}
		case indexOnly:
			imported++
			// Pas de carte qui se sonde : des milliers de fichiers peuvent
			// partir d'un coup.
			fmt.Fprintf(&out, `<div class="card"><p class="status-done"><strong>%s</strong> : stocké, indexation en file (sans IA) — <a href="/documents/%s">voir</a></p></div>`,
				name, url.PathEscape(res.Job.ID))
		default:
			imported++
			s.renderJob(bw, r, res.Job)
		}
		if stopped {
			break
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// HTMX n'insère pas une réponse en erreur : 200 pour lui, 507 sinon.
	if stopped && r.Header.Get("HX-Request") == "" {
		w.WriteHeader(http.StatusInsufficientStorage)
	}
	w.Write(out.Bytes())
}

// pairPaths : les fichiers du champ field, chacun rangé selon le chemin
// relatif de même rang (champ « path »). Sans aucun chemin : à la
// destination. Un nombre différent : erreur.
func pairPaths(form *multipart.Form, field string) ([]importItem, error) {
	dest := strings.TrimSpace(first(form.Value["folder"]))
	files := form.File[field]
	paths := form.Value["path"]
	if len(paths) > 0 && len(paths) != len(files) {
		return nil, fmt.Errorf("%d chemin(s) pour %d fichier(s) : envoi incohérent, rien n'est importé", len(paths), len(files))
	}
	items := make([]importItem, len(files))
	for i, h := range files {
		items[i] = importItem{header: h, folder: dest}
		if len(paths) > 0 {
			items[i].folder, items[i].err = joinRelative(dest, paths[i])
		}
	}
	return items, nil
}

// importOne lit et importe un fichier reçu ; indexOnly : « stocker et
// indexer » (sans modèle).
func (s *Server) importOne(r *http.Request, it importItem, indexOnly bool) (webapp.SubmitResult, error) {
	if it.err != nil {
		return webapp.SubmitResult{}, it.err
	}
	if it.header.Size > maxUploadFileSize {
		return webapp.SubmitResult{}, fmt.Errorf("fichier trop volumineux (%s, maximum %s)", templates.HumanSize(it.header.Size), templates.HumanSize(maxUploadFileSize))
	}
	content, err := readUploaded(it.header)
	if err != nil {
		return webapp.SubmitResult{}, err
	}
	return s.Jobs.SubmitFile(r.Context(), webapp.Submission{Filename: it.header.Filename, Content: content, Folder: it.folder, IndexOnly: indexOnly})
}

// apiImportResult : le sort d'un fichier envoyé à l'API d'import.
type apiImportResult struct {
	File           string `json:"file"`
	Status         string `json:"status"` // imported, duplicate, error, not_imported (Atlas plein)
	ID             string `json:"id,omitempty"`
	Folder         string `json:"folder,omitempty"`
	ExistingID     string `json:"existing_id,omitempty"`
	ExistingFolder string `json:"existing_folder,omitempty"`
	Error          string `json:"error,omitempty"`
}

// handleAPIImport : POST /api/documents/import — multipart, champ
// « folder » (destination), fichiers « file », et pour chacun, facultatif,
// son chemin relatif « path » (dans le même ordre). Réponse JSON, un
// résultat par fichier. « mode=index » : import en masse « stocker et
// indexer » (sans modèle) — le mode de l'import du PC. Atlas plein : l'import
// s'arrête au premier refus, réponse 507 avec StorageFullMessage et les
// fichiers restants en « not_imported ».
func (s *Server) handleAPIImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadTotal)
	writeJSON := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(http.StatusBadRequest, map[string]string{"error": "formulaire multipart invalide : " + err.Error()})
		return
	}
	items, err := pairPaths(r.MultipartForm, "file")
	if err != nil {
		writeJSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(items) == 0 {
		writeJSON(http.StatusBadRequest, map[string]string{"error": "aucun fichier (champ « file »)"})
		return
	}
	indexOnly := first(r.MultipartForm.Value["mode"]) == "index"
	results := make([]apiImportResult, 0, len(items))
	for i, it := range items {
		out := apiImportResult{File: it.header.Filename}
		res, err := s.importOne(r, it, indexOnly)
		switch {
		case errors.Is(err, webapp.ErrStorageFull):
			// Une seule erreur pour tout l'import : ce fichier et les
			// suivants ne sont pas importés.
			for _, rest := range items[i:] {
				results = append(results, apiImportResult{File: rest.header.Filename, Status: "not_imported"})
			}
			writeJSON(http.StatusInsufficientStorage, map[string]any{"error": webapp.StorageFullMessage, "results": results})
			return
		case err != nil:
			out.Status, out.Error = "error", err.Error()
		case res.Duplicate:
			out.Status, out.ExistingID, out.ExistingFolder = "duplicate", res.Job.ID, res.Path
		default:
			out.Status, out.ID, out.Folder = "imported", res.Job.ID, res.Path
		}
		results = append(results, out)
	}
	writeJSON(http.StatusOK, map[string]any{"results": results})
}

// --- Journal et changeset : des chemins, pas des identifiants ---

// describeFolderOp : une opération qui porte un identifiant de dossier
// (ranger un document, déplacer un dossier) se lit en chemins.
func describeFolderOp(o changes.Op, tree *webapp.FolderTree) string {
	label := ""
	switch {
	case o.Kind == changes.KindDocument && o.Field == "folder_id":
		label = "dossier"
	case o.Kind == changes.KindFolder && o.Field == "parent_id":
		label = "dossier parent"
	case o.Kind == changes.KindFolder && o.Field == "name":
		return "nom : " + shortJSON(o.Before) + " → " + shortJSON(o.After)
	default:
		return describeOp(o)
	}
	return label + " : " + folderPathOf(o.Before, tree) + " → " + folderPathOf(o.After, tree)
}

func folderPathOf(raw string, tree *webapp.FolderTree) string {
	var id string
	if err := json.Unmarshal([]byte(raw), &id); err != nil || id == "" {
		return "/"
	}
	if tree == nil {
		return "(dossier)"
	}
	if _, ok := tree.Get(id); !ok {
		return "(dossier supprimé)"
	}
	return tree.Path(id)
}
