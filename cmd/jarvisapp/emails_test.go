package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"

	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
)

// Emails (jalon 39).

func newMailServer(t *testing.T) (*Server, *mail.FakeStore, *notes.FakeStore) {
	t.Helper()
	s, notesStore := newNotesServer(t)
	store := mail.NewFakeStore()
	ctx := context.Background()
	at := func(h int) time.Time { return notesNow.Add(time.Duration(-h) * time.Hour) }
	store.Save(ctx, mail.Mail{
		ID: "m-facture", Account: "moi@gmail.com", From: mail.Address{Name: "Acme", Email: "compta@acme.fr"},
		To: []mail.Address{{Email: "moi@gmail.com"}}, Subject: "Votre facture n° 42", Date: at(1),
		Text:        "Bonjour,\nci-joint la facture.\n<script>alert(1)</script>",
		Attachments: []mail.Attachment{{Index: 0, Filename: "facture 42.pdf", ContentType: "application/pdf", Size: 5, Stored: true}, {Index: 1, Filename: "énorme.zip", Size: 40 << 20}},
		Triage:      mail.Triage{Category: mail.Action, Summary: "Acme envoie la facture 42 (120 €).", Action: "Payer la facture Acme", Model: "qwen3-8b", Version: mail.TriageVersion},
	}, map[int][]byte{0: []byte("%PDF-")})
	store.Save(ctx, mail.Mail{
		ID: "m-promo", Account: "moi@gmail.com", From: mail.Address{Email: "news@shop.fr"}, Subject: "Soldes d'automne",
		Date: at(2), Seen: true, Text: "-50 %", Triage: mail.Triage{Category: mail.Newsletter, Summary: "Promotions.", Version: mail.TriageVersion},
	}, nil)
	store.Save(ctx, mail.Mail{
		ID: "m-alice", Account: "moi@gmail.com", From: mail.Address{Name: "Alice", Email: "alice@example.com"},
		To: []mail.Address{{Email: "moi@gmail.com"}}, Subject: "Dîner samedi ?", Date: at(4), Text: "Tu es libre samedi soir ?",
		Triage: mail.Triage{Category: mail.Info, Summary: "Alice propose un dîner samedi.", Reply: true, Question: "Dire à Alice si samedi soir convient", Model: "qwen3-8b", Version: mail.TriageVersion},
	}, nil)
	store.Save(ctx, mail.Mail{ID: "m-new", Subject: "Pas encore trié", Date: at(3), Text: "..."}, nil)
	s.Mail = &mail.Service{
		Store: store,
		Syncer: &mail.Syncer{Store: store, Connect: func(ctx context.Context, c mail.Config) (mail.Session, error) {
			return nil, errors.New("AUTHENTICATIONFAILED Invalid credentials")
		}},
		ConfigPath: filepath.Join(t.TempDir(), "mail.json"),
		// Une vraie clé, comme en production : le mot de passe de la boîte
		// n'est jamais écrit en clair (jalon 50), et l'écriture sans clé est
		// refusée.
		Key: mailTestKey(t),
	}
	if err := mail.SaveConfigKey(s.Mail.ConfigPath,
		mail.Config{Host: mail.DefaultHost, User: "moi@gmail.com", Password: "secret"}, s.Mail.Key); err != nil {
		t.Fatal(err)
	}
	return s, store, notesStore
}

