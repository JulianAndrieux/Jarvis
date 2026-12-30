package main

import (
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Jalon 55 : l'assistant — une conversation où Claude cherche et agit dans
// les données de Jarvis par ses outils (internal/assistant).

func (s *Server) assistantRoutes(r chi.Router) {
	r.Get("/assistant", s.handleAssistant)
	r.Post("/assistant", s.handleAssistantStart)
	// Déclarée avant /assistant/{id}/… : chi préfère de toute façon le
	// segment statique, mais l'ordre dit l'intention.
	r.Get("/assistant/settings", s.handleAssistantSettingsPage)
	r.Post("/assistant/settings", s.handleAssistantSettings)
	r.Post("/assistant/settings/model", s.handleAssistantModel)
	r.Post("/assistant/preferences/{pref}/update", s.handleAssistantPreferenceUpdate)
	r.Post("/assistant/preferences/{pref}/delete", s.handleAssistantPreferenceDelete)
	r.Post("/assistant/{id}/preferences/{pref}/retain", s.handleAssistantPreferenceRetain)
	r.Post("/assistant/{id}/preferences/{pref}/ignore", s.handleAssistantPreferenceIgnore)
	r.Post("/assistant/{id}/changes/commit", s.handleAssistantCommitReply)
	r.Post("/assistant/{id}/changes/{op}/commit", s.handleAssistantCommitOp)
	r.Post("/assistant/{id}/changes/{op}/discard", s.handleAssistantDiscardOp)
	r.Get("/assistant/{id}", s.handleAssistantConversation)
	r.Get("/assistant/{id}/thread", s.handleAssistantThread)
	r.Post("/assistant/{id}/messages", s.handleAssistantAsk)
	r.Post("/assistant/{id}/delete", s.handleAssistantDelete)
	s.scheduleRoutes(r)
}

func (s *Server) assistantEnabled(w http.ResponseWriter, r *http.Request) bool {
	if s.Assistant == nil {
		http.NotFound(w, r)
		return false
	}
	return true
}

func (s *Server) assistantView(r *http.Request, errMsg, draft string) (templates.AssistantView, error) {
	list, err := s.Assistant.List(r.Context())
	if err != nil {
		return templates.AssistantView{}, err
	}
	now := time.Now()
	v := templates.AssistantView{Error: errMsg, Draft: draft, ValidationAvailable: s.Assistant.Validation, ClaudePause: s.claudePause(), Folder: s.currentFolder(r),
		WebAvailable: s.Assistant.WebAvailable(r.Context()), Bookmarklet: s.bookmarklet(r)}
	mode, err := s.Assistant.Mode(r.Context())
	if err != nil {
		return templates.AssistantView{}, err
	}
	v.Mode = string(mode)
	for _, o := range s.Assistant.ModelOptions() {
		v.Models = append(v.Models, templates.AssistantModelOption{ID: o.ID, Label: o.Label, Local: o.Local})
	}
	if len(v.Models) > 0 {
		opt, err := s.Assistant.ModelChoice(r.Context())
		if err != nil {
			return templates.AssistantView{}, err
		}
		v.Model, v.ModelLabel, v.ModelLocal = opt.ID, opt.Label, opt.Local
	}
	for _, c := range list {
		row := templates.AssistantConvRow{
			ID: c.ID, Title: c.Title, When: c.UpdatedAt.Local().Format("02/01 15:04"),
			Running: c.Active(now, s.Assistant.BusyLimit()), Scheduled: c.ScheduleID != "",
		}
		if o, ok := s.modelOption(c.Model); ok {
			row.Model = o.Label
		}
		v.Conversations = append(v.Conversations, row)
	}
	if err := s.withSchedules(r, &v); err != nil {
		return templates.AssistantView{}, err
	}
	if err := s.withPreferences(r, &v); err != nil {
		return templates.AssistantView{}, err
	}
	if s.Projects != nil {
		list, err := s.Projects.List(r.Context())
		if err != nil {
			return templates.AssistantView{}, err
		}
		for _, p := range list {
			v.Projects = append(v.Projects, templates.ProjectOption{ID: p.ID, Label: p.Name})
		}
		v.ProjectID = r.URL.Query().Get("project")
	}
	return v, nil
}

func (s *Server) handleAssistant(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	// Favori « Envoyer à Jarvis » ou lien de Ctrl+K : le brouillon est
	// pré-rempli, rien n'est envoyé (aucune conversation créée).
	draft, shared, truncated := sharedDraft(r.URL.Query())
	v, err := s.assistantView(r, "", draft)
	if err != nil {
		serverError(w, err)
		return
	}
	v.Shared, v.SharedTruncated = shared, truncated
	q := r.URL.Query()
	if s.openNewForm(r, shared) {
		s.withNewModel(&v, q.Get("new"))
	} else {
		// La dernière conversation ordinaire (pas celle d'une consigne
		// planifiée), à continuer sur place.
		cur, ok, err := s.latestConversation(r)
		if err != nil {
			serverError(w, err)
			return
		}
		if ok {
			t, ok := s.threadWithPending(w, r, cur, nil)
			if !ok {
				return
			}
			v.Current = &t
			// La présentation suit le modèle de cette conversation.
			v.WebAvailable = t.WebAvailable
			if t.ModelLabel != "" {
				v.ModelLabel, v.ModelLocal = t.ModelLabel, t.ModelLocal
			}
		}
	}
	renderPage(w, r, http.StatusOK, templates.AssistantPage(v), "assistant")
}

// openNewForm : la page doit ouvrir le formulaire d'une nouvelle discussion
// plutôt que la dernière conversation — « Nouvelle discussion » (?new=),
// un brouillon partagé (favori, Ctrl+K), ou un lien depuis un dossier ou
// un projet.
func (s *Server) openNewForm(r *http.Request, shared bool) bool {
	q := r.URL.Query()
	for _, k := range []string{"new", "folder", "project"} {
		if strings.TrimSpace(q.Get(k)) != "" {
			return true
		}
	}
	return shared
}

// modelOption : l'option de modèle proposée d'identifiant id.
func (s *Server) modelOption(id string) (assistant.ModelOption, bool) {
	if id == "" {
		return assistant.ModelOption{}, false
	}
	for _, o := range s.Assistant.ModelOptions() {
		if o.ID == id {
			return o, true
		}
	}
	return assistant.ModelOption{}, false
}

// withNewModel : le formulaire vierge ouvre la discussion avec ce modèle,
// s'il est proposé (sinon : le modèle par défaut, sans champ caché).
func (s *Server) withNewModel(v *templates.AssistantView, id string) {
	o, ok := s.modelOption(id)
	if !ok {
		return
	}
	v.NewModel, v.NewModelLabel = o.ID, o.Label
	v.ModelLabel, v.ModelLocal, v.WebAvailable = o.Label, o.Local, o.Web
}

// latestConversation : ma conversation ordinaire la plus récente, relue
// avec ses messages (List ne les porte pas).
func (s *Server) latestConversation(r *http.Request) (assistant.Conversation, bool, error) {
	list, err := s.Assistant.List(r.Context())
	if err != nil {
		return assistant.Conversation{}, false, err
	}
	for _, c := range list {
		if c.ScheduleID != "" {
			continue
		}
		conv, ok, err := s.Assistant.Get(r.Context(), c.ID)
		if err != nil || ok {
			return conv, ok, err
		}
	}
	return assistant.Conversation{}, false, nil
}

// handleAssistantSettingsPage : l'onglet « Paramètres et historique ».
func (s *Server) handleAssistantSettingsPage(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	v, err := s.assistantView(r, "", "")
	if err != nil {
		serverError(w, err)
		return
	}
	renderPage(w, r, http.StatusOK, templates.AssistantSettingsPage(v), "assistant settings")
}

// currentFolder : le dossier courant (chemin) passé à la page de
// l'assistant, si les dossiers existent.
func (s *Server) currentFolder(r *http.Request) string {
	if !s.foldersEnabled() {
		return ""
	}
	return strings.TrimSpace(r.URL.Query().Get("folder"))
}

func (s *Server) handleAssistantStart(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	// Un projet inconnu (ou d'un autre environnement) : 404 avant tout
	// import de fichier joint. Un formulaire multipart est lu ici, borné
	// comme dans parseAsk (qui ne le relit pas).
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadTotal)
		if perr := r.ParseMultipartForm(32 << 20); perr != nil {
			http.Error(w, "formulaire invalide : "+perr.Error(), http.StatusBadRequest)
			return
		}
	}
	projectID := strings.TrimSpace(r.FormValue("project_id"))
	if projectID != "" {
		if s.Projects == nil {
			http.NotFound(w, r)
			return
		}
		if _, ok, perr := s.Projects.Get(r.Context(), projectID); perr != nil {
			serverError(w, perr)
			return
		} else if !ok {
			http.NotFound(w, r)
			return
		}
	}
	// Le modèle de la nouvelle discussion (vide : le réglage du user). Un
	// modèle inconnu est refusé avant tout import ; le web suit ce modèle.
	model := strings.TrimSpace(r.FormValue("model"))
	webOK := s.Assistant.WebAvailable(r.Context())
	var err error
	status := http.StatusBadRequest
	in := askInput{Text: r.FormValue("text")}
	if model != "" {
		if o, ok := s.modelOption(model); ok {
			webOK = o.Web
		} else {
			err = fmt.Errorf("%w : %q", assistant.ErrUnknownModel, model)
		}
	}
	if err == nil {
		in, status, err = s.parseAsk(w, r, webOK)
	}
	var conv assistant.Conversation
	if err == nil {
		conv, err = s.Assistant.StartQuestion(r.Context(), assistant.Question{Text: in.Text, Attachments: in.Att, Web: in.Web, ProjectID: projectID, Model: model})
		if errors.Is(err, projects.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
	}
	if err != nil {
		// Refusée (vide, trop longue, fichier refusé, web indisponible) : la
		// saisie est rendue avec la raison.
		v, lerr := s.assistantView(r, err.Error(), in.Text)
		if lerr != nil {
			serverError(w, lerr)
			return
		}
		v.Folder, v.ProjectID = in.Folder, projectID
		s.withNewModel(&v, model)
		renderPage(w, r, status, templates.AssistantPage(v), "assistant")
		return
	}
	http.Redirect(w, r, "/assistant/"+conv.ID, http.StatusSeeOther)
}

