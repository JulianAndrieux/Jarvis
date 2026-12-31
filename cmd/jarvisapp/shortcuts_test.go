package main

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Accès rapide à Jarvis » : raccourci Ctrl+K, favori « Envoyer à
// Jarvis », page Raccourcis.

// --- Étape 1 : brouillon partagé -----------------------------------------

func TestSharedDraft_Composition(t *testing.T) {
	draft, shared, trunc := sharedDraft(url.Values{
		"q": {"Résume"}, "text": {"Bonjour"}, "url": {"https://ex.com/a"}, "title": {"Page"},
	})
	if !shared || trunc {
		t.Fatalf("shared=%v truncated=%v", shared, trunc)
	}
	parts := []string{"Résume", "Texte sélectionné :\nBonjour", "Source : Page <https://ex.com/a>"}
	at := 0
	for _, p := range parts {
		i := strings.Index(draft[at:], p)
		if i < 0 {
			t.Fatalf("brouillon %q : %q absent ou mal placé", draft, p)
		}
		at += i + len(p)
	}
}

func TestSharedDraft_Empty(t *testing.T) {
	draft, shared, trunc := sharedDraft(url.Values{})
	if draft != "" || shared || trunc {
		t.Fatalf("draft=%q shared=%v trunc=%v", draft, shared, trunc)
	}
}

func TestSharedDraft_BoundsText(t *testing.T) {
	// « ñ » : multi-octets, et absent du libellé « Texte sélectionné ».
	draft, _, trunc := sharedDraft(url.Values{"text": {strings.Repeat("ñ", MaxSharedText+1)}})
	if !trunc {
		t.Error("10 001 caractères : truncated=false")
	}
	if n := strings.Count(draft, "ñ"); n != MaxSharedText {
		t.Errorf("%d « ñ » gardés, veut %d", n, MaxSharedText)
	}
	_, _, trunc = sharedDraft(url.Values{"text": {strings.Repeat("ñ", MaxSharedText)}})
	if trunc {
		t.Error("10 000 caractères exactement : truncated=true")
	}
}

func TestSharedDraft_RejectsNonHTTPURL(t *testing.T) {
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,x", "file:///etc/passwd", "https://" + strings.Repeat("a", 2001)} {
		draft, _, _ := sharedDraft(url.Values{"text": {"t"}, "url": {bad}})
		if strings.Contains(draft, bad) || strings.Contains(draft, "Source") {
			t.Errorf("URL %.40q gardée : %q", bad, draft)
		}
	}
	for _, good := range []string{"http://ex.com/x", "https://ex.com/y?z=1"} {
		draft, _, _ := sharedDraft(url.Values{"url": {good}})
		if !strings.Contains(draft, good) {
			t.Errorf("URL %q écartée : %q", good, draft)
		}
	}
}

func TestSharedDraft_TitleSingleLine(t *testing.T) {
	draft, _, _ := sharedDraft(url.Values{"title": {"a\nb\r\nc"}, "url": {"https://ex.com"}})
	if !strings.Contains(draft, "a b c") {
		t.Errorf("titre sur plusieurs lignes : %q", draft)
	}
	draft, _, _ = sharedDraft(url.Values{"title": {strings.Repeat("x", 400)}})
	if n := strings.Count(draft, "x"); n != 300 {
		t.Errorf("titre de %d caractères, veut 300", n)
	}
}

// --- Étape 2 : pré-remplissage de GET /assistant ---------------------------

