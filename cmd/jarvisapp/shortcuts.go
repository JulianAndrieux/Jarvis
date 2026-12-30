package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Accès rapide à Jarvis » : la fenêtre Ctrl+K (recherche globale
// et question à l'assistant), le favori « Envoyer à Jarvis » et la page
// Raccourcis. Tout est en GET et ne modifie rien : le favori ouvre Jarvis
// avec un brouillon pré-rempli, seul un clic sur Envoyer (un POST de la
// même origine, cf. internal/webguard) pose la question.

const (
	// MaxSharedText : longueur maximale du texte sélectionné reçu par le
	// favori — bornée dans le navigateur, puis ici.
	MaxSharedText    = 10000
	maxSharedURL     = 2000
	maxSharedTitle   = 300
	maxQuickQuestion = 2000
	// maxSearchQuery : longueur maximale d'une recherche Ctrl+K.
	maxSearchQuery = 200
	// quickPerSource : résultats affichés par source (on en lit un de plus
	// pour savoir s'il y en a d'autres).
	quickPerSource = 5
)

func (s *Server) shortcutsRoutes(r chi.Router) {
	r.Get("/search", s.handleSearch)
	r.Get("/shortcuts", s.handleShortcuts)
}

// clipRunes borne s à n caractères (runes, pas octets) ; true : coupé.
func clipRunes(s string, n int) (string, bool) {
	r := []rune(s)
	if len(r) <= n {
		return s, false
	}
	return string(r[:n]), true
}

// sharedDraft compose le brouillon de question à partir des paramètres du
// favori (q, text, url, title). shared : quelque chose a été reçu ;
// truncated : le texte sélectionné a été coupé.
func sharedDraft(q url.Values) (draft string, shared, truncated bool) {
	question, _ := clipRunes(strings.TrimSpace(q.Get("q")), maxQuickQuestion)
	text, truncated := clipRunes(strings.TrimSpace(q.Get("text")), MaxSharedText)
	title, _ := clipRunes(strings.Join(strings.Fields(q.Get("title")), " "), maxSharedTitle)
	link := sharedURL(strings.TrimSpace(q.Get("url")))

	var parts []string
	if question != "" {
		parts = append(parts, question)
	}
	if text != "" {
		parts = append(parts, "Texte sélectionné :\n"+text)
	}
	switch {
	case link != "" && title != "":
		parts = append(parts, "Source : "+title+" <"+link+">")
	case link != "":
		parts = append(parts, "Source : <"+link+">")
	case title != "":
		parts = append(parts, "Source : "+title)
	}
	draft = strings.Join(parts, "\n\n")
	return draft, draft != "", truncated
}

// sharedURL : l'adresse de la page d'origine, seulement si c'est une URL
// http(s) de longueur raisonnable ("" sinon).
func sharedURL(raw string) string {
	if raw == "" || len(raw) > maxSharedURL {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return raw
}

var (
	hostName = regexp.MustCompile(`^[A-Za-z0-9.\-]+(:[0-9]{1,5})?$`)
	hostIPv6 = regexp.MustCompile(`^\[[0-9a-fA-F:]+\](:[0-9]{1,5})?$`)
)

// jarvisOrigin : l'origine de Jarvis vue par le navigateur, à partir de
// l'hôte de la requête, validé strictement (il finit dans du JavaScript).
func jarvisOrigin(r *http.Request) (string, bool) {
	host := r.Host
	if !hostName.MatchString(host) && !hostIPv6.MatchString(host) {
		return "", false
	}
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.HasSuffix(host, "]") {
		if p, err := strconv.Atoi(host[i+1:]); err != nil || p > 65535 {
			return "", false
		}
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + host, true
}

// bookmarkletJS : le favori « Envoyer à Jarvis ». Il ne contient que
// l'origine de Jarvis et du code fixe — ni jeton, ni environnement, ni
// user — et ne fait qu'ouvrir un onglet (GET) : rien n'est soumis.
func bookmarkletJS(origin string) string {
	return "javascript:(function(){var s=String(window.getSelection()).slice(0," + strconv.Itoa(MaxSharedText) + ");" +
		"window.open('" + origin + "/assistant?text='+encodeURIComponent(s)" +
		"+'&url='+encodeURIComponent(location.href.slice(0," + strconv.Itoa(maxSharedURL) + "))" +
		"+'&title='+encodeURIComponent(document.title.slice(0," + strconv.Itoa(maxSharedTitle) + ")),'_blank','noopener');})();"
}

func (s *Server) bookmarklet(r *http.Request) string {
	if o, ok := jarvisOrigin(r); ok {
		return bookmarkletJS(o)
	}
	return ""
}

// quickInput : ce que les sources ont rendu pour une recherche Ctrl+K.
type quickInput struct {
	Query     string
	Jobs      []webapp.Job
	JobsErr   error
	SkipMail  bool
	Mails     []mail.Mail
	MailsErr  error
	SkipNotes bool
	Notes     []notes.Note
	NotesErr  error
	Tasks     []notes.Task
	TasksErr  error
}

func quickSection(title, icon, moreHref string, err error, items []templates.QuickItem) templates.QuickSection {
	sec := templates.QuickSection{Title: title, Icon: icon, MoreHref: moreHref}
	if err != nil {
		sec.Error = "illisible"
		return sec
	}
	if len(items) > quickPerSource {
		items, sec.More = items[:quickPerSource], true
	}
	sec.Items = items
	return sec
}

// quickResultsView : les résultats par source, dans l'ordre Documents,
// Emails, Notes, Tâches ; une source illisible est notée sans faire
// échouer les autres.
func quickResultsView(in quickInput) templates.QuickResultsView {
	q := url.Values{"q": {in.Query}}
	v := templates.QuickResultsView{Query: in.Query, AskHref: "/assistant?" + q.Encode()}

	var docs []templates.QuickItem
	for _, j := range in.Jobs {
		docs = append(docs, templates.QuickItem{Href: "/documents/" + url.PathEscape(j.ID), Label: j.Filename, Detail: j.DocType})
	}
	all := url.Values{"q": {in.Query}, "scope": {"all"}}
	v.Sections = append(v.Sections, quickSection("Documents", "📄", "/documents?"+all.Encode(), in.JobsErr, docs))

	if !in.SkipMail {
		var items []templates.QuickItem
		for _, m := range in.Mails {
			from := m.From.Name
			if from == "" {
				from = m.From.Email
			}
			items = append(items, templates.QuickItem{Href: "/emails/" + url.PathEscape(m.ID), Label: m.Subject, Detail: from})
		}
		v.Sections = append(v.Sections, quickSection("Emails", "📧", "/emails?"+q.Encode(), in.MailsErr, items))
	}
	if !in.SkipNotes {
		var items []templates.QuickItem
		for _, n := range in.Notes {
			items = append(items, templates.QuickItem{Href: "/notes/" + url.PathEscape(n.ID), Label: n.Title})
		}
		v.Sections = append(v.Sections, quickSection("Notes", "📝", "/notes?"+q.Encode(), in.NotesErr, items))

		items = nil
		needle := strings.ToLower(in.Query)
		for _, t := range in.Tasks {
			if t.Done || !strings.Contains(strings.ToLower(t.Title), needle) {
				continue
			}
			// Les tâches vivent dans la section « À faire » de la page des
			// notes (l'ancien onglet Tâches y redirige).
			items = append(items, templates.QuickItem{Href: todoAnchor, Label: t.Title, Detail: t.Due})
		}
		v.Sections = append(v.Sections, quickSection("Tâches", "✅", todoAnchor, in.TasksErr, items))
	}
	return v
}

// handleSearch : la recherche globale de la fenêtre Ctrl+K (fragment).
// Chaque lecture passe par la portée de la requête : environnement courant,
// mes modifications en attente comprises.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q, _ := clipRunes(strings.TrimSpace(r.URL.Query().Get("q")), maxSearchQuery)
	if len([]rune(q)) < 2 {
		renderPage(w, r, http.StatusOK, templates.QuickResults(templates.QuickResultsView{Hint: "Tape au moins 2 caractères pour chercher dans tes documents, emails, notes et tâches."}), "quick results")
		return
	}
	ctx := r.Context()
	in := quickInput{Query: q, SkipMail: s.Mail == nil, SkipNotes: s.Notes == nil}
	in.Jobs, in.JobsErr = s.Jobs.List(ctx, webapp.ListQuery{Search: q, Limit: quickPerSource + 1, SummaryOnly: true})
	if s.Mail != nil {
		in.Mails, in.MailsErr = s.Mail.DB(ctx).List(ctx, mail.Query{Search: q, Limit: quickPerSource + 1})
	}
	if s.Notes != nil {
		db := s.Notes.DB(ctx)
		in.Notes, in.NotesErr = db.ListNotes(ctx, notes.NoteQuery{Search: q})
		in.Tasks, in.TasksErr = db.ListTasks(ctx, notes.TaskQuery{})
	}
	renderPage(w, r, http.StatusOK, templates.QuickResults(quickResultsView(in)), "quick results")
}

func (s *Server) handleShortcuts(w http.ResponseWriter, r *http.Request) {
	v := templates.ShortcutsView{Bookmarklet: s.bookmarklet(r), AssistantEnabled: s.Assistant != nil}
	renderPage(w, r, http.StatusOK, templates.ShortcutsPage(v), "shortcuts")
}
