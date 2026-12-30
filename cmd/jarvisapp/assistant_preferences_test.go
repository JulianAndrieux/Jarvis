package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// newPreferenceServer : un assistant dont chaque réponse propose les textes
// donnés, avec un store de préférences en mémoire.
func newPreferenceServer(t *testing.T, propose ...string) (*Server, *assistant.Service, *assistant.FakePreferenceStore) {
	t.Helper()
	s, svc, _ := newAssistantServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		for _, text := range propose {
			if err := modelTool(ctx, req, "propose_preference", fmt.Sprintf(`{"text":%q}`, text)); err != nil {
				return assistant.Reply{}, err
			}
		}
		return assistant.Reply{Text: "Bien noté."}, nil
	})
	prefs := assistant.NewFakePreferenceStore()
	svc.Preferences, svc.Tools.Preferences = prefs, prefs
	return s, svc, prefs
}

func localPrefs(prefs *assistant.FakePreferenceStore) assistant.PreferenceStore {
	return prefs.For(tenancy.LocalScope())
}

func onlyProposal(t *testing.T, svc *assistant.Service, convPath string) assistant.Preference {
	t.Helper()
	props, err := svc.Proposals(context.Background(), strings.TrimPrefix(convPath, "/assistant/"))
	if err != nil || len(props) != 1 {
		t.Fatalf("propositions = %+v, %v", props, err)
	}
	return props[0]
}

func TestAssistantPage_ProposalShownUnderTheReply(t *testing.T) {
	s, svc, _ := newPreferenceServer(t, "Préférence <b>gras</b>")
	conv := askAndWait(t, s, svc, "écris mes montants en euros")
	p := onlyProposal(t, svc, conv)
	body := get(t, s, conv).Body.String()
	if !strings.Contains(body, "Préférence &lt;b&gt;gras&lt;/b&gt;") || strings.Contains(body, "<b>gras</b>") {
		t.Error("texte de la proposition non échappé")
	}
	for _, action := range []string{"retain", "ignore"} {
		if !strings.Contains(body, `action="`+conv+"/preferences/"+p.ID+"/"+action+`"`) {
			t.Errorf("formulaire %s absent", action)
		}
	}
}

