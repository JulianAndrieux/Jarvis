package assistant

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Assistant : déposer un fichier dans la conversation » : la
// question porte la référence des documents joints, l'assistant les lit, et
// un document encore en traitement relance la conversation une fois prêt.

func TestPrompt_ListsAttachmentsOfLastQuestion(t *testing.T) {
	got := Prompt([]Message{{Role: RoleUser, Text: "Que dit ce contrat ?", Attachments: []Attachment{
		{DocID: "doc-42", Filename: "contrat.pdf", Format: "pdf", Status: "running"},
		{DocID: "doc-7", Filename: "devis.docx", Format: "word", Status: "done", Duplicate: true},
	}}})
	for _, want := range []string{"Que dit ce contrat ?", "Fichiers joints", "« contrat.pdf »", "id=doc-42", "en traitement", "read_document", "id=doc-7", "traité", "déjà présent"} {
		if !strings.Contains(got, want) {
			t.Errorf("demande sans %q :\n%s", want, got)
		}
	}
}

func TestPrompt_PastAttachmentsAreRecalled(t *testing.T) {
	got := Prompt([]Message{
		{Role: RoleUser, Text: "Lis ça", Attachments: []Attachment{{DocID: "doc-9", Filename: "bail.pdf", Format: "pdf", Status: "indexed"}}},
		{Role: RoleAssistant, Text: "C'est un bail."},
		{Role: RoleUser, Text: "Et la durée ?"},
	})
	past, last, _ := strings.Cut(got, "Nouvelle demande")
	if !strings.Contains(past, "id=doc-9") || !strings.Contains(past, "bail.pdf") || !strings.Contains(past, "indexé") {
		t.Errorf("pièce jointe passée absente :\n%s", got)
	}
	if strings.Contains(last, "doc-9") {
		t.Errorf("la nouvelle demande reprend une pièce jointe ancienne :\n%s", last)
	}
}

// --- read_document sur un document en traitement ---

