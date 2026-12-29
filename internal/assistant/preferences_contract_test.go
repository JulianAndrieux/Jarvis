package assistant

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func TestCleanPreference(t *testing.T) {
	got, err := CleanPreference("  a\n\n b ")
	if err != nil || got != "a b" {
		t.Errorf("CleanPreference = %q, %v", got, err)
	}
	if _, err := CleanPreference(" \n\t "); !errors.Is(err, ErrPreferenceEmpty) {
		t.Errorf("vide : %v", err)
	}
	ok300 := strings.Repeat("é", MaxPreferenceChars)
	if got, err := CleanPreference(ok300); err != nil || got != ok300 {
		t.Errorf("300 runes accentuées refusées : %v", err)
	}
	if _, err := CleanPreference(ok300 + "e"); !errors.Is(err, ErrPreferenceTooLong) {
		t.Errorf("301 runes : %v (jamais tronqué en silence)", err)
	}
	if got, _ := CleanPreference("a\x00b\x07c"); got != "abc" {
		t.Errorf("caractères de contrôle gardés : %q", got)
	}
}

func TestPreferencesBlock(t *testing.T) {
	if got := PreferencesBlock(nil); got != "" {
		t.Errorf("liste vide = %q", got)
	}
	got := PreferencesBlock([]Preference{{Text: "un"}, {Text: "deux"}})
	if !strings.HasPrefix(got, PreferencesHeader) || !strings.Contains(got, "\n- un\n- deux") {
		t.Errorf("bloc = %q", got)
	}
	var many []Preference
	for i := 0; i < 35; i++ {
		many = append(many, Preference{Text: fmt.Sprintf("p%02d", i)})
	}
	got = PreferencesBlock(many)
	if n := strings.Count(got, "\n- "); n != MaxPreferences || !strings.Contains(got, "p29") || strings.Contains(got, "p30") {
		t.Errorf("%d lignes, veut les %d premières", n, MaxPreferences)
	}
	got = PreferencesBlock([]Preference{{Text: strings.Repeat("x", 400)}})
	line := strings.TrimPrefix(strings.Split(got, "\n")[1], "- ")
	if len([]rune(line)) != MaxPreferenceChars {
		t.Errorf("texte ancien trop long : %d caractères", len([]rune(line)))
	}
}

// preferenceContract : FakePreferenceStore et MongoPreferenceStore passent
// le même contrat.
func preferenceContract(t *testing.T, root PreferenceStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(userScope("env-"+stamp, "moi"))
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	conv := "c-" + stamp
	p1 := Preference{ID: "p1-" + stamp, Text: "montants au format 1 234,56 €", Status: PreferenceProposed, ConversationID: conv, ReplyID: "r1", CreatedAt: at, UpdatedAt: at}
	p2 := Preference{ID: "p2-" + stamp, Text: "rappels 3 jours avant", Status: PreferenceProposed, ConversationID: conv, ReplyID: "r2", CreatedAt: at.Add(time.Minute), UpdatedAt: at}
	for _, p := range []Preference{p2, p1} {
		if err := s.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.Get(ctx, p1.ID)
	if err != nil || !ok || got.Env != tenancy.EnvID("env-"+stamp) || got.User != "moi" || got.Status != PreferenceProposed ||
		got.Text != p1.Text || !got.CreatedAt.Equal(at) || got.ConversationID != conv || got.ReplyID != "r1" {
		t.Fatalf("Get = %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := s.Get(ctx, "inconnu"); ok || err != nil {
		t.Errorf("Get(inconnu) = %v, %v", ok, err)
	}
	list, err := s.List(ctx, PreferenceQuery{ConversationID: conv})
	if err != nil || len(list) != 2 || list[0].ID != p1.ID || list[1].ID != p2.ID {
		t.Fatalf("List(conversation) = %+v, %v (la plus ancienne d'abord)", list, err)
	}
	if list, _ := s.List(ctx, PreferenceQuery{ConversationID: "autre"}); len(list) != 0 {
		t.Errorf("List(autre conversation) = %+v", list)
	}
	if list, _ := s.List(ctx, PreferenceQuery{Status: PreferenceRetained}); len(list) != 0 {
		t.Errorf("List(retenues) = %+v", list)
	}
	if n, err := s.Count(ctx, PreferenceProposed); err != nil || n != 2 {
		t.Errorf("Count(proposées) = %d, %v", n, err)
	}
	later := at.Add(time.Hour)
	if err := s.Retain(ctx, p1.ID, later); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, p1.ID); got.Status != PreferenceRetained || !got.UpdatedAt.Equal(later) {
		t.Errorf("après Retain = %+v", got)
	}
	if list, _ := s.List(ctx, PreferenceQuery{Status: PreferenceRetained}); len(list) != 1 || list[0].ID != p1.ID {
		t.Errorf("List(retenues) = %+v", list)
	}
	if err := s.Retain(ctx, p1.ID, later); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("second Retain : %v", err)
	}
	if err := s.Retain(ctx, "inconnu", later); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("Retain(inconnu) : %v", err)
	}
	if err := s.SetText(ctx, p1.ID, "nouveau", later); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, p1.ID); got.Text != "nouveau" {
		t.Errorf("après SetText = %+v", got)
	}
	if err := s.SetText(ctx, p2.ID, "x", later); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("SetText d'une proposition : %v", err)
	}
	if err := s.Delete(ctx, p2.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get(ctx, p2.ID); ok {
		t.Error("préférence supprimée encore lue")
	}
	if err := s.Delete(ctx, p2.ID); !errors.Is(err, ErrPreferenceNotFound) {
		t.Errorf("second Delete : %v", err)
	}
}