func TestEmails_ListShowsTriageAndFilters(t *testing.T) {
	s, _, _ := newMailServer(t)
	page := do(s, http.MethodGet, "/emails?cat=tous", nil).Body.String()
	for _, want := range []string{"Votre facture n° 42", "Acme", "Acme envoie la facture 42 (120 €).", "À traiter", "Soldes d&#39;automne", "Newsletter / promo", "Pas encore trié", "À trier", "moi@gmail.com", `href="/emails/m-facture"`, "📎"} {
		if !strings.Contains(page, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	if i, j := strings.Index(page, "Votre facture"), strings.Index(page, "Soldes"); i < 0 || j < i {
		t.Error("list not newest first")
	}
	filtered := do(s, http.MethodGet, "/emails?cat=a_traiter", nil).Body.String()
	if !strings.Contains(filtered, "Votre facture") || strings.Contains(filtered, "Soldes") {
		t.Error("category filter not applied")
	}
	found := do(s, http.MethodGet, "/emails?q=soldes", nil).Body.String()
	if strings.Contains(found, "Votre facture") || !strings.Contains(found, "Soldes") {
		t.Error("search not applied")
	}
}

// Vue par défaut : seulement les emails qui attendent une réponse ; les
// autres sont masqués (comptés, accessibles par « Tous »), jamais perdus.
func TestEmails_DefaultViewShowsOnlyMailsAwaitingAReply(t *testing.T) {
	s, _, _ := newMailServer(t)
	page := do(s, http.MethodGet, "/emails", nil).Body.String()
	for _, want := range []string{"Dîner samedi ?", "Dire à Alice si samedi soir convient", "À répondre", "2 emails masqués", "1 email en cours d&#39;analyse", `href="/emails?cat=tous"`} {
		if !strings.Contains(page, want) {
			t.Errorf("default view lacks %q", want)
		}
	}
	for _, hidden := range []string{"Votre facture", "Soldes", "Pas encore trié"} {
		if strings.Contains(page, hidden) {
			t.Errorf("default view shows %q, which awaits no reply", hidden)
		}
	}
	all := do(s, http.MethodGet, "/emails?cat=tous", nil).Body.String()
	for _, want := range []string{"Dîner samedi ?", "Votre facture", "Soldes", "Pas encore trié"} {
		if !strings.Contains(all, want) {
			t.Errorf("« Tous » lacks %q", want)
		}
	}
	if strings.Contains(all, "emails masqués") {
		t.Error("« Tous » still says mails are hidden")
	}
	// Une recherche depuis la vue par défaut porte sur toute la boîte.
	if found := do(s, http.MethodGet, "/emails?q=soldes", nil).Body.String(); !strings.Contains(found, "Soldes") {
		t.Error("search from the default view skipped the hidden mails")
	}

	s.Mail.Store.(*mail.FakeStore).SetTriage(context.Background(), "m-alice", mail.Triage{Category: mail.Info, Version: mail.TriageVersion})
	if empty := do(s, http.MethodGet, "/emails", nil).Body.String(); !strings.Contains(empty, "attend de réponse de ta part") {
		t.Error("empty default view not explained")
	}
}

func TestEmails_DetailSaysWhetherAReplyIsExpected(t *testing.T) {
	s, _, _ := newMailServer(t)
	page := do(s, http.MethodGet, "/emails/m-alice", nil).Body.String()
	if !strings.Contains(page, "Réponse attendue") || !strings.Contains(page, "Dire à Alice si samedi soir convient") {
		t.Error("detail does not show the expected reply")
	}
	if page := do(s, http.MethodGet, "/emails/m-promo", nil).Body.String(); !strings.Contains(page, "Pas de réponse attendue") {
		t.Error("detail does not say no reply is expected")
	}
}

func TestEmails_NotConfiguredInvitesToConnect(t *testing.T) {
	s, _, _ := newMailServer(t)
	s.Mail.ConfigPath = filepath.Join(t.TempDir(), "absent.json")
	page := do(s, http.MethodGet, "/emails", nil).Body.String()
	if !strings.Contains(page, `href="/emails/settings"`) || !strings.Contains(page, "Connecter ma boîte") {
		t.Error("no invitation to configure the mailbox")
	}
	if !strings.Contains(page, "Dîner samedi ?") {
		t.Error("mails already stored hidden while the mailbox is not configured")
	}
}

func TestEmails_DetailIsEscapedAndOffersActions(t *testing.T) {
	s, _, _ := newMailServer(t)
	rec := do(s, http.MethodGet, "/emails/m-facture", nil)
	page := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	for _, want := range []string{"Votre facture n° 42", "Acme &lt;compta@acme.fr&gt;", "ci-joint la facture.", "&lt;script&gt;alert(1)", "Acme envoie la facture 42", `value="Payer la facture Acme"`, "facture 42.pdf", `/emails/m-facture/attachments/0`, "Envoyer dans Documents", "énorme.zip", "trop volumineuse", "qwen3-8b"} {
		if !strings.Contains(page, want) {
			t.Errorf("detail lacks %q", want)
		}
	}
	if strings.Contains(page, "<script>alert") {
		t.Error("mail body not escaped")
	}
	if do(s, http.MethodGet, "/emails/absent", nil).Code != http.StatusNotFound {
		t.Error("unknown mail: want 404")
	}
}

func TestEmails_TaskAndNoteFromMail(t *testing.T) {
	s, _, notesStore := newMailServer(t)
	rec := do(s, http.MethodPost, "/emails/m-facture/task", url.Values{"input": {"Payer la facture Acme demain"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails/m-facture" {
		t.Fatalf("task: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	tasks, _ := notesStore.ListTasks(context.Background(), notes.TaskQuery{MailID: "m-facture"})
	if len(tasks) != 1 || tasks[0].Title != "Payer la facture Acme" || tasks[0].Due == "" {
		t.Fatalf("tasks = %+v", tasks)
	}
	if page := do(s, http.MethodGet, "/emails/m-facture", nil).Body.String(); !strings.Contains(page, "Payer la facture Acme</span>") {
		t.Error("mail page does not list its task")
	}
	todo := section(do(s, http.MethodGet, "/notes", nil).Body.String(), `id="a-faire"`, `class="note-list"`)
	if !strings.Contains(todo, `href="/emails/m-facture"`) || !strings.Contains(todo, "📧") {
		t.Error("« À faire » does not link the task to its mail")
	}

	rec = do(s, http.MethodPost, "/emails/m-facture/note", nil)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/notes?edit=") {
		t.Fatalf("note: %d %q", rec.Code, loc)
	}
	ns, _ := notesStore.ListNotes(context.Background(), notes.NoteQuery{MailID: "m-facture"})
	if len(ns) != 1 || ns[0].Title != "Votre facture n° 42" || !strings.Contains(ns[0].Body, "Acme envoie la facture 42") || !strings.Contains(ns[0].Body, "> ci-joint la facture.") {
		t.Fatalf("notes = %+v", ns)
	}
	if loc != "/notes?edit="+ns[0].ID+"#note-"+ns[0].ID {
		t.Errorf("la note créée depuis l'email ne s'ouvre pas dans l'éditeur : %q", loc)
	}
	if page := do(s, http.MethodGet, "/notes", nil).Body.String(); !strings.Contains(section(page, `id="note-`+ns[0].ID+`"`, "</article>"), `href="/emails/m-facture"`) {
		t.Error("note does not link back to its mail")
	}
	if page := do(s, http.MethodGet, "/emails/m-facture", nil).Body.String(); !strings.Contains(page, `href="/notes/`+ns[0].ID+`"`) {
		t.Error("mail page does not list its note")
	}
	if do(s, http.MethodPost, "/emails/absent/task", url.Values{"input": {"x"}}).Code != http.StatusNotFound {
		t.Error("task on unknown mail: want 404")
	}
}

func TestEmails_AttachmentDownloadAndImport(t *testing.T) {
	s, store, _ := newMailServer(t)
	rec := do(s, http.MethodGet, "/emails/m-facture/attachments/0", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "%PDF-" || rec.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Errorf("download: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if do(s, http.MethodGet, "/emails/m-facture/attachments/1", nil).Code != http.StatusNotFound {
		t.Error("attachment not stored: want 404")
	}

	rec = do(s, http.MethodPost, "/emails/m-facture/attachments/0/import", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails/m-facture" {
		t.Fatalf("import: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	m, _, _ := store.Get(context.Background(), "m-facture")
	docID := m.Attachments[0].DocID
	job, ok, _ := s.Jobs.Get(context.Background(), docID)
	if !ok || job.Filename != "facture 42.pdf" || strings.Join(job.Tags, ",") != "email" {
		t.Fatalf("job = %+v, %v", job, ok)
	}
	if page := do(s, http.MethodGet, "/emails/m-facture", nil).Body.String(); !strings.Contains(page, `href="/documents/`+docID+`"`) {
		t.Error("mail page does not link the imported document")
	}
	// Une seconde fois : pas de doublon.
	do(s, http.MethodPost, "/emails/m-facture/attachments/0/import", nil)
	jobs, _ := s.Jobs.List(context.Background(), webapp.ListQuery{})
	if len(jobs) != 2 { // le devis de newNotesServer + la facture
		t.Errorf("jobs = %d, want no duplicate import", len(jobs))
	}
	if do(s, http.MethodPost, "/emails/m-facture/attachments/1/import", nil).Code != http.StatusNotFound {
		t.Error("import of an attachment not stored: want 404")
	}
}

func TestEmails_SettingsNeverShowPasswordAndExplainRefusal(t *testing.T) {
	s, _, _ := newMailServer(t)
	page := do(s, http.MethodGet, "/emails/settings", nil).Body.String()
	if !strings.Contains(page, `value="moi@gmail.com"`) || !strings.Contains(page, `type="password"`) || strings.Contains(page, "secret") {
		t.Error("settings: want the address, a password field, never the saved password")
	}
	if !strings.Contains(page, "apppasswords") {
		t.Error("settings: want the link to create a Google app password")
	}
	rec := do(s, http.MethodPost, "/emails/settings", url.Values{"user": {"autre@gmail.com"}, "password": {"faux"}})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Invalid credentials") || !strings.Contains(rec.Body.String(), `value="autre@gmail.com"`) {
		t.Errorf("refused: %d, want the reason and the input kept", rec.Code)
	}
	if c, _, _ := s.Mail.Config(); c.User != "moi@gmail.com" {
		t.Error("a refused configuration replaced the saved one")
	}
	s.Mail.Syncer.Connect = func(ctx context.Context, c mail.Config) (mail.Session, error) { return okSession{}, nil }
	rec = do(s, http.MethodPost, "/emails/settings", url.Values{"user": {"autre@gmail.com"}, "password": {"abcd efgh ijkl mnop"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails" {
		t.Fatalf("accepted: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if c, _, _ := s.Mail.Config(); c.User != "autre@gmail.com" || c.Password != "abcdefghijklmnop" {
		t.Errorf("saved = %+v", c)
	}
}

func TestEmails_RetriageAndSync(t *testing.T) {
	s, store, _ := newMailServer(t)
	if rec := do(s, http.MethodPost, "/emails/m-facture/retriage", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("retriage: %d", rec.Code)
	}
	if m, _, _ := store.Get(context.Background(), "m-facture"); m.Triage.Category != "" {
		t.Errorf("triage = %+v, want cleared", m.Triage)
	}
	if rec := do(s, http.MethodPost, "/emails/sync", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails" {
		t.Errorf("sync: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestEmails_DisabledWithoutService(t *testing.T) {
	s, _ := newNotesServer(t)
	if rec := do(s, http.MethodGet, "/emails", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

// Archivage (ticket « Emails raccourcis ») : un bouton par ligne, en HTMX.
func TestEmails_ArchiveRowButton(t *testing.T) {
	s, store, _ := newMailServer(t)
	if page := do(s, http.MethodGet, "/emails?cat=tous", nil).Body.String(); !strings.Contains(page, `hx-post="/emails/m-promo/archive"`) {
		t.Fatal("list lacks the archive button")
	}
	req := httptest.NewRequest(http.MethodPost, "/emails/m-promo/archive", nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("archive (htmx): %d %q, want 200 and an empty body", rec.Code, rec.Body.String())
	}
	if m, _, _ := store.Get(context.Background(), "m-promo"); !m.Archived {
		t.Error("mail not archived")
	}
	if page := do(s, http.MethodGet, "/emails?cat=tous", nil).Body.String(); strings.Contains(page, "Soldes") {
		t.Error("archived mail still listed")
	}
}

func TestEmails_ArchiveWithoutHTMXRedirects(t *testing.T) {
	s, _, _ := newMailServer(t)
	rec := do(s, http.MethodPost, "/emails/m-promo/archive", url.Values{"back": {"/emails?cat=tous"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails?cat=tous" {
		t.Errorf("archive: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = do(s, http.MethodPost, "/emails/m-facture/archive", url.Values{"back": {"//evil.example"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails" {
		t.Errorf("archive with foreign back: %d %q, want /emails", rec.Code, rec.Header().Get("Location"))
	}
}

func TestEmails_ArchiveUnknownIs404(t *testing.T) {
	s, _, _ := newMailServer(t)
	if rec := do(s, http.MethodPost, "/emails/inconnu/archive", nil); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// Un clic archive tous les emails triés sans réponse attendue ; ceux que
// le modèle n'a pas encore lus restent.
func TestEmails_ArchiveNoReplyButton(t *testing.T) {
	s, store, _ := newMailServer(t)
	page := do(s, http.MethodGet, "/emails", nil).Body.String()
	if !strings.Contains(page, `action="/emails/archive-no-reply"`) || !strings.Contains(page, "Archiver les 2 emails sans réponse attendue") {
		t.Fatal("default view lacks the bulk archive button")
	}
	rec := do(s, http.MethodPost, "/emails/archive-no-reply", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails" {
		t.Fatalf("archive-no-reply: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	for id, want := range map[string]bool{"m-facture": true, "m-promo": true, "m-alice": false, "m-new": false} {
		if m, _, _ := store.Get(context.Background(), id); m.Archived != want {
			t.Errorf("%s archived = %v, want %v", id, m.Archived, want)
		}
	}
	if page := do(s, http.MethodGet, "/emails", nil).Body.String(); strings.Contains(page, "archive-no-reply") {
		t.Error("bulk button still shown with nothing left to archive")
	}
}

func TestEmails_ArchivedFilterAndUnarchive(t *testing.T) {
	s, _, _ := newMailServer(t)
	do(s, http.MethodPost, "/emails/m-promo/archive", nil)
	page := do(s, http.MethodGet, "/emails?cat=archives", nil).Body.String()
	if !strings.Contains(page, "Soldes") || strings.Contains(page, "Votre facture") || !strings.Contains(page, "🗄 Archivés") {
		t.Error("archived filter does not list only the archived mails")
	}
	if strings.Contains(page, `hx-post="/emails/m-promo/archive"`) {
		t.Error("archived mail offers to be archived again")
	}
	detail := do(s, http.MethodGet, "/emails/m-promo", nil).Body.String()
	if !strings.Contains(detail, "Archivé") || !strings.Contains(detail, `action="/emails/m-promo/unarchive"`) {
		t.Error("detail of an archived mail lacks the unarchive action")
	}
	rec := do(s, http.MethodPost, "/emails/m-promo/unarchive", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails/m-promo" {
		t.Fatalf("unarchive: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if page := do(s, http.MethodGet, "/emails?cat=tous", nil).Body.String(); !strings.Contains(page, "Soldes") {
		t.Error("unarchived mail not listed again")
	}
	if detail := do(s, http.MethodGet, "/emails/m-facture", nil).Body.String(); !strings.Contains(detail, `action="/emails/m-facture/archive"`) {
		t.Error("detail lacks the archive action")
	}
	if page := do(s, http.MethodGet, "/emails?cat=archives", nil).Body.String(); !strings.Contains(page, "Aucun email archivé") {
		t.Error("empty archived filter not explained")
	}
}

func TestEmails_HiddenCountIgnoresArchived(t *testing.T) {
	s, _, _ := newMailServer(t)
	do(s, http.MethodPost, "/emails/m-promo/archive", nil)
	page := do(s, http.MethodGet, "/emails", nil).Body.String()
	if !strings.Contains(page, "1 email masqué") || strings.Contains(page, "2 emails masqués") {
		t.Error("hidden count still includes the archived mail")
	}
}

type okSession struct{ mail.Session }

func (okSession) Logout() error { return nil }

// mailTestKey : la clé de chiffrement locale d'un test, dans son dossier
// temporaire.
func mailTestKey(t *testing.T) secretbox.Key {
	t.Helper()
	k, err := secretbox.LoadOrCreateKey(filepath.Join(t.TempDir(), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Faille « mail-config-non-proprietaire » : la boîte est celle de
// l'instance, donc du propriétaire. Un membre ne lit ni ne remplace ses
// réglages, et ne lance pas de relève.
func TestEmails_SettingsAndSyncReservedToOwner(t *testing.T) {
	s, _, _ := newMailServer(t)
	calls := 0
	s.Mail.Syncer.Connect = func(ctx context.Context, c mail.Config) (mail.Session, error) {
		calls++
		return okSession{}, nil
	}
	rec := asScope(s.handleEmailSettings, member, http.MethodGet, "/emails/settings", nil)
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "moi@gmail.com") {
		t.Errorf("GET settings as member: %d, want 403 without the address", rec.Code)
	}
	for _, form := range []url.Values{
		{"host": {"imap.attaquant.example:993"}, "user": {"moi@gmail.com"}, "password": {""}},
		{"user": {"bob@gmail.com"}, "password": {"abcd efgh ijkl mnop"}},
	} {
		rec := asScope(s.handleEmailSettingsSave, member, http.MethodPost, "/emails/settings", form)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST settings as member %v: %d, want 403", form, rec.Code)
		}
	}
	if calls != 0 {
		t.Errorf("a member's form opened %d IMAP connection(s)", calls)
	}
	if c, _, _ := s.Mail.Config(); c.Host != mail.DefaultHost || c.User != "moi@gmail.com" || c.Password != "secret" {
		t.Errorf("a member changed the mailbox: %+v", c)
	}
	if rec := asScope(s.handleEmailSync, member, http.MethodPost, "/emails/sync", nil); rec.Code != http.StatusForbidden {
		t.Errorf("sync as member: %d, want 403", rec.Code)
	}
	if rec := asScope(s.handleEmailSettings, tenancy.LocalScope(), http.MethodGet, "/emails/settings", nil); rec.Code != http.StatusOK {
		t.Errorf("GET settings as owner: %d, want 200", rec.Code)
	}
}

// Le mot de passe enregistré ne part jamais, dans le LOGIN de la
// vérification, vers un autre serveur que celui où il est enregistré.
func TestEmails_SavedPasswordNeverSentToAnotherHost(t *testing.T) {
	s, _, _ := newMailServer(t)
	var got []mail.Config
	s.Mail.Syncer.Connect = func(ctx context.Context, c mail.Config) (mail.Session, error) {
		got = append(got, c)
		return okSession{}, nil
	}
	for _, host := range []string{"imap.attaquant.example:993", "imap.attaquant.example"} {
		got = nil
		rec := do(s, http.MethodPost, "/emails/settings", url.Values{"host": {host}, "user": {"moi@gmail.com"}, "password": {""}})
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "mot de passe manquant") {
			t.Errorf("host %q: %d, want 422 « mot de passe manquant »", host, rec.Code)
		}
		if len(got) != 0 {
			t.Errorf("host %q: connection attempted with %+v", host, got)
		}
		if c, _, _ := s.Mail.Config(); c.Host != mail.DefaultHost || c.Password != "secret" {
			t.Errorf("host %q: config changed: %+v", host, c)
		}
	}
	got = nil
	rec := do(s, http.MethodPost, "/emails/settings", url.Values{"host": {"imap.gmail.com"}, "user": {" moi@gmail.com "}, "password": {""}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/emails" {
		t.Fatalf("same host and address: %d, want 303 /emails", rec.Code)
	}
	if len(got) != 1 || got[0].Password != "secret" || got[0].Host != mail.DefaultHost {
		t.Errorf("same host and address: connections = %+v, want the saved password on %s", got, mail.DefaultHost)
	}
}

func TestKeepSavedPassword(t *testing.T) {
	saved := mail.Config{Host: mail.DefaultHost, User: "moi@gmail.com", Password: "secret"}
	for _, tc := range []struct {
		name string
		ok   bool
		in   mail.Config
		want bool
	}{
		{"same host and address", true, mail.Config{Host: mail.DefaultHost, User: "moi@gmail.com"}, true},
		{"other host", true, mail.Config{Host: "imap.attaquant.example:993", User: "moi@gmail.com"}, false},
		{"other address", true, mail.Config{Host: mail.DefaultHost, User: "bob@gmail.com"}, false},
		{"password typed", true, mail.Config{Host: mail.DefaultHost, User: "moi@gmail.com", Password: "x"}, false},
		{"nothing saved", false, mail.Config{Host: mail.DefaultHost, User: "moi@gmail.com"}, false},
		{"case and implicit port", true, mail.Config{Host: " IMAP.Gmail.com ", User: "moi@gmail.com"}, true},
		{"empty host is the default", true, mail.Config{User: "moi@gmail.com"}, true},
	} {
		if got := keepSavedPassword(saved, tc.ok, tc.in); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRequiresOwner_MailSettings(t *testing.T) {
	for p, want := range map[string]bool{
		"/emails/settings": true, "/emails/sync": true, "/emails": false, "/emails/x": false,
	} {
		if got := requiresOwner(p); got != want {
			t.Errorf("requiresOwner(%q) = %v, want %v", p, got, want)
		}
	}
}