// textareaContent : le contenu du champ de question.
func textareaContent(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<textarea name="text"`)
	if i < 0 {
		t.Fatal("champ de question absent")
	}
	rest := body[i:]
	j := strings.Index(rest, ">")
	k := strings.Index(rest, "</textarea>")
	return rest[j+1 : k]
}

func countingAssistant(t *testing.T) (*Server, *assistant.Service, *int) {
	calls := 0
	s, svc, _ := newAssistantServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		calls++
		return assistant.Reply{Text: "ok"}, nil
	})
	return s, svc, &calls
}

func TestAssistantPage_PrefillsFromQuery(t *testing.T) {
	s, _, _ := countingAssistant(t)
	q := url.Values{"text": {"<script>alert(1)</script>"}, "url": {"https://ex.com"}}
	rec := do(s, http.MethodGet, "/assistant?"+q.Encode(), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("= %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "<script>alert(1)") {
		t.Error("texte partagé non échappé")
	}
	ta := textareaContent(t, body)
	if !strings.Contains(ta, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(ta, "https://ex.com") {
		t.Errorf("champ = %q", ta)
	}
	if !strings.Contains(body, "rien n&#39;a été envoyé") && !strings.Contains(body, "rien n'a été envoyé") {
		t.Error("notice « rien n'a été envoyé » absente")
	}
}

func TestAssistantPage_NoNoticeWithoutSharedText(t *testing.T) {
	s, _, _ := countingAssistant(t)
	if body := do(s, http.MethodGet, "/assistant", nil).Body.String(); strings.Contains(body, `class="assistant-shared"`) {
		t.Error("notice affichée sans texte partagé")
	}
}

func TestAssistantPage_PrefillIsBounded(t *testing.T) {
	s, _, _ := countingAssistant(t)
	q := url.Values{"text": {strings.Repeat("a", 12000)}}
	body := do(s, http.MethodGet, "/assistant?"+q.Encode(), nil).Body.String()
	if n := strings.Count(textareaContent(t, body), "a"); n != MaxSharedText {
		t.Errorf("%d « a » dans le champ, veut %d", n, MaxSharedText)
	}
	if !strings.Contains(body, "tronqué à 10 000 caractères") {
		t.Error("notice de troncature absente")
	}
}

func TestAssistantPage_PrefillCreatesNoConversation(t *testing.T) {
	s, svc, calls := countingAssistant(t)
	do(s, http.MethodGet, "/assistant?text=Bonjour&url=https%3A%2F%2Fex.com", nil)
	svc.Wait()
	list, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 || *calls != 0 {
		t.Errorf("%d conversation(s), %d appel(s) au modèle après un GET", len(list), *calls)
	}
}

func TestAssistantPage_PrefillFromCrossSiteNavigation(t *testing.T) {
	s, _, _ := countingAssistant(t)
	req := httptest.NewRequest(http.MethodGet, "/assistant?text=Bonjour", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(textareaContent(t, rec.Body.String()), "Bonjour") {
		t.Fatalf("navigation depuis un autre site = %d", rec.Code)
	}
	// La soumission, elle, reste refusée depuis un autre site.
	post := httptest.NewRequest(http.MethodPost, "/assistant", strings.NewReader("text=x"))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST d'un autre site = %d, veut 403", rec.Code)
	}
}

func TestAssistantStart_AcceptsQuickOpenField(t *testing.T) {
	s, svc, _ := countingAssistant(t)
	rec := do(s, http.MethodPost, "/assistant", url.Values{"q": {"Bonjour"}})
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/assistant/") {
		t.Fatalf("= %d %q", rec.Code, rec.Header().Get("Location"))
	}
	svc.Wait()
	list, _ := svc.List(context.Background())
	if len(list) != 1 {
		t.Errorf("%d conversations, veut 1", len(list))
	}
}

// --- Étape 3 : le favori ---------------------------------------------------

func TestBookmarkletJS_ContainsNoData(t *testing.T) {
	js := bookmarkletJS("http://127.0.0.1:8090")
	if !strings.HasPrefix(js, "javascript:") {
		t.Errorf("ne commence pas par javascript: %q", js)
	}
	for _, want := range []string{"'http://127.0.0.1:8090/assistant?text='", "encodeURIComponent", ".slice(0,10000)", "window.open("} {
		if !strings.Contains(js, want) {
			t.Errorf("favori sans %q", want)
		}
	}
	for _, bad := range []string{"fetch", "XMLHttpRequest", "sendBeacon", "submit", "method", "cookie", "localStorage", `"`, "\n"} {
		if strings.Contains(js, bad) {
			t.Errorf("favori contient %q", bad)
		}
	}
}

func TestBookmarkletJS_Deterministic(t *testing.T) {
	if bookmarkletJS("http://a:1") != bookmarkletJS("http://a:1") {
		t.Error("deux favoris différents pour la même origine")
	}
	if bookmarkletJS("http://a:1") == bookmarkletJS("http://b:1") {
		t.Error("l'origine n'est pas prise en compte")
	}
}

