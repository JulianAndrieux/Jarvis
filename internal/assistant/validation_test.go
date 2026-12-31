package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// valFixture : le câblage de main.go — changeset, commit automatique des
// modifications humaines, overlay — autour de vrais services en mémoire.
type valFixture struct {
	svc       *Service
	ns        *notes.Service
	base      *notes.FakeStore
	jobs      *webapp.FakeStore
	folders   *webapp.FakeFolderStore
	mails     *mail.FakeStore
	staged    *changes.FakeChangesetStore
	committer *changes.Committer

	mu     sync.Mutex
	script func(ctx context.Context, req Request) (Reply, error)
	// results : ce que les outils ont rendu au modèle, dans l'ordre.
	results []string
}

func aliceIn(env string) context.Context {
	return tenancy.WithScope(context.Background(), userScope(env, "alice"))
}

func newValidationFixture(t *testing.T) *valFixture {
	t.Helper()
	now := func() time.Time { return testNow }
	f := &valFixture{base: notes.NewFakeStore(), jobs: webapp.NewFakeStore(), folders: webapp.NewFakeFolderStore(),
		mails: mail.NewFakeStore(), staged: changes.NewFakeChangesetStore()}
	f.committer = &changes.Committer{Staged: f.staged, Appliers: []changes.Applier{
		notes.Applier{Base: f.base},
		webapp.Applier{Base: f.jobs, Folders: f.folders},
		webapp.FolderApplier{Base: f.folders},
		mail.Applier{Base: f.mails, Now: now},
	}}
	stager := &changes.Stager{Store: f.staged, AutoCommit: f.committer}
	f.ns = &notes.Service{Store: f.base, Staged: f.staged, Stager: stager, Now: now}
	jobs := webapp.NewJobManager(f.jobs, nil)
	jobs.Folders = f.folders
	jobs.Staged, jobs.Stager = f.staged, stager
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) {
		f.mu.Lock()
		script := f.script
		f.mu.Unlock()
		return script(ctx, req)
	}}
	f.svc = &Service{
		Store: NewFakeStore(), Runner: runner, Now: now, DefaultScope: tenancy.LocalScope(),
		Settings: NewFakeSettingsStore(), Validation: true,
		Tools: &Toolbox{Notes: f.ns, Jobs: jobs, Mail: &mail.Service{Store: f.mails, Now: now, Stager: stager}, Now: now,
			Files: &filegen.Maker{Exporter: &fileExporter{}}},
	}
	return f
}

// call appelle un outil depuis le script et garde son résultat.
func (f *valFixture) call(ctx context.Context, req Request, name, args string) error {
	out, err := callTool(ctx, req, name, args)
	f.mu.Lock()
	f.results = append(f.results, out)
	f.mu.Unlock()
	return err
}

func (f *valFixture) setScript(s func(ctx context.Context, req Request) (Reply, error)) {
	f.mu.Lock()
	f.script = s
	f.mu.Unlock()
}