// preferenceIsolationContract : les préférences sont par user et par
// environnement.
func preferenceIsolationContract(t *testing.T, root PreferenceStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	envA, envB := "A-"+stamp, "B-"+stamp
	id := "p-" + stamp
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	alice := root.For(userScope(envA, "alice"))
	if err := alice.Create(ctx, Preference{ID: id, Text: "d'alice", Status: PreferenceProposed, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]PreferenceStore{
		"alice dans B": root.For(userScope(envB, "alice")),
		"bob dans A":   root.For(userScope(envA, "bob")),
	} {
		if _, ok, err := other.Get(ctx, id); ok || err != nil {
			t.Errorf("%s : Get = %v, %v", name, ok, err)
		}
		if list, _ := other.List(ctx, PreferenceQuery{}); len(list) != 0 {
			t.Errorf("%s : List = %+v", name, list)
		}
		if n, _ := other.Count(ctx, PreferenceProposed); n != 0 {
			t.Errorf("%s : Count = %d", name, n)
		}
		if err := other.Retain(ctx, id, at); !errors.Is(err, ErrPreferenceNotFound) {
			t.Errorf("%s : Retain : %v", name, err)
		}
		if err := other.SetText(ctx, id, "x", at); !errors.Is(err, ErrPreferenceNotFound) {
			t.Errorf("%s : SetText : %v", name, err)
		}
		if err := other.Delete(ctx, id); !errors.Is(err, ErrPreferenceNotFound) {
			t.Errorf("%s : Delete : %v", name, err)
		}
	}
	if got, ok, _ := alice.Get(ctx, id); !ok || got.Status != PreferenceProposed || got.Text != "d'alice" {
		t.Errorf("la préférence d'alice a changé : %+v, %v", got, ok)
	}
	// Même identifiant chez un autre user : aucune collision.
	if err := root.For(userScope(envA, "bob")).Create(ctx, Preference{ID: id, Text: "de bob", Status: PreferenceProposed, CreatedAt: at}); err != nil {
		t.Errorf("même identifiant chez bob : %v", err)
	}
	if got, _, _ := alice.Get(ctx, id); got.Text != "d'alice" {
		t.Errorf("la préférence de bob écrase celle d'alice : %+v", got)
	}
}

func TestFakePreferenceStore_Contract(t *testing.T) {
	preferenceContract(t, NewFakePreferenceStore(), "fake")
}

func TestFakePreferenceStore_Isolation(t *testing.T) {
	preferenceIsolationContract(t, NewFakePreferenceStore(), "fake")
}

// Norme (cf. jalons 43-44) : aucune méthode du PreferenceStore ne travaille
// sans environnement.
func TestPreferenceStore_RefusesEveryMethodWithoutScope(t *testing.T) {
	v := reflect.ValueOf(NewFakePreferenceStore().For(tenancy.Scope{}))
	ctx := reflect.ValueOf(context.Background())
	checked := 0
	for i := 0; i < v.NumMethod(); i++ {
		if v.Type().Method(i).Name == "For" {
			continue
		}
		m := v.Method(i)
		args := []reflect.Value{ctx}
		for a := 1; a < m.Type().NumIn(); a++ {
			args = append(args, reflect.Zero(m.Type().In(a)))
		}
		var got error
		for _, out := range m.Call(args) {
			if err, ok := out.Interface().(error); ok && err != nil {
				got = err
			}
		}
		if !errors.Is(got, tenancy.ErrNoEnv) {
			t.Errorf("%s sans portée : err = %v, veut tenancy.ErrNoEnv", v.Type().Method(i).Name, got)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("aucune méthode vérifiée")
	}
}