// attachField : le champ des fichiers joints à une question.
const attachField = "file"

// parseAsk lit une question (formulaire simple ou multipart) et importe ses
// fichiers joints dans Documents — le même chemin que l'import (formats,
// conversion, file, doublons), tag « assistant », dans le dossier courant
// si les dossiers existent. status : le code à rendre avec err. Le web
// demandé alors qu'il n'est pas disponible est refusé avant tout import.
func (s *Server) parseAsk(w http.ResponseWriter, r *http.Request, webOK bool) (in askInput, status int, err error) {
	status = http.StatusBadRequest
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		in = askInput{Text: r.FormValue("text"), Web: r.FormValue("web") != ""}
		if strings.TrimSpace(in.Text) == "" {
			// La fenêtre Ctrl+K pose sa saisie sous le nom q.
			in.Text = r.FormValue("q")
		}
		if in.Web && !webOK {
			return in, status, assistant.ErrWebUnavailable
		}
		return in, status, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadTotal)
	if perr := r.ParseMultipartForm(32 << 20); perr != nil {
		return in, status, fmt.Errorf("formulaire invalide : %v", perr)
	}
	in.Text = first(r.MultipartForm.Value["text"])
	in.Web = first(r.MultipartForm.Value["web"]) != ""
	if s.foldersEnabled() {
		in.Folder = strings.TrimSpace(first(r.MultipartForm.Value["folder"]))
	}
	if in.Web && !webOK {
		return in, status, assistant.ErrWebUnavailable
	}
	files := r.MultipartForm.File[attachField]
	if len(files) > assistant.MaxAttachments {
		return in, status, fmt.Errorf("%d fichiers au plus par question", assistant.MaxAttachments)
	}
	if len(files) > 0 && s.Jobs == nil {
		return in, status, errors.New("les documents ne sont pas disponibles : fichier non joint")
	}
	var done []string
	for _, h := range files {
		res, ierr := s.importAttachment(r, h, in.Folder)
		if ierr != nil {
			msg := h.Filename + " : " + ierr.Error()
			if errors.Is(ierr, webapp.ErrStorageFull) {
				msg, status = webapp.StorageFullMessage, http.StatusInsufficientStorage
			}
			if len(done) > 0 {
				msg += " (déjà importés dans Documents : " + strings.Join(done, ", ") + ")"
			}
			in.Att = nil
			return in, status, errors.New(msg)
		}
		done = append(done, h.Filename)
		in.Att = append(in.Att, assistant.Attachment{
			DocID: res.Job.ID, Filename: res.Job.Filename, Format: res.Job.Format,
			Status: string(res.Job.Status), Duplicate: res.Duplicate,
		})
	}
	return in, status, nil
}