// ask pose une question dans ctx et rend la conversation une fois la
// réponse enregistrée.
func (f *valFixture) ask(t *testing.T, ctx context.Context, text string) Conversation {
	t.Helper()
	conv, err := f.svc.Start(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Wait()
	got, ok, err := f.svc.Get(ctx, conv.ID)
	if err != nil || !ok || len(got.Messages) < 2 {
		t.Fatalf("conversation = %+v, %v, %v", got, ok, err)
	}
	if e := got.Messages[len(got.Messages)-1].Error; e != "" {
		t.Fatalf("réponse en échec : %s", e)
	}
	return got
}

func (f *valFixture) pending(t *testing.T, ctx context.Context) []changes.Op {
	t.Helper()
	scope, _ := tenancy.FromContext(ctx)
	ops, err := f.staged.Pending(context.Background(), scope.Env, scope.User)
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func (f *valFixture) baseTasks(t *testing.T, env string) []notes.Task {
	t.Helper()
	tasks, err := f.base.For(userScope(env, "x")).ListTasks(context.Background(), notes.TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func createTaskScript(f *valFixture, title string) func(ctx context.Context, req Request) (Reply, error) {
	return func(ctx context.Context, req Request) (Reply, error) {
		if err := f.call(ctx, req, "create_task", `{"title":"`+title+`"}`); err != nil {
			return Reply{}, err
		}
		return Reply{Text: "C'est en attente de ta validation."}, nil
	}
}

func setValidate(t *testing.T, f *valFixture, ctx context.Context) {
	t.Helper()
	if err := f.svc.SetMode(ctx, ModeValidate); err != nil {
		t.Fatal(err)
	}
}

// En mode validation, l'action de l'assistant n'est pas appliquée à la
// base, mais son auteur la voit (overlay), et elle est marquée.
func TestValidation_ActionNonAppliqueeMaisVisibleDeSonAuteur(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	setValidate(t, f, alice)
	f.setScript(createTaskScript(f, "Appeler l'assureur"))
	conv := f.ask(t, alice, "rappelle-moi d'appeler l'assureur")

	if tasks := f.baseTasks(t, "envA"); len(tasks) != 0 {
		t.Fatalf("la tâche est déjà dans la base : %+v", tasks)
	}
	if tasks, _ := f.ns.DB(alice).ListTasks(alice, notes.TaskQuery{}); len(tasks) != 1 || tasks[0].Title != "Appeler l'assureur" {
		t.Errorf("alice ne voit pas sa tâche en attente : %+v", tasks)
	}
	bob := tenancy.WithScope(context.Background(), userScope("envA", "bob"))
	if tasks, _ := f.ns.DB(bob).ListTasks(bob, notes.TaskQuery{}); len(tasks) != 0 {
		t.Errorf("bob voit la tâche en attente d'alice : %+v", tasks)
	}
	reply := conv.Messages[1]
	if reply.ReplyID == "" {
		t.Fatal("la réponse n'a pas d'identifiant")
	}
	ops := f.pending(t, alice)
	if len(ops) == 0 {
		t.Fatal("aucune opération en attente")
	}
	for _, op := range ops {
		if op.By != changes.ByAssistant || !op.Hold || op.Ref != conv.ID+"/"+reply.ReplyID {
			t.Errorf("opération = %+v", op)
		}
	}
	if len(reply.Steps) != 1 || !reply.Steps[0].Pending {
		t.Errorf("étapes = %+v, veut une action en attente", reply.Steps)
	}
	if !strings.Contains(f.results[0], `"pending_validation": true`) {
		t.Errorf("résultat de l'outil = %s, veut pending_validation", f.results[0])
	}
	if !strings.Contains(reply.System, ValidationNotice) {
		t.Error("les consignes ne disent pas le mode validation")
	}
}

func TestValidation_ValiderApplique(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	setValidate(t, f, alice)
	f.setScript(createTaskScript(f, "Payer Acme"))
	f.ask(t, alice, "q")
	ops := f.pending(t, alice)
	res, err := f.committer.CommitOps(alice, userScope("envA", "alice"), ops[len(ops)-1].ID)
	if err != nil || len(res.Conflicts) != 0 {
		t.Fatalf("CommitOps = %+v, %v", res, err)
	}
	if tasks := f.baseTasks(t, "envA"); len(tasks) != 1 || tasks[0].Title != "Payer Acme" {
		t.Errorf("base = %+v, veut la tâche validée", tasks)
	}
	if left := f.pending(t, alice); len(left) != 0 {
		t.Errorf("restent = %+v", left)
	}
}

func TestValidation_AnnulerRetire(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	setValidate(t, f, alice)
	f.setScript(createTaskScript(f, "Payer Acme"))
	f.ask(t, alice, "q")
	ops := f.pending(t, alice)
	if _, err := changes.Discard(alice, f.staged, "envA", "alice", ops[0].ID); err != nil {
		t.Fatal(err)
	}
	if left := f.pending(t, alice); len(left) != 0 {
		t.Errorf("restent = %+v (annuler une création emporte sa suite)", left)
	}
	if tasks, _ := f.ns.DB(alice).ListTasks(alice, notes.TaskQuery{}); len(tasks) != 0 {
		t.Errorf("alice voit encore la tâche annulée : %+v", tasks)
	}
	if tasks := f.baseTasks(t, "envA"); len(tasks) != 0 {
		t.Errorf("base = %+v", tasks)
	}
}

// Le commit automatique des modifications humaines ne change pas.
func TestValidation_CommitAutomatiqueDesModificationsHumainesInchange(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	setValidate(t, f, alice)
	f.setScript(createTaskScript(f, "Tâche de l'assistant"))
	f.ask(t, alice, "q")
	if _, err := f.ns.NewTask(alice, notes.TaskInput{Title: "Tâche d'alice"}); err != nil {
		t.Fatal(err)
	}
	tasks := f.baseTasks(t, "envA")
	if len(tasks) != 1 || tasks[0].Title != "Tâche d'alice" {
		t.Errorf("base = %+v, veut seulement la tâche d'alice", tasks)
	}
	for _, op := range f.pending(t, alice) {
		if !op.Hold || op.By != changes.ByAssistant {
			t.Errorf("reste en attente une opération humaine : %+v", op)
		}
	}
}

// En mode « tout de suite » (le défaut), rien ne change.
func TestImmediat_ComportementInchange(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		f := newValidationFixture(t)
		alice := aliceIn("envA")
		if explicit {
			if err := f.svc.SetMode(alice, ModeImmediate); err != nil {
				t.Fatal(err)
			}
		}
		if m, err := f.svc.Mode(alice); err != nil || m != ModeImmediate {
			t.Errorf("Mode = %q, %v", m, err)
		}
		f.setScript(createTaskScript(f, "Tout de suite"))
		conv := f.ask(t, alice, "q")
		if tasks := f.baseTasks(t, "envA"); len(tasks) != 1 {
			t.Errorf("explicite=%v : base = %+v, veut la tâche appliquée", explicit, tasks)
		}
		if left := f.pending(t, alice); len(left) != 0 {
			t.Errorf("explicite=%v : restent = %+v", explicit, left)
		}
		reply := conv.Messages[1]
		if reply.Steps[0].Pending {
			t.Error("étape marquée en attente")
		}
		if strings.Contains(f.results[0], "pending_validation") {
			t.Errorf("résultat = %s", f.results[0])
		}
		if strings.Contains(reply.System, ValidationNotice) {
			t.Error("les consignes parlent du mode validation")
		}
	}
}

func TestValidation_ParUserEtParEnvironnement(t *testing.T) {
	f := newValidationFixture(t)
	setValidate(t, f, aliceIn("envA"))
	aliceB := aliceIn("envB")
	bobA := tenancy.WithScope(context.Background(), userScope("envA", "bob"))
	for _, ctx := range []context.Context{aliceB, bobA} {
		if m, _ := f.svc.Mode(ctx); m != ModeImmediate {
			t.Errorf("mode = %q, veut immediate", m)
		}
	}
	f.setScript(createTaskScript(f, "B"))
	f.ask(t, aliceB, "q")
	if tasks := f.baseTasks(t, "envB"); len(tasks) != 1 {
		t.Errorf("alice dans envB : base = %+v, veut appliqué", tasks)
	}
	f.setScript(createTaskScript(f, "bob"))
	f.ask(t, bobA, "q")
	if tasks := f.baseTasks(t, "envA"); len(tasks) != 1 || tasks[0].Title != "bob" {
		t.Errorf("bob dans envA : base = %+v, veut appliqué", tasks)
	}
}

// En production, le serveur MCP appelle les outils avec le contexte de la
// requête HTTP du CLI, sans portée : l'action doit quand même se faire dans
// la portée du demandeur, et être retenue.
func TestValidation_OutilAppeleSansPortee(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	setValidate(t, f, alice)
	f.setScript(func(_ context.Context, req Request) (Reply, error) {
		return Reply{Text: "ok"}, f.call(context.Background(), req, "create_task", `{"title":"Sans portée"}`)
	})
	f.ask(t, alice, "q")
	if tasks, _ := f.ns.DB(alice).ListTasks(alice, notes.TaskQuery{}); len(tasks) != 1 || tasks[0].Title != "Sans portée" {
		t.Errorf("tâche d'alice = %+v", tasks)
	}
	if tasks := f.baseTasks(t, "envA"); len(tasks) != 0 {
		t.Errorf("base = %+v, veut rien d'appliqué", tasks)
	}
	local := tenancy.LocalScope()
	if tasks, _ := f.base.For(local).ListTasks(context.Background(), notes.TaskQuery{}); len(tasks) != 0 {
		t.Errorf("la tâche est partie dans la portée par défaut : %+v", tasks)
	}
	if ops := f.pending(t, alice); len(ops) == 0 || !ops[0].Hold {
		t.Errorf("en attente = %+v", ops)
	}
}

// Garde : chaque outil d'action est classé — retenu en mode validation, ou
// immédiat et dit comme tel (le brouillon et les dépôts dans Documents).
// Archivage et « payé » sont retenus depuis l'audit SEC-12.
func TestValidation_ChaqueActionEstRetenue(t *testing.T) {
	direct := []string{"draft_email_reply", "create_file", "create_folder"}
	calls := map[string]string{
		// Créer un dossier est une action (comme dans l'interface) :
		// immédiat.
		"create_folder": `{"path":"/Nouveau"}`,
		// Supprimer un doublon avéré : retenu (et même toujours, cf.
		// TestValidation_SuppressionToujoursRetenue).
		"delete_duplicate_document": `{"id":"doc1b","keep_id":"doc1"}`,
		"tag_document":              `{"id":"doc1","tags":["assurance","2026"]}`,
		"comment_document":          `{"id":"doc1","comment":"à renouveler"}`,
		"file_document":             `{"id":"doc1","folder":"/Assurances"}`,
		"create_task":               `{"title":"Nouvelle"}`,
		"update_task":               `{"id":"t1","title":"Renommée"}`,
		"complete_task":             `{"id":"t1"}`,
		"create_note":               `{"title":"Note","text":"texte"}`,
		"append_to_note":            `{"id":"n1","text":"suite"}`,
		"archive_email":             `{"id":"m1"}`,
		"mark_email_paid":           `{"id":"m1"}`,
		// Un brouillon déposé dans la boîte ne se retient pas dans le
		// changeset ; il n'est jamais envoyé (l'utilisateur l'envoie).
		"draft_email_reply": `{"id":"m1","text":"Réponse"}`,
		// Créer un fichier est une action (un dépôt dans Documents), pas une
		// modification de données : immédiat.
		"create_file": `{"format":"docx","filename":"Note","markdown":"# Titre"}`,
	}
	var actions []string
	for _, d := range (&Toolbox{Notes: &notes.Service{}, Mail: &mail.Service{}, Jobs: &webapp.JobManager{}, Files: &filegen.Maker{}}).defs() {
		if d.action {
			actions = append(actions, d.name)
			if _, ok := calls[d.name]; !ok {
				t.Errorf("outil d'action %s non classé : ajoute-le à ce test", d.name)
			}
			if d.direct != slices.Contains(direct, d.name) {
				t.Errorf("%s : direct = %v", d.name, d.direct)
			}
		}
	}
	if len(actions) != len(calls) {
		t.Errorf("actions = %v, classées = %d", actions, len(calls))
	}

	f := newValidationFixture(t)
	alice := aliceIn("envA")
	scope := userScope("envA", "alice")
	ctx := context.Background()
	if _, err := f.jobs.For(scope).Create(ctx, webapp.Job{ID: "doc1", Filename: "contrat.pdf", Status: webapp.StatusDone, CreatedAt: testNow, SourceHash: "H"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.jobs.For(scope).Create(ctx, webapp.Job{ID: "doc1b", Filename: "copie.pdf", Status: webapp.StatusDone, CreatedAt: testNow, SourceHash: "H"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Tools.Jobs.EnsureFolderPath(alice, "/Assurances"); err != nil {
		t.Fatal(err)
	}
	if err := f.base.For(scope).CreateTask(ctx, notes.Task{ID: "t1", Title: "Existante", CreatedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	if err := f.base.For(scope).CreateNote(ctx, notes.Note{ID: "n1", Title: "Existante", CreatedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.mails.For(scope).Save(ctx, mail.Mail{ID: "m1", Subject: "Facture", Date: testNow, From: mail.Address{Email: "paul@example.org"}}, nil); err != nil {
		t.Fatal(err)
	}
	fd := draftReady(t, f.svc.Tools.Mail)
	setValidate(t, f, alice)

	held := map[string]int{}
	f.setScript(func(ctx context.Context, req Request) (Reply, error) {
		for _, name := range actions {
			before := 0
			for _, op := range f.pending(t, alice) {
				if op.Hold {
					before++
				}
			}
			if err := f.call(ctx, req, name, calls[name]); err != nil {
				return Reply{}, errors.New(name + " : " + err.Error())
			}
			after := 0
			for _, op := range f.pending(t, alice) {
				if op.Hold {
					after++
				}
			}
			held[name] = after - before
		}
		return Reply{Text: "ok"}, nil
	})
	conv := f.ask(t, alice, "fais tout")
	for i, name := range actions {
		step := conv.Messages[1].Steps[i]
		isDirect := slices.Contains(direct, name)
		switch {
		case isDirect:
			if held[name] != 0 || step.Pending || !strings.Contains(f.results[i], `"applied_now": true`) {
				t.Errorf("%s : retenues %d, étape %+v, résultat %s", name, held[name], step, f.results[i])
			}
		default:
			if held[name] < 1 || !step.Pending || !strings.Contains(f.results[i], `"pending_validation": true`) {
				t.Errorf("%s : retenues %d, étape %+v, résultat %s", name, held[name], step, f.results[i])
			}
		}
	}
	m, _, _ := f.mails.For(scope).Get(ctx, "m1")
	if m.Archived || m.Paid {
		t.Errorf("email = archivé %v, payé %v : archivage et « payé » sont retenus en mode validation (SEC-12)", m.Archived, m.Paid)
	}
	if len(m.Drafts) != 1 || len(fd.Appended()) != 1 {
		t.Errorf("brouillons = %d, déposés %d : le brouillon est déposé tout de suite", len(m.Drafts), len(fd.Appended()))
	}
	jobs, err := f.jobs.For(scope).List(ctx, webapp.ListQuery{})
	if err != nil {
		t.Fatal(err)
	}
	created := false
	for _, j := range jobs {
		created = created || (j.Generated && j.Filename == "Note.docx")
	}
	if !created {
		t.Error("le fichier n'est pas créé tout de suite en mode validation")
	}
}

func TestSetMode_RefuseInconnuEtIndisponible(t *testing.T) {
	f := newValidationFixture(t)
	alice := aliceIn("envA")
	if err := f.svc.SetMode(alice, Mode("autre")); err == nil {
		t.Error("un mode inventé est accepté")
	}
	setValidate(t, f, alice)
	f.svc.Validation = false
	if err := f.svc.SetMode(alice, ModeValidate); !errors.Is(err, ErrValidationUnavailable) {
		t.Errorf("SetMode sans changeset = %v", err)
	}
	if m, err := f.svc.Mode(alice); err != nil || m != ModeImmediate {
		t.Errorf("Mode sans changeset = %q, %v, veut immediate", m, err)
	}
	if err := f.svc.SetMode(alice, ModeImmediate); err != nil {
		t.Errorf("SetMode(immediate) sans changeset = %v", err)
	}
}

// failingSettings : un réglage illisible (Atlas en panne).
type failingSettings struct{ *FakeSettingsStore }

func (s failingSettings) For(tenancy.Scope) SettingsStore { return s }
func (failingSettings) Get(context.Context) (Settings, bool, error) {
	return Settings{}, false, errors.New("Atlas injoignable")
}

// Par prudence, un réglage illisible retient les actions plutôt que de les
// appliquer en silence.
func TestValidation_ReglageIllisibleRetient(t *testing.T) {
	f := newValidationFixture(t)
	f.svc.Settings = failingSettings{NewFakeSettingsStore()}
	alice := aliceIn("envA")
	f.setScript(createTaskScript(f, "Prudente"))
	f.ask(t, alice, "q")
	if tasks := f.baseTasks(t, "envA"); len(tasks) != 0 {
		t.Errorf("base = %+v, veut retenue", tasks)
	}
}

// Le mode validation vaut quel que soit le modèle choisi : une action du
// modèle local attend elle aussi.
func TestValidation_LocalModelActionsAreHeld(t *testing.T) {
	f := newValidationFixture(t)
	claude := &fakeRunner{script: func(context.Context, Request) (Reply, error) {
		t.Error("Claude appelé alors que l'utilisateur a choisi le local")
		return Reply{Text: "x"}, nil
	}}
	local := &fakeRunner{script: createTaskScript(f, "Payer le loyer")}
	f.svc.Models = []ModelOption{
		{ID: ModelClaude, Label: "Claude", Runner: claude},
		{ID: ModelLocalDocuments, Label: "Qwen3-8B · local", Local: true, Runner: local},
	}
	f.svc.DefaultModel = ModelClaude
	alice := aliceIn("envA")
	setValidate(t, f, alice)
	if err := f.svc.SetModel(alice, ModelLocalDocuments); err != nil {
		t.Fatal(err)
	}
	conv := f.ask(t, alice, "rappelle-moi le loyer")
	if tasks := f.baseTasks(t, "envA"); len(tasks) != 0 {
		t.Fatalf("la tâche est déjà dans la base : %+v", tasks)
	}
	reply := conv.Messages[1]
	if reply.Model != "Qwen3-8B · local" || len(reply.Steps) != 1 || !reply.Steps[0].Pending {
		t.Errorf("réponse = %+v", reply)
	}
	if ops := f.pending(t, alice); len(ops) == 0 || !ops[0].Hold {
		t.Errorf("opérations en attente = %+v", ops)
	}
}
