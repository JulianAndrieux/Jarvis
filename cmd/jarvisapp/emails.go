package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
)

// Emails (jalon 39) : la boîte de réception relevée par mail.Service,
// triée par le modèle local ; tâches, notes et documents depuis un email.

func (s *Server) emailRoutes(r chi.Router) {
	r.Get("/emails", s.handleEmails)
	r.Post("/emails/sync", s.handleEmailSync)
	r.Get("/emails/settings", s.handleEmailSettings)
	r.Post("/emails/settings", s.handleEmailSettingsSave)
	r.Post("/emails/archive-no-reply", s.handleEmailArchiveNoReply)
	r.Get("/emails/{id}", s.handleEmail)
	r.Post("/emails/{id}/archive", s.handleEmailArchive)
	r.Post("/emails/{id}/unarchive", s.handleEmailUnarchive)
	r.Post("/emails/{id}/paid", s.handleEmailPaid)
	r.Post("/emails/{id}/unpaid", s.handleEmailUnpaid)
	r.Post("/emails/{id}/retriage", s.handleEmailRetriage)
	r.Post("/emails/{id}/task", s.handleEmailTask)
	r.Post("/emails/{id}/note", s.handleEmailNote)
	r.Post("/emails/{id}/draft", s.handleEmailDraft)
	r.Get("/emails/{id}/attachments/{index}", s.handleEmailAttachment)
	r.Post("/emails/{id}/attachments/{index}/import", s.handleEmailAttachmentImport)
}