// askInput : une question lue dans un formulaire.
type askInput struct {
	Text, Folder string
	Att          []assistant.Attachment
	// Web : la case « autoriser le web pour cette question » est cochée.
	Web bool
}

// importAttachment importe un fichier joint. Un doublon n'est ni réimporté
// ni tagué (on ne modifie pas en silence un document existant).
func (s *Server) importAttachment(r *http.Request, h *multipart.FileHeader, folder string) (webapp.SubmitResult, error) {
	if h.Size > maxUploadFileSize {
		return webapp.SubmitResult{}, fmt.Errorf("fichier trop volumineux (%s, maximum %s)", templates.HumanSize(h.Size), templates.HumanSize(maxUploadFileSize))
	}
	content, err := readUploaded(h)
	if err != nil {
		return webapp.SubmitResult{}, err
	}
	return s.Jobs.SubmitFile(r.Context(), webapp.Submission{Filename: h.Filename, Content: content, Tags: []string{"assistant"}, Folder: folder})
}

// assistantThread charge une conversation ; found=false : la réponse (404
// ou erreur) est déjà écrite.
func (s *Server) assistantThread(w http.ResponseWriter, r *http.Request) (templates.AssistantThread, bool) {
	conv, ok, err := s.Assistant.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return templates.AssistantThread{}, false
	}
	if !ok {
		// Introuvable, ou la conversation d'un autre : même réponse.
		http.NotFound(w, r)
		return templates.AssistantThread{}, false
	}
	s.markScheduleSeen(r, conv)
	return s.threadWithPending(w, r, conv, nil)
}

