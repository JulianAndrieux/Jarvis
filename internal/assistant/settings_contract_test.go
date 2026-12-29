package assistant

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// settingsContract : FakeSettingsStore et MongoSettingsStore passent le
// même contrat.
func settingsContract(t *testing.T, root SettingsStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	s := root.For(userScope("env-"+stamp, "moi"))
	if _, ok, err := s.Get(ctx); ok || err != nil {
		t.Fatalf("Get(absent) = %v, %v", ok, err)
	}
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	if err := s.Set(ctx, Settings{Mode: ModeValidate, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(ctx)
	if err != nil || !ok || got.Mode != ModeValidate || got.Env != tenancy.EnvID("env-"+stamp) || got.User != "moi" || !got.UpdatedAt.Equal(at) {
		t.Fatalf("Get = %+v, %v, %v", got, ok, err)
	}
	if err := s.Set(ctx, Settings{Mode: ModeImmediate, UpdatedAt: at.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := s.Get(ctx); !ok || got.Mode != ModeImmediate {
		t.Errorf("après un second Set = %+v (le réglage remplace le précédent)", got)
	}
	// Le modèle choisi fait l'aller-retour avec le mode.
	if err := s.Set(ctx, Settings{Mode: ModeValidate, Model: ModelLocalDocuments, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := s.Get(ctx); !ok || got.Mode != ModeValidate || got.Model != ModelLocalDocuments {
		t.Errorf("modèle après Set = %+v", got)
	}
}

// settingsIsolationContract : le réglage est par user et par
// environnement.
func settingsIsolationContract(t *testing.T, root SettingsStore, stamp string) {
	t.Helper()
	ctx := context.Background()
	envA, envB := "A-"+stamp, "B-"+stamp
	if err := root.For(userScope(envA, "alice")).Set(ctx, Settings{Mode: ModeValidate}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := root.For(userScope(envB, "alice")).Get(ctx); ok || err != nil {
		t.Errorf("alice dans B voit le réglage de A : %v, %v", ok, err)
	}
	if _, ok, err := root.For(userScope(envA, "bob")).Get(ctx); ok || err != nil {
		t.Errorf("bob voit le réglage d'alice : %v, %v", ok, err)
	}
}

func TestFakeSettingsStore_Contract(t *testing.T) {
	settingsContract(t, NewFakeSettingsStore(), "fake")
}

func TestFakeSettingsStore_Isolation(t *testing.T) {
	settingsIsolationContract(t, NewFakeSettingsStore(), "fake")
}

// Norme (cf. jalons 43-44) : aucune méthode du SettingsStore ne travaille
// sans environnement.
func TestSettingsStore_RefusesEveryMethodWithoutScope(t *testing.T) {
	v := reflect.ValueOf(NewFakeSettingsStore().For(tenancy.Scope{}))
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