func TestJarvisOrigin(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = "127.0.0.1:8090"
	if o, ok := jarvisOrigin(r); !ok || o != "http://127.0.0.1:8090" {
		t.Errorf("= %q %v", o, ok)
	}
	r.Host = "[::1]:8090"
	if o, ok := jarvisOrigin(r); !ok || o != "http://[::1]:8090" {
		t.Errorf("IPv6 = %q %v", o, ok)
	}
	for _, bad := range []string{"a'b", `a"b`, "a b", "a/b", "", "a:99999999"} {
		r.Host = bad
		if o, ok := jarvisOrigin(r); ok {
			t.Errorf("hôte %q accepté : %q", bad, o)
		}
	}
}

var bookmarkletHref = regexp.MustCompile(`id="bookmarklet"[^>]*href="([^"]*)"|href="([^"]*)"[^>]*id="bookmarklet"`)

func extractBookmarklet(t *testing.T, body string) string {
	t.Helper()
	m := bookmarkletHref.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("lien du favori absent")
	}
	return html.UnescapeString(m[1] + m[2])
}

func TestShortcutsPage_BookmarkletHasNoSessionData(t *testing.T) {
	s := spacesServer(t)
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8090/shortcuts", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("= %d", rec.Code)
	}
	if got, want := extractBookmarklet(t, body), bookmarkletJS("http://127.0.0.1:8090"); got != want {
		t.Errorf("favori rendu\n%q\nveut\n%q", got, want)
	}
	if strings.Contains(body, "TemplFailedSanitizationURL") {
		t.Error("favori assaini par templ")
	}
}