// threadWithPending : la conversation, avec sous chaque réponse ses
// modifications en attente (conflicts : ceux du commit qui vient d'avoir
// lieu).
func (s *Server) threadWithPending(w http.ResponseWriter, r *http.Request, conv assistant.Conversation, conflicts map[string]changes.Conflict) (templates.AssistantThread, bool) {
	pending, err := s.assistantPendingOps(r, conv.ID)
	if err != nil {
		serverError(w, err)
		return templates.AssistantThread{}, false
	}
	var tree *webapp.FolderTree
	if len(pending) > 0 {
		tree = s.folderTree(r)
	}
	t := threadView(conv, time.Now(), s.Assistant.BusyLimit(), pending, tree, conflicts, s.attachedDocs(r, conv))
	if s.Assistant.PreferencesEnabled() {
		props, err := s.Assistant.Proposals(r.Context(), conv.ID)
		if err != nil {
			serverError(w, err)
			return templates.AssistantThread{}, false
		}
		attachProposals(&t, props)
	}
	t.ClaudePause = s.claudePause()
	t.Folder = s.currentFolder(r)
	// Le modèle et le web suivent la conversation (modèle fixé à son
	// ouverture), pas seulement le réglage du user.
	t.WebAvailable = s.Assistant.WebAvailableFor(r.Context(), conv)
	if opt, err := s.Assistant.ConversationModel(r.Context(), conv); err == nil {
		t.ModelLabel, t.ModelLocal = opt.Label, opt.Local
	}
	if conv.ProjectID != "" {
		t.ProjectID, t.ProjectName = conv.ProjectID, "(projet supprimé)"
		if s.Projects != nil {
			if p, ok, perr := s.Projects.Get(r.Context(), conv.ProjectID); perr == nil && ok {
				t.ProjectName = p.Name
			}
		}
	}
	return t, true
}

