package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// prefRunner : un modèle dont chaque réponse appelle propose_preference
// pour les textes de propose (vidé après usage), et garde les résultats.
type prefRunner struct {
	mu      sync.Mutex
	propose []string
	results []string
	errs    []error
	fakeRunner
}

func newPrefService() (*Service, *prefRunner, *FakePreferenceStore) {
	r := &prefRunner{}
	r.script = func(ctx context.Context, req Request) (Reply, error) {
		r.mu.Lock()
		texts := r.propose
		r.propose = nil
		r.mu.Unlock()
		for _, text := range texts {
			out, err := callTool(ctx, req, "propose_preference", fmt.Sprintf(`{"text":%q}`, text))
			r.mu.Lock()
			r.results, r.errs = append(r.results, out), append(r.errs, err)
			r.mu.Unlock()
		}
		return Reply{Text: "ok"}, nil
	}
	svc, _ := newService(r)
	prefs := NewFakePreferenceStore()
	svc.Preferences, svc.Tools.Preferences = prefs, prefs
	return svc, r, prefs
}

func (r *prefRunner) next(texts ...string) {
	r.mu.Lock()
	r.propose = texts
	r.mu.Unlock()
}

// ask pose une question (nouvelle conversation si id est vide) et attend.
func ask(t *testing.T, svc *Service, ctx context.Context, id, text string) string {
	t.Helper()
	if id == "" {
		c, err := svc.Start(ctx, text)
		if err != nil {
			t.Fatal(err)
		}
		svc.Wait()
		return c.ID
	}
	if err := svc.Ask(ctx, id, text); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	return id
}

func TestProposePreference_CreatesAProposalTiedToTheReply(t *testing.T) {
	svc, r, _ := newPrefService()
	ctx := context.Background()
	r.next("Julian veut les montants au format 1 234,56 €")
	id := ask(t, svc, ctx, "", "écris mes montants comme ça : 1 234,56 €")
	props, err := svc.Proposals(ctx, id)
	if err != nil || len(props) != 1 {
		t.Fatalf("propositions = %+v, %v", props, err)
	}
	conv, _, _ := svc.Get(ctx, id)
	if props[0].Status != PreferenceProposed || props[0].ReplyID != conv.Messages[1].ReplyID || props[0].ReplyID == "" {
		t.Errorf("proposition = %+v, réponse %q", props[0], conv.Messages[1].ReplyID)
	}
	if r.errs[0] != nil || !strings.Contains(r.results[0], `"proposed": true`) {
		t.Errorf("résultat = %q, %v", r.results[0], r.errs[0])
	}
	st := conv.Messages[1].Steps
	if len(st) != 1 || st[0].Action || st[0].Failed || !strings.HasPrefix(st[0].Summary, "Préférence proposée") {
		t.Errorf("étape = %+v", st)
	}
}

func TestProposePreference_Refusals(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		prepare func(t *testing.T, svc *Service, prefs *FakePreferenceStore)
		args    []string
		want    int // propositions enregistrées après coup
	}{
		{name: "vide", args: []string{"   "}},
		{name: "trop longue", args: []string{strings.Repeat("x", MaxPreferenceChars+1)}},
		{name: "doublon d'une retenue", prepare: func(t *testing.T, svc *Service, prefs *FakePreferenceStore) {
			retained(t, prefs.For(tenancy.LocalScope()), 1, "Montants  au FORMAT européen")
		}, args: []string{"montants au format européen"}},
		{name: "doublon dans la même réponse", args: []string{"une", "UNE"}, want: 1},
		{name: "4e proposition de la réponse", args: []string{"a", "b", "c", "d"}, want: MaxProposalsPerReply},
		{name: "30 retenues", prepare: func(t *testing.T, svc *Service, prefs *FakePreferenceStore) {
			retained(t, prefs.For(tenancy.LocalScope()), MaxPreferences, "")
		}, args: []string{"une de trop"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, r, prefs := newPrefService()
			if c.prepare != nil {
				c.prepare(t, svc, prefs)
			}
			r.next(c.args...)
			id := ask(t, svc, ctx, "", "question")
			props, _ := svc.Proposals(ctx, id)
			if len(props) != c.want {
				t.Errorf("propositions = %d, veut %d", len(props), c.want)
			}
			conv, _, _ := svc.Get(ctx, id)
			failed := 0
			for _, st := range conv.Messages[1].Steps {
				if st.Failed {
					failed++
				}
			}
			if failed != len(c.args)-c.want {
				t.Errorf("étapes en échec = %d, veut %d (%+v)", failed, len(c.args)-c.want, conv.Messages[1].Steps)
			}
		})
	}
	t.Run("argument inconnu", func(t *testing.T) {
		svc, _, _ := newPrefService()
		var err error
		svc.Runner = &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) {
			_, err = callTool(ctx, req, "propose_preference", `{"text":"x","why":"y"}`)
			return Reply{Text: "ok"}, nil
		}}
		id := ask(t, svc, ctx, "", "q")
		if props, _ := svc.Proposals(ctx, id); err == nil || len(props) != 0 {
			t.Errorf("argument inconnu accepté : %v, %+v", err, props)
		}
	})
	t.Run("hors d'une conversation", func(t *testing.T) {
		svc, _, prefs := newPrefService()
		_, err := callTool(context.Background(), Request{Tools: svc.Tools.Tools(func(Step) {})}, "propose_preference", `{"text":"x"}`)
		if err == nil || !strings.Contains(err.Error(), "hors d'une conversation") {
			t.Errorf("err = %v", err)
		}
		if list, _ := prefs.For(tenancy.LocalScope()).List(ctx, PreferenceQuery{}); len(list) != 0 {
			t.Errorf("enregistré : %+v", list)
		}
	})
}

