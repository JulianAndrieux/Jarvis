package trading

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Sans tag integration : MongoStore refuse toute méthode sans portée avant
// le moindre accès à la base (la collection est nil ici) — norme des
// jalons 43-44, comme pour FakeStore (audit QUA-08).
func TestMongoStore_RefusesEveryMethodWithoutScope(t *testing.T) {
	v := reflect.ValueOf((&MongoStore{}).For(tenancy.Scope{}))
	ctx := reflect.ValueOf(context.Background())
	checked := 0
	for i := 0; i < v.NumMethod(); i++ {
		name := v.Type().Method(i).Name
		if name == "For" {
			continue
		}
		m := v.Method(i)
		args := []reflect.Value{ctx}
		for a := 1; a < m.Type().NumIn(); a++ {
			args = append(args, reflect.Zero(m.Type().In(a)))
		}
		var got error
		func() {
			defer func() {
				if r := recover(); r != nil {
					got = errors.New("panic : la base a été touchée sans portée")
				}
			}()
			for _, out := range m.Call(args) {
				if err, ok := out.Interface().(error); ok && err != nil {
					got = err
				}
			}
		}()
		if !errors.Is(got, tenancy.ErrNoEnv) {
			t.Errorf("MongoStore.%s sans portée : err = %v, veut tenancy.ErrNoEnv", name, got)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("aucune méthode vérifiée")
	}
}

// For rend une copie portée par l'environnement ; l'identifiant et la clé
// d'un suivi portent l'environnement (deux environnements, deux documents).
func TestMongoStore_ForCopiesAndKeysCarryEnv(t *testing.T) {
	root := &MongoStore{}
	a, ok := root.For(envScope("A")).(*MongoStore)
	if !ok {
		t.Fatalf("For() = %T, want *MongoStore", root.For(envScope("A")))
	}
	if got := a.id("m"); got != "A/m" {
		t.Errorf("id(m) = %q, want A/m", got)
	}
	if got, want := a.key("m"), (bson.M{"_id": "A/m", "env_id": "A"}); !reflect.DeepEqual(got, want) {
		t.Errorf("key(m) = %v, want %v", got, want)
	}
	if root.scope.Env != "" || a == root {
		t.Errorf("For must return a copy: root scope = %+v", root.scope)
	}
}