// docState : l'état actuel d'un document joint (found=false : supprimé).
type docState struct {
	job   webapp.Job
	found bool
}

// maxAttachedLookups : documents joints relus au plus par affichage.
const maxAttachedLookups = 100

// attachedDocs relit les documents joints de la conversation, pour afficher
// leur état actuel. Un document illisible (base en panne) est absent de la
// carte : l'état noté à la question est affiché.
func (s *Server) attachedDocs(r *http.Request, conv assistant.Conversation) map[string]docState {
	if s.Jobs == nil {
		return nil
	}
	out := map[string]docState{}
	tried := map[string]bool{}
	for _, m := range conv.Messages {
		for _, a := range m.Attachments {
			if tried[a.DocID] || len(tried) >= maxAttachedLookups {
				continue
			}
			tried[a.DocID] = true
			j, ok, err := s.Jobs.Get(r.Context(), a.DocID)
			if err != nil {
				continue
			}
			out[a.DocID] = docState{job: j, found: ok}
		}
	}
	return out
}

// attachmentViews : les cartes des fichiers joints d'un message.
func attachmentViews(att []assistant.Attachment, docs map[string]docState) []templates.AssistantAttachment {
	out := make([]templates.AssistantAttachment, 0, len(att))
	for _, a := range att {
		v := templates.AssistantAttachment{ID: a.DocID, Filename: a.Filename, Format: a.Format, Duplicate: a.Duplicate,
			Status: assistant.StatusLabel(a.Status)}
		if d, ok := docs[a.DocID]; ok {
			if d.found {
				v.Status = assistant.StatusLabel(string(d.job.Status))
				if d.job.Format != "" {
					v.Format = d.job.Format
				}
			} else {
				v.Missing = true
			}
		}
		out = append(out, v)
	}
	return out
}

// assistantPendingOps : mes opérations en attente produites par cette
// conversation.
func (s *Server) assistantPendingOps(r *http.Request, convID string) ([]changes.Op, error) {
	ops, err := s.pendingOps(r)
	if err != nil {
		return nil, err
	}
	var out []changes.Op
	for _, op := range ops {
		if assistantConvOf(op) == convID {
			out = append(out, op)
		}
	}
	return out, nil
}

func (s *Server) handleAssistantSettings(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	if err := s.Assistant.SetMode(r.Context(), assistant.Mode(r.FormValue("mode"))); err != nil {
		v, lerr := s.assistantView(r, err.Error(), "")
		if lerr != nil {
			serverError(w, lerr)
			return
		}
		renderPage(w, r, http.StatusBadRequest, templates.AssistantSettingsPage(v), "assistant settings")
		return
	}
	http.Redirect(w, r, "/assistant/settings", http.StatusSeeOther)
}

// handleAssistantModel : le modèle de l'assistant, au choix de l'utilisateur.
func (s *Server) handleAssistantModel(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	if err := s.Assistant.SetModel(r.Context(), r.FormValue("model")); err != nil {
		status := http.StatusBadRequest
		if !errors.Is(err, assistant.ErrUnknownModel) {
			status = http.StatusInternalServerError
		}
		v, lerr := s.assistantView(r, err.Error(), "")
		if lerr != nil {
			serverError(w, lerr)
			return
		}
		renderPage(w, r, status, templates.AssistantSettingsPage(v), "assistant settings")
		return
	}
	http.Redirect(w, r, "/assistant/settings", http.StatusSeeOther)
}

