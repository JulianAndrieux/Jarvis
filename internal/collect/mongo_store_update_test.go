package collect

import (
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/JulianAndrieux/Jarvis/internal/news"
)

// Le document de mise à jour envoyé à Mongo, vérifié sans Atlas : $each
// reçoit toujours un tableau. nil serait encodé null et Mongo refuserait
// toute l'écriture — l'article serait perdu (la FakeStore ne le voit pas).
func TestArticleUpdate_EachIsAlwaysAnArray(t *testing.T) {
	cases := []struct {
		name    string
		markets []string
		want    []string
	}{
		{"nil", nil, nil},
		{"vide", []string{}, nil},
		{"chaînes vides", []string{"", ""}, nil},
		{"dédoublonnés", []string{"m1", "m1", "m2"}, []string{"m1", "m2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := news.Article{ID: "a", URL: "https://x.example/1", Title: "t", Markets: c.markets}
			raw, err := bson.Marshal(articleUpdate(a))
			if err != nil {
				t.Fatal(err)
			}
			v, err := bson.Raw(raw).LookupErr("$addToSet", "markets", "$each")
			if err != nil {
				t.Fatal(err)
			}
			if v.Type != bson.TypeArray {
				t.Fatalf("$each de type %v : doit être un tableau, jamais null (Mongo refuse l'écriture)", v.Type)
			}
			vals, err := v.Array().Values()
			if err != nil {
				t.Fatal(err)
			}
			if len(vals) != len(c.want) {
				t.Fatalf("$each = %v, veut %v", vals, c.want)
			}
			for i, w := range c.want {
				if s, ok := vals[i].StringValueOK(); !ok || s != w {
					t.Errorf("$each[%d] = %v, veut %q", i, vals[i], w)
				}
			}
			u, err := bson.Raw(raw).LookupErr("$setOnInsert", "url")
			if err != nil || u.StringValue() != a.URL {
				t.Errorf("$setOnInsert.url = %v, %v", u, err)
			}
		})
	}
}