func TestReadDocument_InProgressGivesPartialText(t *testing.T) {
	f := newFixture(t)
	if _, err := f.jobs.Create(context.Background(), webapp.Job{ID: "doc2", Filename: "scan.pdf", Status: webapp.StatusRunning, CreatedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	p := &pipeline.Progress{Stage: pipeline.StageParsing, Pages: []pipeline.PageContent{{Page: 1, Text: "Facture n. 42"}, {Page: 2, Text: "Total 12"}}}
	if err := f.jobs.SetProgress(context.Background(), "doc2", p); err != nil {
		t.Fatal(err)
	}
	out := f.must(t, "read_document", `{"id":"doc2"}`)
	text, _ := out["text"].(string)
	if out["processing"] != true || out["processing_stage"] != "parsing" || out["text_partial"] != true ||
		!strings.Contains(text, "Facture n. 42") || !strings.Contains(text, "Total 12") {
		t.Errorf("résultat = %+v", out)
	}
}

func TestReadDocument_PendingWithoutText(t *testing.T) {
	f := newFixture(t)
	if _, err := f.jobs.Create(context.Background(), webapp.Job{ID: "doc3", Filename: "attente.pdf", Status: webapp.StatusPending, CreatedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	out := f.must(t, "read_document", `{"id":"doc3"}`)
	if out["processing"] != true || out["text"] != "" {
		t.Errorf("résultat = %+v", out)
	}
}

func TestReadDocument_DoneIsUnchanged(t *testing.T) {
	f := newFixture(t)
	out := f.must(t, "read_document", `{"id":"doc1"}`)
	if _, ok := out["processing"]; ok {
		t.Errorf("document traité marqué en traitement : %+v", out)
	}
	if _, ok := out["text_partial"]; ok {
		t.Errorf("document traité marqué partiel : %+v", out)
	}
}

// --- Service ---

// clock : une horloge réglable, sûre en concurrence.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type attachFixture struct {
	svc   *Service
	jobs  *webapp.FakeStore
	clock *clock
}

func newAttachFixture(t *testing.T, runner Runner) *attachFixture {
	t.Helper()
	f := &attachFixture{jobs: webapp.NewFakeStore(), clock: &clock{t: testNow}}
	svc, _ := newService(runner)
	svc.Now = f.clock.now
	svc.Documents = webapp.NewJobManager(f.jobs, nil)
	svc.Tools.Jobs = svc.Documents.(*webapp.JobManager)
	svc.Tools.Jobs.Folders = webapp.NewFakeFolderStore()
	svc.ResumeRetry = 5 * time.Millisecond
	f.svc = svc
	t.Cleanup(svc.Wait)
	return f
}

func (f *attachFixture) doc(t *testing.T, id string, status webapp.Status) webapp.Job {
	t.Helper()
	j := webapp.Job{ID: id, Filename: id + ".pdf", Format: "pdf", Status: status, CreatedAt: testNow}
	if _, err := f.jobs.Create(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	return j
}

func (f *attachFixture) finish(t *testing.T, j webapp.Job, at time.Time) webapp.Job {
	t.Helper()
	j.Status, j.FinishedAt = webapp.StatusDone, at
	if err := f.jobs.Update(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	return j
}

func att(j webapp.Job) Attachment {
	return Attachment{DocID: j.ID, Filename: j.Filename, Format: j.Format, Status: string(j.Status)}
}

func okRunner() *fakeRunner {
	return &fakeRunner{script: func(context.Context, Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
}

func (f *attachFixture) conv(t *testing.T, id string) Conversation {
	t.Helper()
	c, ok, err := f.svc.Get(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("conversation %s : %v %v", id, ok, err)
	}
	return c
}

func TestService_AskWith_StoresAttachmentsAndPrompt(t *testing.T) {
	runner := okRunner()
	f := newAttachFixture(t, runner)
	j := f.doc(t, "facture", webapp.StatusDone)
	conv, err := f.svc.StartWith(context.Background(), "Que dit-elle ?", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	c := f.conv(t, conv.ID)
	if len(c.Messages) != 2 || len(c.Messages[0].Attachments) != 1 || c.Messages[0].Attachments[0].DocID != "facture" {
		t.Fatalf("messages = %+v", c.Messages)
	}
	req := runner.last()
	if !strings.Contains(req.Prompt, "id=facture") || !strings.Contains(req.System, AttachmentNotice) {
		t.Errorf("demande = %q\nconsignes = %q", req.Prompt, req.System)
	}
	// La consigne est gardée avec la réponse.
	if !strings.Contains(c.Messages[1].System, AttachmentNotice) {
		t.Error("consigne des pièces jointes absente de la provenance")
	}
}

func TestService_AskWithoutAttachments_NoNotice(t *testing.T) {
	runner := okRunner()
	f := newAttachFixture(t, runner)
	if _, err := f.svc.Start(context.Background(), "bonjour"); err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	if strings.Contains(runner.last().System, "Fichiers joints") || strings.Contains(runner.last().System, AttachmentNotice) {
		t.Error("consigne des pièces jointes ajoutée sans pièce jointe")
	}
}

func TestService_AskWith_EmptyTextWithAttachment(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "bail", webapp.StatusDone)
	conv, err := f.svc.StartWith(context.Background(), "  ", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	if c := f.conv(t, conv.ID); c.Messages[0].Text != DefaultAttachmentQuestion {
		t.Errorf("question = %q", c.Messages[0].Text)
	}
	if err := f.svc.AskWith(context.Background(), conv.ID, "", nil); err == nil {
		t.Error("question vide sans pièce jointe acceptée")
	}
}

func TestService_AskWith_TooManyAttachments(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "x", webapp.StatusDone)
	many := make([]Attachment, MaxAttachments+1)
	for i := range many {
		many[i] = att(j)
	}
	if _, err := f.svc.StartWith(context.Background(), "q", many); err == nil {
		t.Fatal("trop de pièces jointes acceptées")
	}
	if list, _ := f.svc.List(context.Background()); len(list) != 0 {
		t.Errorf("conversation créée malgré le refus : %+v", list)
	}
}

func TestService_StartWith_TitleFromFilename(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "releve", webapp.StatusDone)
	conv, err := f.svc.StartWith(context.Background(), "", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	if conv.Title != "releve.pdf" {
		t.Errorf("titre = %q", conv.Title)
	}
}

func TestService_DocumentFinished_RelaunchesOnce(t *testing.T) {
	runner := okRunner()
	f := newAttachFixture(t, runner)
	j := f.doc(t, "scan", webapp.StatusRunning)
	conv, err := f.svc.StartWith(context.Background(), "Résume ce scan", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	j = f.finish(t, j, testNow.Add(time.Minute))
	f.clock.set(testNow.Add(2 * time.Minute))
	f.svc.DocumentFinished(j)
	f.svc.Wait()

	c := f.conv(t, conv.ID)
	if len(c.Messages) != 4 {
		t.Fatalf("messages = %d : %+v", len(c.Messages), c.Messages)
	}
	auto := c.Messages[2]
	if auto.Role != RoleUser || !auto.Auto || !strings.Contains(auto.Text, "scan.pdf") ||
		len(auto.Attachments) != 1 || auto.Attachments[0].Status != "done" || auto.Attachments[0].DocID != "scan" {
		t.Errorf("relance = %+v", auto)
	}
	if c.Messages[3].Role != RoleAssistant || c.Messages[3].Text != "ok" {
		t.Errorf("réponse à la relance = %+v", c.Messages[3])
	}
	// Une seule relance.
	f.svc.DocumentFinished(j)
	f.svc.Wait()
	if c := f.conv(t, conv.ID); len(c.Messages) != 4 {
		t.Errorf("seconde relance : %d messages", len(c.Messages))
	}
}

func TestService_DocumentFinished_NoWaiterWhenReadyAtQuestion(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "pret", webapp.StatusDone)
	conv, err := f.svc.StartWith(context.Background(), "q", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	f.svc.DocumentFinished(j)
	f.svc.Wait()
	if c := f.conv(t, conv.ID); len(c.Messages) != 2 {
		t.Errorf("relance d'un document déjà prêt : %d messages", len(c.Messages))
	}
}

// Le document se termine pendant la première réponse : la relance attend
// qu'elle soit enregistrée, elle n'est pas perdue sur ErrBusy.
func TestService_DocumentFinished_WaitsWhileBusy(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	runner := &fakeRunner{script: func(context.Context, Request) (Reply, error) {
		first := false
		once.Do(func() { first = true; close(started) })
		if first {
			<-release
		}
		return Reply{Text: "ok"}, nil
	}}
	f := newAttachFixture(t, runner)
	j := f.doc(t, "long", webapp.StatusRunning)
	conv, err := f.svc.StartWith(context.Background(), "q", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	j = f.finish(t, j, testNow.Add(time.Minute))
	f.clock.set(testNow.Add(2 * time.Minute))
	f.svc.DocumentFinished(j)
	time.Sleep(20 * time.Millisecond)
	close(release)
	f.svc.Wait()
	c := f.conv(t, conv.ID)
	if len(c.Messages) != 4 || !c.Messages[2].Auto {
		t.Errorf("messages = %+v", c.Messages)
	}
}

func TestService_DocumentFinished_SkipsIfAskedAfterFinish(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "vu", webapp.StatusRunning)
	conv, err := f.svc.StartWith(context.Background(), "q", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	j = f.finish(t, j, testNow.Add(time.Minute))
	// L'utilisateur repose une question après la fin du traitement : la
	// réponse a déjà pu lire le document entier.
	f.clock.set(testNow.Add(2 * time.Minute))
	if err := f.svc.AskWith(context.Background(), conv.ID, "et maintenant ?", nil); err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	f.svc.DocumentFinished(j)
	f.svc.Wait()
	c := f.conv(t, conv.ID)
	if len(c.Messages) != 4 {
		t.Fatalf("messages = %d", len(c.Messages))
	}
	for _, m := range c.Messages {
		if m.Auto {
			t.Errorf("relance alors qu'une question a suivi la fin du traitement : %+v", m)
		}
	}
}

func TestService_DocumentFinished_OtherEnvironmentIgnored(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "partage", webapp.StatusRunning)
	conv, err := f.svc.StartWith(context.Background(), "q", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	other := j
	other.Env, other.Status, other.FinishedAt = tenancy.EnvID("autre"), webapp.StatusDone, testNow.Add(time.Minute)
	f.clock.set(testNow.Add(2 * time.Minute))
	f.svc.DocumentFinished(other)
	f.svc.Wait()
	if c := f.conv(t, conv.ID); len(c.Messages) != 2 {
		t.Errorf("relance par un document d'un autre environnement : %d messages", len(c.Messages))
	}
}

func TestService_DocumentFinished_ConversationDeleted(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "orphelin", webapp.StatusRunning)
	conv, err := f.svc.StartWith(context.Background(), "q", []Attachment{att(j)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	if err := f.svc.Delete(context.Background(), conv.ID); err != nil {
		t.Fatal(err)
	}
	j = f.finish(t, j, testNow.Add(time.Minute))
	f.svc.DocumentFinished(j)
	f.svc.Wait()
	if list, _ := f.svc.List(context.Background()); len(list) != 0 {
		t.Errorf("conversation recréée : %+v", list)
	}
}

// Le document est déjà terminé quand la question est enregistrée (statut
// lu juste avant) : la relance a lieu quand même, sans attendre un
// OnFinish qui ne viendra plus.
func TestService_AskWith_DocumentAlreadyFinishedResumes(t *testing.T) {
	f := newAttachFixture(t, okRunner())
	j := f.doc(t, "rapide", webapp.StatusRunning)
	a := att(j)
	f.finish(t, j, testNow.Add(-time.Second+time.Minute))
	f.clock.set(testNow)
	conv, err := f.svc.StartWith(context.Background(), "q", []Attachment{a})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	c := f.conv(t, conv.ID)
	if len(c.Messages) != 4 || !c.Messages[2].Auto {
		t.Errorf("messages = %+v", c.Messages)
	}
}

func TestService_NoDocuments_NoticeWithoutResumePromise(t *testing.T) {
	runner := okRunner()
	svc, _ := newService(runner)
	t.Cleanup(svc.Wait)
	if _, err := svc.StartWith(context.Background(), "q", []Attachment{{DocID: "d", Filename: "d.pdf", Status: "running"}}); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if sys := runner.last().System; !strings.Contains(sys, AttachmentNoticeNoResume) || strings.Contains(sys, AttachmentNotice) {
		t.Errorf("consignes = %q", sys)
	}
}