// assistantOps : la conversation de l'URL et mes opérations en attente
// qu'elle a produites ; ok=false : la réponse (404 ou erreur) est écrite.
func (s *Server) assistantOps(w http.ResponseWriter, r *http.Request) (assistant.Conversation, []changes.Op, bool) {
	if !s.assistantEnabled(w, r) || s.changesetOff(w, r) {
		return assistant.Conversation{}, nil, false
	}
	conv, ok, err := s.Assistant.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return assistant.Conversation{}, nil, false
	}
	if !ok {
		http.NotFound(w, r)
		return assistant.Conversation{}, nil, false
	}
	ops, err := s.assistantPendingOps(r, conv.ID)
	if err != nil {
		serverError(w, err)
		return assistant.Conversation{}, nil, false
	}
	return conv, ops, true
}

// commitAndRender valide les opérations ids et réaffiche la conversation,
// les conflits en place.
func (s *Server) commitAndRender(w http.ResponseWriter, r *http.Request, conv assistant.Conversation, ids []string) {
	res, err := s.Committer.CommitOps(r.Context(), scopeOf(r), ids...)
	if err != nil {
		serverError(w, err)
		return
	}
	if t, ok := s.threadWithPending(w, r, conv, conflictMap(res)); ok {
		renderPage(w, r, http.StatusOK, templates.AssistantConversationPage(t), "assistant conversation")
	}
}

// handleAssistantCommitReply : « Valider tout » d'une réponse — ses
// modifications, et seulement elles.
func (s *Server) handleAssistantCommitReply(w http.ResponseWriter, r *http.Request) {
	conv, ops, ok := s.assistantOps(w, r)
	if !ok {
		return
	}
	ref := conv.ID + "/" + r.FormValue("reply")
	var ids []string
	for _, op := range ops {
		if op.Ref == ref {
			ids = append(ids, op.ID)
		}
	}
	s.commitAndRender(w, r, conv, ids)
}

// opOf : l'opération de l'URL, si elle vient de cette conversation.
func opOf(w http.ResponseWriter, r *http.Request, ops []changes.Op) (changes.Op, bool) {
	id := chi.URLParam(r, "op")
	for _, op := range ops {
		if op.ID == id {
			return op, true
		}
	}
	http.NotFound(w, r)
	return changes.Op{}, false
}

func (s *Server) handleAssistantCommitOp(w http.ResponseWriter, r *http.Request) {
	conv, ops, ok := s.assistantOps(w, r)
	if !ok {
		return
	}
	op, ok := opOf(w, r, ops)
	if !ok {
		return
	}
	s.commitAndRender(w, r, conv, []string{op.ID})
}

func (s *Server) handleAssistantDiscardOp(w http.ResponseWriter, r *http.Request) {
	conv, ops, ok := s.assistantOps(w, r)
	if !ok {
		return
	}
	op, ok := opOf(w, r, ops)
	if !ok {
		return
	}
	scope := scopeOf(r)
	if _, err := changes.Discard(r.Context(), s.Changeset, scope.Env, scope.User, op.ID); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/assistant/"+conv.ID, http.StatusSeeOther)
}

func stepViews(steps []assistant.Step) []templates.AssistantStep {
	out := make([]templates.AssistantStep, 0, len(steps))
	for _, st := range steps {
		v := templates.AssistantStep{Summary: st.Summary, Action: st.Action, Failed: st.Failed, Error: st.Error, Pending: st.Pending, Web: st.Web}
		// Un lien vient des outils de Jarvis ; par prudence, seul un chemin
		// local est rendu cliquable.
		if localBack(st.Link, "") != "" {
			v.Link = st.Link
		}
		v.Download = localDownload(st.Download)
		out = append(out, v)
	}
	return out
}

var downloadRE = regexp.MustCompile(`^/documents/[A-Za-z0-9_-]+/original$`)

// localDownload : l'adresse de téléchargement d'un fichier créé par
// l'assistant, si c'est bien celle d'un document de Jarvis ("" sinon).
func localDownload(path string) string {
	if downloadRE.MatchString(path) {
		return path
	}
	return ""
}