func TestAssistantPage_OffersBookmarklet(t *testing.T) {
	s, _, _ := countingAssistant(t)
	body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	for _, want := range []string{`id="bookmarklet"`, `href="/shortcuts"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page Assistant sans %s", want)
		}
	}
	extractBookmarklet(t, body)
}

func TestShortcutsPage_BadHostNoBookmarklet(t *testing.T) {
	s := spacesServer(t)
	req := httptest.NewRequest(http.MethodGet, "/shortcuts", nil)
	req.Host = "x'y"
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, `id="bookmarklet"`) {
		t.Error("favori proposé pour un hôte invalide")
	}
	if !strings.Contains(body, "Favori indisponible") {
		t.Error("pas d'explication")
	}
}

// --- Étape 4 : recherche globale ------------------------------------------

func TestQuickResultsView(t *testing.T) {
	var jobs []webapp.Job
	for i := 0; i < 6; i++ {
		jobs = append(jobs, webapp.Job{ID: "d" + string(rune('0'+i)), Filename: "plombier.pdf"})
	}
	in := quickInput{
		Query:    "a&b",
		Jobs:     jobs,
		Mails:    []mail.Mail{{ID: "m1", Subject: "Devis", From: mail.Address{Name: "Paul"}}},
		Notes:    []notes.Note{{ID: "n1", Title: "Note"}},
		Tasks:    []notes.Task{{ID: "t1", Title: "Appeler A&B"}, {ID: "t2", Title: "a&b fait", Done: true}, {ID: "t3", Title: "autre"}},
		NotesErr: errors.New("boom"),
	}
	v := quickResultsView(in)
	var titles []string
	for _, sec := range v.Sections {
		titles = append(titles, sec.Title)
	}
	if got := strings.Join(titles, ","); got != "Documents,Emails,Notes,Tâches" {
		t.Fatalf("sections = %s", got)
	}
	docs := v.Sections[0]
	if len(docs.Items) != 5 || !docs.More || docs.Items[0].Href != "/documents/d0" {
		t.Errorf("documents = %+v", docs)
	}
	if docs.MoreHref != "/documents?q=a%26b&scope=all" {
		t.Errorf("tout voir = %q", docs.MoreHref)
	}
	if v.Sections[1].Items[0].Href != "/emails/m1" || v.Sections[1].More || v.Sections[1].MoreHref != "/emails?q=a%26b" {
		t.Errorf("emails = %+v", v.Sections[1])
	}
	if v.Sections[2].Error != "illisible" || len(v.Sections[2].Items) != 0 {
		t.Errorf("notes en erreur = %+v", v.Sections[2])
	}
	tasks := v.Sections[3]
	if len(tasks.Items) != 1 || tasks.Items[0].Label != "Appeler A&B" || tasks.Items[0].Href != todoAnchor || tasks.MoreHref != todoAnchor {
		t.Errorf("tâches = %+v", tasks)
	}
	if v.AskHref != "/assistant?q=a%26b" {
		t.Errorf("AskHref = %q", v.AskHref)
	}
}

func TestQuickResultsView_NilSourcesSkipped(t *testing.T) {
	v := quickResultsView(quickInput{Query: "ab", SkipMail: true, SkipNotes: true})
	if len(v.Sections) != 1 || v.Sections[0].Title != "Documents" {
		t.Errorf("sections = %+v", v.Sections)
	}
}

func seedPlombier(t *testing.T, s *Server, store *webapp.FakeStore) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.Create(ctx, webapp.Job{ID: "doc1", Filename: "facture plombier.pdf", Status: webapp.StatusDone, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mail.Store.Save(ctx, mail.Mail{ID: "mail1", Subject: "Passage du plombier", Date: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Notes.Store.CreateNote(ctx, notes.Note{ID: "note1", Title: "Plombier : devis"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Notes.Store.CreateTask(ctx, notes.Task{ID: "task1", Title: "Rappeler le plombier"}); err != nil {
		t.Fatal(err)
	}
}

func TestSearch_FindsAcrossSources(t *testing.T) {
	s, store := spacesServerWithStore(t)
	seedPlombier(t, s, store)
	rec := do(s, http.MethodGet, "/search?q=plombier", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
		t.Fatalf("= %d, fragment attendu", rec.Code)
	}
	for _, want := range []string{`href="/documents/doc1"`, `href="/emails/mail1"`, `href="/notes/note1"`, `href="/notes#a-faire"`, "Rappeler le plombier"} {
		if !strings.Contains(body, want) {
			t.Errorf("résultats sans %s", want)
		}
	}
}

func TestSearch_ShortQueryIsEmpty(t *testing.T) {
	s, store := spacesServerWithStore(t)
	seedPlombier(t, s, store)
	for _, q := range []string{"", "p"} {
		body := do(s, http.MethodGet, "/search?q="+q, nil).Body.String()
		if strings.Contains(body, "/documents/doc1") || !strings.Contains(body, "Tape au moins 2 caractères") {
			t.Errorf("q=%q : %s", q, body)
		}
	}
}

func TestSearch_EscapesAndBounds(t *testing.T) {
	s, _ := spacesServerWithStore(t)
	if err := s.Notes.Store.CreateNote(context.Background(), notes.Note{ID: "n", Title: "<b>xy</b>"}); err != nil {
		t.Fatal(err)
	}
	body := do(s, http.MethodGet, "/search?q="+url.QueryEscape("<b>xy"), nil).Body.String()
	if strings.Contains(body, "<b>xy") {
		t.Error("titre ou requête non échappés")
	}
	if !strings.Contains(body, `href="/assistant?q=%3Cb%3Exy"`) {
		t.Errorf("lien vers l'assistant absent : %s", body)
	}
	if q, _ := clipRunes(strings.Repeat("é", 500), maxSearchQuery); len([]rune(q)) != 200 {
		t.Errorf("requête bornée à %d runes", len([]rune(q)))
	}
	long := do(s, http.MethodGet, "/search?q="+strings.Repeat("z", 500), nil).Body.String()
	if strings.Contains(long, strings.Repeat("z", 201)) {
		t.Error("requête non bornée")
	}
}

func TestSearch_NilSourcesSkipped(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	rec := do(s, http.MethodGet, "/search?q=plombier", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("= %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "Emails") || strings.Contains(body, "Tâches") || !strings.Contains(body, "Documents") {
		t.Errorf("sections : %s", body)
	}
}

func TestSearch_ScopedToEnvironment(t *testing.T) {
	s, store := spacesServerWithStore(t)
	other := store.For(tenancy.Scope{Env: "autre", Role: tenancy.RoleOwner})
	if _, err := other.Create(context.Background(), webapp.Job{ID: "secret", Filename: "plombier secret.pdf", Status: webapp.StatusDone, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if body := do(s, http.MethodGet, "/search?q=plombier", nil).Body.String(); strings.Contains(body, "secret") {
		t.Error("document d'un autre environnement trouvé")
	}
}

// --- Étape 5 : fenêtre Ctrl+K ---------------------------------------------

func TestQuickOpen_PresentOnUserPages(t *testing.T) {
	s := spacesServer(t)
	s.Assistant = &assistant.Service{Store: assistant.NewFakeStore(), Runner: &scriptedModel{}, DefaultScope: tenancy.LocalScope()}
	for _, path := range []string{"/", "/assistant", "/documents", "/emails", "/notes", "/tickets", "/import", "/shortcuts"} {
		body := page(t, s, path)
		for _, want := range []string{`id="quick-open"`, `hx-get="/search"`, `action="/assistant"`, `method="post"`, `data-action="quick-open"`, `src="/static/app.js"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s : %s absent", path, want)
			}
		}
	}
	js := appJS(t)
	for _, want := range []string{"function jarvisQuickOpen", "e.ctrlKey || e.metaKey", `"k"`, "!e.altKey"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js : %s absent", want)
		}
	}
}