func TestAssistantRetain(t *testing.T) {
	s, svc, prefs := newPreferenceServer(t, "montants au format 1 234,56 €")
	conv := askAndWait(t, s, svc, "q")
	p := onlyProposal(t, svc, conv)
	rec := do(s, http.MethodPost, conv+"/preferences/"+p.ID+"/retain", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != conv {
		t.Fatalf("retain = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if got, _, _ := localPrefs(prefs).Get(context.Background(), p.ID); got.Status != assistant.PreferenceRetained {
		t.Errorf("statut = %s", got.Status)
	}
	if strings.Contains(get(t, s, conv).Body.String(), "/preferences/"+p.ID+"/retain") {
		t.Error("la proposition est encore affichée")
	}
	page := get(t, s, "/assistant/settings").Body.String()
	if !strings.Contains(page, "Préférences retenues") || !strings.Contains(page, "montants au format 1 234,56 €") {
		t.Error("préférence absente de la page Assistant")
	}
}

func TestAssistantIgnore(t *testing.T) {
	s, svc, prefs := newPreferenceServer(t, "une")
	conv := askAndWait(t, s, svc, "q")
	p := onlyProposal(t, svc, conv)
	if rec := do(s, http.MethodPost, conv+"/preferences/"+p.ID+"/ignore", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("ignore = %d", rec.Code)
	}
	if _, ok, _ := localPrefs(prefs).Get(context.Background(), p.ID); ok {
		t.Error("proposition toujours là")
	}
}

func TestAssistantRetain_UnknownOrOtherConversation404(t *testing.T) {
	s, svc, _ := newPreferenceServer(t, "une")
	conv1 := askAndWait(t, s, svc, "q1")
	conv2 := askAndWait(t, s, svc, "q2")
	p := onlyProposal(t, svc, conv1)
	for _, path := range []string{conv1 + "/preferences/inconnue/retain", conv2 + "/preferences/" + p.ID + "/retain", conv2 + "/preferences/" + p.ID + "/ignore"} {
		if rec := do(s, http.MethodPost, path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
}

func TestAssistantRetain_LimitShowsTheReason(t *testing.T) {
	s, svc, prefs := newPreferenceServer(t, "une de trop")
	ctx := context.Background()
	store := localPrefs(prefs)
	for i := 0; i < assistant.MaxPreferences; i++ {
		id := fmt.Sprintf("p%02d", i)
		if err := store.Create(ctx, assistant.Preference{ID: id, Text: "préférence " + id, Status: assistant.PreferenceProposed, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := store.Retain(ctx, id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// La proposition passe par le store (l'outil la refuserait déjà).
	conv := askAndWait(t, s, svc, "q")
	if err := store.Create(ctx, assistant.Preference{ID: "trop", Text: "une de trop", Status: assistant.PreferenceProposed,
		ConversationID: strings.TrimPrefix(conv, "/assistant/"), CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	rec := do(s, http.MethodPost, conv+"/preferences/trop/retain", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "30 préférences retenues au plus") {
		t.Errorf("retain = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAssistantPreferenceUpdate(t *testing.T) {
	s, svc, prefs := newPreferenceServer(t, "ancienne")
	conv := askAndWait(t, s, svc, "q")
	p := onlyProposal(t, svc, conv)
	do(s, http.MethodPost, conv+"/preferences/"+p.ID+"/retain", nil)
	rec := do(s, http.MethodPost, "/assistant/preferences/"+p.ID+"/update", url.Values{"text": {"nouvelle"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("update = %d %s", rec.Code, rec.Body.String())
	}
	if got, _, _ := localPrefs(prefs).Get(context.Background(), p.ID); got.Text != "nouvelle" {
		t.Errorf("texte = %q", got.Text)
	}
	rec = do(s, http.MethodPost, "/assistant/preferences/"+p.ID+"/update", url.Values{"text": {strings.Repeat("x", assistant.MaxPreferenceChars+1)}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "dépasse 300 caractères") {
		t.Errorf("trop long = %d", rec.Code)
	}
	if got, _, _ := localPrefs(prefs).Get(context.Background(), p.ID); got.Text != "nouvelle" {
		t.Errorf("texte modifié : %q", got.Text)
	}
}

func TestAssistantPreferenceDelete(t *testing.T) {
	s, svc, prefs := newPreferenceServer(t, "une")
	conv := askAndWait(t, s, svc, "q")
	p := onlyProposal(t, svc, conv)
	do(s, http.MethodPost, conv+"/preferences/"+p.ID+"/retain", nil)
	if rec := do(s, http.MethodPost, "/assistant/preferences/"+p.ID+"/delete", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete = %d", rec.Code)
	}
	if _, ok, _ := localPrefs(prefs).Get(context.Background(), p.ID); ok {
		t.Error("préférence toujours là")
	}
}

func TestAssistantPreferences_OtherUserIs404(t *testing.T) {
	s, _, prefs := newPreferenceServer(t)
	ctx := context.Background()
	other := prefs.For(tenancy.Scope{Env: "A", User: "bob"})
	if err := other.Create(ctx, assistant.Preference{ID: "bob1", Text: "à bob", Status: assistant.PreferenceProposed, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	other.Retain(ctx, "bob1", time.Now())
	for _, path := range []string{"/assistant/preferences/bob1/update", "/assistant/preferences/bob1/delete"} {
		if rec := do(s, http.MethodPost, path, url.Values{"text": {"pris"}}); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
	if got, _, _ := other.Get(ctx, "bob1"); got.Text != "à bob" {
		t.Errorf("préférence de bob modifiée : %+v", got)
	}
}

func TestAssistantPreferences_HiddenWithoutStore(t *testing.T) {
	s, _, _ := newAssistantServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, nil
	})
	if strings.Contains(get(t, s, "/assistant/settings").Body.String(), "Préférences retenues") {
		t.Error("section affichée sans store")
	}
	for _, path := range []string{"/assistant/preferences/x/update", "/assistant/preferences/x/delete", "/assistant/abc/preferences/x/retain", "/assistant/abc/preferences/x/ignore"} {
		if rec := do(s, http.MethodPost, path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
}