// threadView : la conversation prête à afficher. pending : mes opérations
// en attente produites par cette conversation, rattachées à la réponse qui
// les a produites.
func threadView(c assistant.Conversation, now time.Time, busyLimit time.Duration, pending []changes.Op, tree *webapp.FolderTree, conflicts map[string]changes.Conflict, docs map[string]docState) templates.AssistantThread {
	t := templates.AssistantThread{ID: c.ID, Title: c.Title, Running: c.Active(now, busyLimit)}
	for _, m := range c.Messages {
		v := templates.AssistantMessage{User: m.Role == assistant.RoleUser, Text: m.Text, Error: m.Error, Limited: m.Limited,
			Steps: stepViews(m.Steps), When: m.At.Local().Format("02/01 15:04"), ReplyID: m.ReplyID, Model: m.Model,
			Auto: m.Auto, Attachments: attachmentViews(m.Attachments, docs), Web: m.Web}
		if m.ReplyID != "" {
			ref := c.ID + "/" + m.ReplyID
			for _, op := range pending {
				if op.Ref == ref {
					v.Pending = append(v.Pending, pendingEntry(op, tree, conflicts))
				}
			}
		}
		if m.CostUSD > 0 {
			v.Cost = strings.Replace(fmt.Sprintf("≈ %.2f $", m.CostUSD), ".", ",", 1)
		}
		t.Messages = append(t.Messages, v)
	}
	switch {
	case t.Running:
		t.Live, t.Since = stepViews(c.Live), c.RunStartedAt.Local().Format("15:04:05")
	case c.Running:
		// Marquée en cours mais trop ancienne : le processus qui préparait
		// la réponse a disparu (redémarrage). On le dit, et la saisie
		// redevient possible.
		t.Messages = append(t.Messages, templates.AssistantMessage{
			Error: "interrompue par un redémarrage de Jarvis — repose ta question", Steps: stepViews(c.Live),
			When: c.RunStartedAt.Local().Format("02/01 15:04"),
		})
	}
	return t
}

func (s *Server) handleAssistantConversation(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	if t, ok := s.assistantThread(w, r); ok {
		renderPage(w, r, http.StatusOK, templates.AssistantConversationPage(t), "assistant conversation")
	}
}

func (s *Server) handleAssistantThread(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	if t, ok := s.assistantThread(w, r); ok {
		renderPage(w, r, http.StatusOK, templates.AssistantThreadFragment(t), "assistant thread")
	}
}

func (s *Server) handleAssistantAsk(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	id := chi.URLParam(r, "id")
	// Conversation inconnue (ou d'un autre) : 404 avant tout import.
	conv, ok, err := s.Assistant.Get(r.Context(), id)
	if err != nil {
		serverError(w, err)
		return
	} else if !ok {
		http.NotFound(w, r)
		return
	}
	// Le web suit le modèle de la conversation.
	in, status, err := s.parseAsk(w, r, s.Assistant.WebAvailableFor(r.Context(), conv))
	if err == nil {
		err = s.Assistant.AskQuestion(r.Context(), id, assistant.Question{Text: in.Text, Attachments: in.Att, Web: in.Web})
		status = http.StatusBadRequest
	}
	switch {
	case err == nil:
		http.Redirect(w, r, "/assistant/"+id, http.StatusSeeOther)
	case errors.Is(err, assistant.ErrNotFound):
		http.NotFound(w, r)
	default:
		if errors.Is(err, assistant.ErrBusy) {
			status = http.StatusConflict
		}
		t, ok := s.assistantThread(w, r)
		if !ok {
			return
		}
		t.Error, t.Draft, t.Folder = err.Error(), in.Text, in.Folder
		renderPage(w, r, status, templates.AssistantConversationPage(t), "assistant conversation")
	}
}

func (s *Server) handleAssistantDelete(w http.ResponseWriter, r *http.Request) {
	if !s.assistantEnabled(w, r) {
		return
	}
	if err := s.Assistant.Delete(r.Context(), chi.URLParam(r, "id")); err != nil && !errors.Is(err, assistant.ErrNotFound) {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/assistant/settings#conversations", http.StatusSeeOther)
}