func TestQuickOpen_AbsentFromAdmin(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/admin/agents", "/admin/classes", "/admin/model", "/admin/tests"} {
		body := page(t, s, path)
		if strings.Contains(body, `id="quick-open"`) || strings.Contains(body, `data-action="quick-open"`) {
			t.Errorf("%s : raccourci présent dans l'Admin", path)
		}
	}
}

// --- Étape 6 : page Raccourcis --------------------------------------------

func TestShortcutsPage_Renders(t *testing.T) {
	s := spacesServer(t)
	body := page(t, s, "/shortcuts")
	for _, want := range []string{`class="theme-user"`, "Ctrl+K", "⌘K", "Envoyer à Jarvis", `id="bookmarklet"`, "10 000 caractères", "rien n'est envoyé tant que"} {
		if !strings.Contains(html.UnescapeString(body), want) {
			t.Errorf("page Raccourcis sans %q", want)
		}
	}
	if !strings.Contains(body, "assistant est désactivé") {
		t.Error("assistant désactivé non signalé")
	}
}

func TestShortcutsRoutes_GetOnly(t *testing.T) {
	s := spacesServer(t)
	seen := map[string][]string{}
	err := chi.Walk(s.Routes(), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if route == "/search" || route == "/shortcuts" {
			seen[route] = append(seen[route], method)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/search", "/shortcuts"} {
		if got := strings.Join(seen[route], ","); got != http.MethodGet {
			t.Errorf("%s : méthodes %q, veut GET seulement", route, got)
		}
	}
}

func TestShortcuts_GetRoutesDoNotWrite(t *testing.T) {
	s, svc, calls := countingAssistant(t)
	ctx := context.Background()
	jobsBefore, _ := s.Jobs.List(ctx, webapp.ListQuery{SummaryOnly: true})
	notesBefore, _ := s.Notes.DB(ctx).ListNotes(ctx, notes.NoteQuery{})
	tasksBefore, _ := s.Notes.DB(ctx).ListTasks(ctx, notes.TaskQuery{})
	for _, p := range []string{"/assistant?text=x&url=https%3A%2F%2Fe.com", "/search?q=plombier", "/shortcuts"} {
		if rec := do(s, http.MethodGet, p, nil); rec.Code != http.StatusOK {
			t.Errorf("%s = %d", p, rec.Code)
		}
	}
	svc.Wait()
	convs, _ := svc.List(ctx)
	jobsAfter, _ := s.Jobs.List(ctx, webapp.ListQuery{SummaryOnly: true})
	notesAfter, _ := s.Notes.DB(ctx).ListNotes(ctx, notes.NoteQuery{})
	tasksAfter, _ := s.Notes.DB(ctx).ListTasks(ctx, notes.TaskQuery{})
	if len(convs) != 0 || *calls != 0 || len(jobsAfter) != len(jobsBefore) || len(notesAfter) != len(notesBefore) || len(tasksAfter) != len(tasksBefore) {
		t.Errorf("un GET a écrit : %d conversations, %d appels, jobs %d→%d, notes %d→%d, tâches %d→%d",
			len(convs), *calls, len(jobsBefore), len(jobsAfter), len(notesBefore), len(notesAfter), len(tasksBefore), len(tasksAfter))
	}
}