func (s *Server) mailEnabled(w http.ResponseWriter) bool {
	if s.Mail == nil {
		http.Error(w, "emails non configurés", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// Filtres de la liste, en plus des catégories : la vue par défaut ne
// montre que les emails qui attendent une réponse, les autres sont
// masqués (« Tous » les montre). Les archivés ne sont dans aucune vue,
// sauf « Archivés ».
const (
	filterReply    = "repondre"
	filterPay      = "payer"
	filterAll      = "tous"
	filterArchived = "archives"
)

func (s *Server) handleEmails(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled(w) {
		return
	}
	ctx := r.Context()
	search, cat := r.URL.Query().Get("q"), r.URL.Query().Get("cat")
	// Sans filtre choisi : les emails à répondre, sauf pour une recherche
	// (elle porte alors sur toute la boîte).
	view := cat
	if view == "" {
		view = filterReply
		if search != "" {
			view = filterAll
		}
	}
	q := mail.Query{Search: search}
	switch view {
	case filterReply:
		q.Reply = true
	case filterPay:
		q.ToPay = true
	case filterAll:
	case filterArchived:
		q.Archive = mail.ArchiveOnly
	default:
		q.Category = mail.Category(view)
	}
	list, err := s.Mail.DB(ctx).List(ctx, q)
	if err != nil {
		serverError(w, err)
		return
	}
	if view == filterPay {
		sortByDueDate(list)
	}
	v := templates.MailListView{Status: s.Mail.Status(), Search: search, Category: cat, ReplyView: view == filterReply, Back: r.URL.RequestURI()}
	if v.ReplyView {
		v.NoReplyCount, err = s.Mail.DB(ctx).Count(ctx, mail.Query{NoReply: true})
		if err != nil {
			serverError(w, err)
			return
		}
		all, err := s.Mail.DB(ctx).Count(ctx, mail.Query{Search: search})
		if err != nil {
			serverError(w, err)
			return
		}
		pending, err := s.Mail.DB(ctx).Count(ctx, mail.Query{Search: search, Untriaged: true})
		if err != nil {
			serverError(w, err)
			return
		}
		// Un email en cours d'analyse (retrié par une nouvelle version)
		// peut encore porter Reply : ne pas le compter deux fois.
		shownPending := 0
		for _, m := range list {
			if m.Triage.Version < mail.TriageVersion {
				shownPending++
			}
		}
		v.Pending = pending - shownPending
		v.Hidden = max(all-len(list)-v.Pending, 0)
		if len(list) == mail.DefaultLimit {
			v.Hidden = 0 // liste tronquée : le compte serait faux
		}
	}
	filter := func(label, value string) templates.MailFilter {
		q := url.Values{}
		if search != "" {
			q.Set("q", search)
		}
		q.Set("cat", value)
		return templates.MailFilter{Label: label, Href: "/emails?" + q.Encode(), Active: view == value}
	}
	v.Filters = append(v.Filters, filter("↩ À répondre", filterReply), filter("💶 À payer", filterPay), filter("Tous", filterAll))
	for _, c := range mail.Categories {
		v.Filters = append(v.Filters, filter(mail.CategoryLabel(c), string(c)))
	}
	v.Filters = append(v.Filters, filter("🗄 Archivés", filterArchived))
	for _, m := range list {
		from := m.From.Name
		if from == "" {
			from = m.From.Email
		}
		row := templates.MailRow{
			ID: m.ID, From: from, Subject: m.Subject, Summary: m.Triage.Summary,
			Date: m.Date.Local().Format("02/01 15:04"), Category: m.Triage.Category,
			Unread: !m.Seen, Attachments: len(m.Attachments), TriageError: m.Triage.Error != "",
			Reply: m.Triage.Reply, Question: m.Triage.Question, Archived: m.Archived,
		}
		if m.Payment.ToPay && !m.Paid {
			row.ToPay, row.Amount, row.PayReview = true, paymentAmount(m.Payment), m.Payment.NeedsReview
			if d, err := time.Parse("2006-01-02", m.Payment.DueDate); err == nil {
				row.Due = d.Format("02/01")
			}
		}
		v.Rows = append(v.Rows, row)
	}
	renderPage(w, r, http.StatusOK, templates.EmailsPage(v), "emails")
}

func (s *Server) handleEmailSync(w http.ResponseWriter, r *http.Request) {
	if !s.mailOwner(w, r) {
		return
	}
	s.Mail.Kick()
	http.Redirect(w, r, "/emails", http.StatusSeeOther)
}

func (s *Server) handleEmailSettings(w http.ResponseWriter, r *http.Request) {
	if !s.mailOwner(w, r) {
		return
	}
	c, ok, err := s.Mail.Config()
	if err != nil {
		serverError(w, err)
		return
	}
	if c.Host == "" {
		c.Host = mail.DefaultHost
	}
	// Le mot de passe enregistré n'est jamais renvoyé à la page.
	renderPage(w, r, http.StatusOK, templates.EmailSettingsPage(templates.MailSettingsView{Host: c.Host, User: c.User, Configured: ok, Calendar: s.calendarLink(r)}), "email settings")
}

func (s *Server) handleEmailSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !s.mailOwner(w, r) {
		return
	}
	saved, ok, _ := s.Mail.Config()
	c := mail.Config{Host: r.FormValue("host"), User: r.FormValue("user"), Password: r.FormValue("password")}
	// Champ laissé vide, même adresse et même serveur : le mot de passe
	// enregistré. Serveur changé : il faut le ressaisir.
	if keepSavedPassword(saved, ok, c) {
		c.Password = saved.Password
	}
	if err := s.Mail.Configure(r.Context(), c); err != nil {
		v := templates.MailSettingsView{Host: c.Normalize().Host, User: c.User, Configured: ok, Error: err.Error(), Calendar: s.calendarLink(r)}
		renderPage(w, r, http.StatusUnprocessableEntity, templates.EmailSettingsPage(v), "email settings")
		return
	}
	http.Redirect(w, r, "/emails", http.StatusSeeOther)
}

// keepSavedPassword : le mot de passe enregistré n'est réutilisé que pour le
// même compte sur le même serveur — sinon il partirait, dans le LOGIN de la
// vérification, vers un serveur choisi par le formulaire.
func keepSavedPassword(saved mail.Config, ok bool, in mail.Config) bool {
	if !ok || in.Password != "" {
		return false
	}
	a, b := saved.Normalize(), in.Normalize()
	return a.User == b.User && strings.EqualFold(a.Host, b.Host)
}

// mailOwner : la boîte est celle de l'instance, donc du propriétaire (comme
// l'agenda) ; un membre pourrait sinon la remplacer ou faire partir le mot
// de passe enregistré. false (réponse déjà écrite, 503 ou 403) sinon.
func (s *Server) mailOwner(w http.ResponseWriter, r *http.Request) bool {
	if !s.mailEnabled(w) {
		return false
	}
	if !scopeOf(r).IsOwner() {
		http.Error(w, "la boîte mail est réservée au propriétaire de Jarvis", http.StatusForbidden)
		return false
	}
	return true
}

// email : l'email de l'URL ; false (réponse déjà écrite) sinon.
func (s *Server) email(w http.ResponseWriter, r *http.Request) (mail.Mail, bool) {
	if !s.mailEnabled(w) {
		return mail.Mail{}, false
	}
	m, ok, err := s.Mail.DB(r.Context()).Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		serverError(w, err)
		return mail.Mail{}, false
	}
	if !ok {
		http.NotFound(w, r)
		return mail.Mail{}, false
	}
	return m, true
}

func (s *Server) handleEmail(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	v := templates.MailView{
		Mail: m, To: joinAddresses(m.To), Cc: joinAddresses(m.Cc),
		Date: m.Date.Local().Format("02/01/2006 15:04"), TaskInput: m.Triage.Action,
	}
	if v.TaskInput == "" {
		v.TaskInput = m.Subject
	}
	if m.Payment.ToPay {
		v.TaskInput = mail.PaymentTaskInput(m)
	}
	v.Payment = paymentView(m)
	v.CanDraft = s.Assistant != nil && s.Mail.ConnectDrafts != nil && m.From.Email != "" && !mail.AutomatedSender(m.From.Email)
	for i := len(m.Drafts) - 1; i >= 0; i-- {
		d := m.Drafts[i]
		v.Drafts = append(v.Drafts, templates.MailDraftView{
			Date: d.CreatedAt.Local().Format("02/01/2006 15:04"), To: d.To.String(), Subject: d.Subject,
			Text: d.Text, Instruction: d.Instruction, Mailbox: d.Mailbox, InMailbox: d.InMailbox,
			Error: d.Error, ByAssistant: d.By != "",
		})
	}
	var docIDs []string
	for _, a := range m.Attachments {
		if a.DocID != "" {
			docIDs = append(docIDs, a.DocID)
		}
	}
	names := s.docNames(ctx, docIDs)
	for _, a := range m.Attachments {
		v.Attachments = append(v.Attachments, templates.MailAttachmentView{
			Index: a.Index, Filename: a.Filename, Size: templates.SizeLabel(a.Size),
			Stored: a.Stored, DocID: a.DocID, DocName: names[a.DocID],
		})
	}
	if s.Notes != nil {
		if tasks, err := s.Notes.DB(ctx).ListTasks(ctx, notes.TaskQuery{MailID: m.ID}); err == nil {
			v.Tasks = s.taskGroups(ctx, tasks, taskContext{mailID: m.ID})
		}
		if ns, err := s.Notes.DB(ctx).ListNotes(ctx, notes.NoteQuery{MailID: m.ID}); err == nil {
			v.Notes = noteCards(ns)
		}
	}
	renderPage(w, r, http.StatusOK, templates.EmailPage(v), "email")
}

func joinAddresses(list []mail.Address) string {
	parts := make([]string, len(list))
	for i, a := range list {
		parts[i] = a.String()
	}
	return strings.Join(parts, ", ")
}

func (s *Server) handleEmailRetriage(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok {
		return
	}
	if err := s.Mail.Retriage(r.Context(), m.ID); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/emails/"+m.ID, http.StatusSeeOther)
}

// handleEmailArchive range un email dans Jarvis (la boîte n'est pas
// modifiée). Depuis la liste (HTMX) : réponse vide, la ligne disparaît ;
// sinon retour à la page d'origine.
func (s *Server) handleEmailArchive(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok {
		return
	}
	if err := s.Mail.Archive(r.Context(), m.ID); err != nil {
		serverError(w, err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, localBack(r.FormValue("back"), "/emails"), http.StatusSeeOther)
}

func (s *Server) handleEmailUnarchive(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok {
		return
	}
	if err := s.Mail.Unarchive(r.Context(), m.ID); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/emails/"+m.ID, http.StatusSeeOther)
}

// handleEmailArchiveNoReply archive d'un clic les emails triés sans
// réponse attendue.
func (s *Server) handleEmailArchiveNoReply(w http.ResponseWriter, r *http.Request) {
	if !s.mailEnabled(w) {
		return
	}
	if _, err := s.Mail.ArchiveNoReply(r.Context()); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/emails", http.StatusSeeOther)
}

func (s *Server) handleEmailTask(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok || !s.notesEnabled(w) {
		return
	}
	if _, err := s.Notes.AddMailTask(r.Context(), r.FormValue("input"), m.ID); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, "/emails/"+m.ID, http.StatusSeeOther)
}

// handleEmailDraft confie la réponse à l'assistant : une conversation
// s'ouvre sur une question écrite par Jarvis, et l'assistant dépose le
// brouillon (draft_email_reply). Rien n'est jamais envoyé.
func (s *Server) handleEmailDraft(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok || !s.assistantEnabled(w, r) {
		return
	}
	conv, err := s.Assistant.Start(r.Context(), draftQuestion(m, r.FormValue("instruction")))
	if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/assistant/"+conv.ID, http.StatusSeeOther)
}

// maxDraftInstruction : la consigne de l'utilisateur, au plus.
const maxDraftInstruction = 2000

// draftQuestion : la question posée à l'assistant pour préparer une
// réponse. Sa première ligne donne le titre de la conversation.
func draftQuestion(m mail.Mail, instruction string) string {
	instruction = strings.TrimSpace(instruction)
	if r := []rune(instruction); len(r) > maxDraftInstruction {
		instruction = string(r[:maxDraftInstruction])
	}
	if instruction == "" {
		instruction = "propose une réponse adaptée"
	}
	subject := strings.TrimSpace(m.Subject)
	if subject == "" {
		subject = "(sans objet)"
	}
	return fmt.Sprintf("Réponse à « %s »\n\nPrépare une réponse à l'email « %s » de %s (id %s) : lis-le avec read_email, puis dépose le brouillon avec draft_email_reply. Consigne : %s.",
		subject, subject, m.From, m.ID, instruction)
}

// maxQuoted : le texte de l'email recopié dans une note, au plus.
const maxQuoted = 3000

func (s *Server) handleEmailNote(w http.ResponseWriter, r *http.Request) {
	m, ok := s.email(w, r)
	if !ok || !s.notesEnabled(w) {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Email de %s, le %s.\n\n", m.From, m.Date.Local().Format("02/01/2006 15:04"))
	if m.Triage.Summary != "" {
		b.WriteString(m.Triage.Summary + "\n\n")
	}
	text := []rune(strings.TrimSpace(m.Text))
	if len(text) > maxQuoted {
		text = append(text[:maxQuoted], '…')
	}
	for _, line := range strings.Split(string(text), "\n") {
		b.WriteString(strings.TrimRight("> "+line, " ") + "\n")
	}
	n, err := s.Notes.NewMailNote(r.Context(), m.ID, m.Subject, b.String())
	if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/notes?edit="+n.ID+"#note-"+n.ID, http.StatusSeeOther)
}

// attachment : la pièce jointe de l'URL et son contenu ; false (réponse
// déjà écrite) sinon — une pièce jointe non copiée (trop grosse) est
// introuvable ici.
func (s *Server) attachment(w http.ResponseWriter, r *http.Request) (mail.Mail, mail.Attachment, []byte, bool) {
	m, ok := s.email(w, r)
	if !ok {
		return m, mail.Attachment{}, nil, false
	}
	index, err := strconv.Atoi(chi.URLParam(r, "index"))
	for _, a := range m.Attachments {
		if err == nil && a.Index == index && a.Stored {
			data, found, err := s.Mail.DB(r.Context()).Attachment(r.Context(), m.ID, index)
			if err != nil {
				serverError(w, err)
				return m, a, nil, false
			}
			if found {
				return m, a, data, true
			}
		}
	}
	http.Error(w, "pièce jointe introuvable (trop volumineuse pour avoir été copiée ?)", http.StatusNotFound)
	return m, mail.Attachment{}, nil, false
}

// handleEmailAttachment sert une pièce jointe en téléchargement, jamais
// affichée par le navigateur (contenu fourni par un inconnu).
func (s *Server) handleEmailAttachment(w http.ResponseWriter, r *http.Request) {
	_, a, data, ok := s.attachment(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", a.Filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

// handleEmailAttachmentImport envoie une pièce jointe dans la
// bibliothèque (classification, extraction), une seule fois.
func (s *Server) handleEmailAttachmentImport(w http.ResponseWriter, r *http.Request) {
	m, a, data, ok := s.attachment(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if a.DocID != "" {
		if _, exists, _ := s.Jobs.Get(ctx, a.DocID); exists {
			http.Redirect(w, r, "/emails/"+m.ID, http.StatusSeeOther)
			return
		}
	}
	name := a.Filename
	if name == "" {
		name = fmt.Sprintf("piece-jointe-%d", a.Index)
	}
	job, err := s.Jobs.SubmitWithTags(context.WithoutCancel(ctx), name, data, []string{"email"})
	if err != nil {
		serverError(w, err)
		return
	}
	if err := s.Mail.DB(ctx).SetAttachmentDoc(ctx, m.ID, a.Index, job.ID); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/emails/"+m.ID, http.StatusSeeOther)
}

// mailSubjects : l'objet de chaque email demandé (vide si introuvable).
func (s *Server) mailSubjects(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	if s.Mail == nil {
		return out
	}
	for _, id := range ids {
		if _, done := out[id]; done {
			continue
		}
		if m, ok, err := s.Mail.DB(ctx).Get(ctx, id); err == nil && ok {
			out[id] = m.Subject
		} else {
			out[id] = "email"
		}
	}
	return out
}