// retained écrit n préférences retenues directement dans le store (texte
// fixé si text n'est pas vide, n vaut alors 1).
func retained(t *testing.T, s PreferenceStore, n int, text string) []Preference {
	t.Helper()
	ctx := context.Background()
	var out []Preference
	for i := 0; i < n; i++ {
		p := Preference{ID: fmt.Sprintf("ret-%02d", i), Text: fmt.Sprintf("préférence %02d", i), Status: PreferenceProposed,
			CreatedAt: testNow.Add(time.Duration(i) * time.Second)}
		if text != "" {
			p.Text = text
		}
		if err := s.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := s.Retain(ctx, p.ID, testNow); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestProposePreference_InTheAskersScope(t *testing.T) {
	svc, r, prefs := newPrefService()
	r.next("à alice")
	ask(t, svc, aliceIn("A"), "", "q")
	ctx := context.Background()
	if list, _ := prefs.For(userScope("A", "alice")).List(ctx, PreferenceQuery{}); len(list) != 1 {
		t.Errorf("alice/A = %+v", list)
	}
	for _, sc := range []tenancy.Scope{userScope("A", "bob"), userScope("B", "alice")} {
		if list, _ := prefs.For(sc).List(ctx, PreferenceQuery{}); len(list) != 0 {
			t.Errorf("%s/%s voit la proposition : %+v", sc.Env, sc.User, list)
		}
	}
}

func TestToolNames_IncludesProposePreference(t *testing.T) {
	if !slices.Contains(ToolNames(), "propose_preference") {
		t.Errorf("outils = %v", ToolNames())
	}
}

// Critère d'acceptation : une proposition n'entre pas dans les consignes
// avant « Retenir » ; retenue, elle y est.
func TestPreferences_ProposedIsNotInThePromptUntilRetained(t *testing.T) {
	svc, r, _ := newPrefService()
	ctx := context.Background()
	const text = "mes rappels de paiement : 3 jours avant l'échéance"
	r.next(text, "autre préférence ignorée")
	id := ask(t, svc, ctx, "", "rappelle-moi toujours 3 jours avant")
	ask(t, svc, ctx, id, "deuxième question")
	sys := r.last().System
	if strings.Contains(sys, text) || strings.Contains(sys, PreferencesHeader) || !strings.Contains(sys, PreferenceNotice) {
		t.Fatalf("consignes avant Retenir = %q", sys)
	}
	props, _ := svc.Proposals(ctx, id)
	if len(props) != 2 {
		t.Fatalf("propositions = %+v", props)
	}
	if err := svc.RetainPreference(ctx, id, props[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.IgnorePreference(ctx, id, props[1].ID); err != nil {
		t.Fatal(err)
	}
	ask(t, svc, ctx, id, "troisième question")
	sys = r.last().System
	if !strings.Contains(sys, PreferencesHeader) || !strings.Contains(sys, "- "+text) || strings.Contains(sys, "ignorée") {
		t.Errorf("consignes après Retenir = %q", sys)
	}
	conv, _, _ := svc.Get(ctx, id)
	if !strings.Contains(conv.Messages[5].System, "- "+text) {
		t.Error("la préférence n'est pas gardée dans la provenance de la réponse")
	}
	if left, _ := svc.Proposals(ctx, id); len(left) != 0 {
		t.Errorf("propositions restantes = %+v", left)
	}
}

func TestPreferences_RetainedAppliesToAllConversationsOfTheUserOnly(t *testing.T) {
	svc, r, _ := newPrefService()
	alice := aliceIn("A")
	r.next("montants en euros")
	id := ask(t, svc, alice, "", "q")
	props, _ := svc.Proposals(alice, id)
	if err := svc.RetainPreference(alice, id, props[0].ID); err != nil {
		t.Fatal(err)
	}
	ask(t, svc, alice, "", "nouvelle conversation")
	if !strings.Contains(r.last().System, "- montants en euros") {
		t.Error("absente d'une nouvelle conversation d'alice")
	}
	for _, sc := range []tenancy.Scope{userScope("A", "bob"), userScope("B", "alice")} {
		ask(t, svc, tenancy.WithScope(context.Background(), sc), "", "q")
		if strings.Contains(r.last().System, "montants en euros") {
			t.Errorf("visible de %s/%s", sc.Env, sc.User)
		}
	}
	// Consigne planifiée : la portée d'alice.
	c, err := svc.StartFor(context.Background(), userScope("A", "alice"), "résumé", "sched")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AskAndWait(context.Background(), userScope("A", "alice"), c.ID, "résume"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.last().System, "- montants en euros") {
		t.Error("absente d'une consigne planifiée")
	}
}

func TestPreferences_Bounds(t *testing.T) {
	svc, r, prefs := newPrefService()
	ctx := context.Background()
	store := prefs.For(tenancy.LocalScope())
	all := retained(t, store, MaxPreferences, "")
	extra := Preference{ID: "extra", Text: "une de trop", Status: PreferenceProposed, ConversationID: "c", CreatedAt: testNow.Add(time.Hour)}
	if err := store.Create(ctx, extra); err != nil {
		t.Fatal(err)
	}
	if err := svc.RetainPreference(ctx, "c", "extra"); !errors.Is(err, ErrPreferenceLimit) {
		t.Errorf("31e retenue : %v", err)
	}
	if got, _, _ := store.Get(ctx, "extra"); got.Status != PreferenceProposed {
		t.Errorf("statut = %s", got.Status)
	}
	if err := svc.UpdatePreference(ctx, all[0].ID, strings.Repeat("x", MaxPreferenceChars+1)); !errors.Is(err, ErrPreferenceTooLong) {
		t.Errorf("301 caractères : %v", err)
	}
	if got, _, _ := store.Get(ctx, all[0].ID); got.Text != all[0].Text {
		t.Errorf("texte modifié : %q", got.Text)
	}
	// Défense : une 31e retenue écrite directement, et un texte trop long.
	if err := store.Retain(ctx, "extra", testNow); err != nil {
		t.Fatal(err)
	}
	long := Preference{ID: "long", Text: strings.Repeat("y", 400), Status: PreferenceProposed, CreatedAt: testNow.Add(-time.Hour)}
	store.Create(ctx, long)
	store.Retain(ctx, "long", testNow)
	ask(t, svc, ctx, "", "q")
	sys := r.last().System
	block := sys[strings.Index(sys, PreferencesHeader):]
	lines := 0
	for _, l := range strings.Split(block, "\n") {
		if strings.HasPrefix(l, "- ") {
			lines++
			if n := len([]rune(strings.TrimPrefix(l, "- "))); n > MaxPreferenceChars {
				t.Errorf("ligne de %d caractères", n)
			}
		}
	}
	if lines != MaxPreferences {
		t.Errorf("%d préférences dans les consignes, veut %d", lines, MaxPreferences)
	}
}

func TestPreferences_RetainChecksTheConversation(t *testing.T) {
	svc, r, _ := newPrefService()
	ctx := context.Background()
	r.next("une")
	id := ask(t, svc, ctx, "", "q")
	props, _ := svc.Proposals(ctx, id)
	if err := svc.RetainPreference(ctx, "autre-conv", props[0].ID); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("autre conversation : %v", err)
	}
	if err := svc.IgnorePreference(ctx, "autre-conv", props[0].ID); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("ignorer depuis une autre conversation : %v", err)
	}
	if left, _ := svc.Proposals(ctx, id); len(left) != 1 {
		t.Errorf("propositions = %+v", left)
	}
}

func TestPreferences_UpdateAndDelete(t *testing.T) {
	svc, r, prefs := newPrefService()
	ctx := context.Background()
	store := prefs.For(tenancy.LocalScope())
	retained(t, store, 2, "")
	if err := svc.UpdatePreference(ctx, "ret-00", "  ligne\nsuivante "); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := store.Get(ctx, "ret-00"); got.Text != "ligne suivante" {
		t.Errorf("texte = %q", got.Text)
	}
	if err := svc.UpdatePreference(ctx, "ret-01", "LIGNE suivante"); !errors.Is(err, ErrPreferenceDuplicate) {
		t.Errorf("doublon : %v", err)
	}
	if err := svc.UpdatePreference(ctx, "ret-00", "Ligne Suivante"); err != nil {
		t.Errorf("changer la casse de soi-même : %v", err)
	}
	if err := svc.DeletePreference(ctx, "ret-00"); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeletePreference(ctx, "ret-00"); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("second Delete : %v", err)
	}
	ask(t, svc, ctx, "", "q")
	if sys := r.last().System; strings.Contains(sys, "Ligne Suivante") || !strings.Contains(sys, "- préférence 01") {
		t.Errorf("consignes = %q", sys)
	}
	got, _ := svc.RetainedPreferences(ctx)
	if len(got) != 1 || got[0].ID != "ret-01" {
		t.Errorf("retenues = %+v", got)
	}
}

// failingPreferences : List échoue. Il redéfinit For, sinon l'embedding
// rendrait la fake nue et le test ne testerait plus rien.
type failingPreferences struct{ *FakePreferenceStore }

func (f failingPreferences) For(scope tenancy.Scope) PreferenceStore {
	return failingPreferences{f.FakePreferenceStore.For(scope).(*FakePreferenceStore)}
}

func (f failingPreferences) List(ctx context.Context, q PreferenceQuery) ([]Preference, error) {
	return nil, errors.New("atlas en panne")
}

func TestPreferences_StoreErrorDoesNotBlockTheAnswer(t *testing.T) {
	svc, r, prefs := newPrefService()
	svc.Preferences = failingPreferences{prefs}
	var logs []string
	var mu sync.Mutex
	svc.Log = func(format string, args ...any) {
		mu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	ctx := context.Background()
	id := ask(t, svc, ctx, "", "q")
	conv, _, _ := svc.Get(ctx, id)
	if conv.Messages[1].Text != "ok" || strings.Contains(r.last().System, PreferencesHeader) {
		t.Errorf("réponse = %+v", conv.Messages[1])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "atlas en panne") {
		t.Errorf("journal = %v", logs)
	}
}

func TestService_DeleteRemovesItsProposals(t *testing.T) {
	svc, r, prefs := newPrefService()
	ctx := context.Background()
	r.next("gardée", "jetée")
	id := ask(t, svc, ctx, "", "q")
	props, _ := svc.Proposals(ctx, id)
	if err := svc.RetainPreference(ctx, id, props[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	list, _ := prefs.For(tenancy.LocalScope()).List(ctx, PreferenceQuery{})
	if len(list) != 1 || list[0].Text != "gardée" || list[0].Status != PreferenceRetained {
		t.Errorf("après suppression = %+v", list)
	}
}

func TestPreferences_NilStoreUnchanged(t *testing.T) {
	runner := &fakeRunner{script: func(ctx context.Context, req Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, _ := newService(runner)
	ctx := context.Background()
	ask(t, svc, ctx, "", "q")
	sys := runner.last().System
	if strings.Contains(sys, PreferenceNotice) || strings.Contains(sys, PreferencesHeader) {
		t.Errorf("consignes = %q", sys)
	}
	for _, tool := range runner.last().Tools {
		if tool.Name == "propose_preference" {
			t.Error("outil offert sans store")
		}
	}
	if _, err := svc.RetainedPreferences(ctx); err == nil {
		t.Error("RetainedPreferences sans store : pas d'erreur")
	}
}

// L'outil ne passe ni par le changeset ni par le journal : en mode
// validation, la proposition est quand même enregistrée telle quelle.
func TestProposePreference_NotAnAction(t *testing.T) {
	for _, d := range (&Toolbox{Preferences: NewFakePreferenceStore()}).defs() {
		if d.name == "propose_preference" && (d.action || d.direct) {
			t.Errorf("propose_preference classé action")
		}
	}
	svc, _, prefs := newPrefService()
	tools := svc.Tools.Tools(func(Step) {})
	ctx := changes.WithOrigin(tenancy.WithScope(context.Background(), tenancy.LocalScope()),
		changes.Origin{By: changes.ByAssistant, Ref: "c1/r1", Hold: true})
	out, err := callTool(ctx, Request{Tools: tools}, "propose_preference", `{"text":"x"}`)
	if err != nil || strings.Contains(out, "pending_validation") {
		t.Errorf("résultat = %q, %v", out, err)
	}
	if list, _ := prefs.For(tenancy.LocalScope()).List(ctx, PreferenceQuery{}); len(list) != 1 || list[0].ConversationID != "c1" || list[0].ReplyID != "r1" {
		t.Errorf("préférence = %+v", list)
	}
}
