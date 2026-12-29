package notes

import (
	"strings"
	"testing"
	"time"
)

// Une note d'avant les boîtes (seulement Body) se lit comme une boîte
// unique — aucune migration, la conversion a lieu à la première écriture.
func TestBlocksOf_LegacyNoteBecomesOneBox(t *testing.T) {
	at := time.Date(2026, 9, 23, 10, 0, 0, 0, time.UTC)
	legacy := Note{ID: "n1", Body: "- lait\n- pain", CreatedAt: at, UpdatedAt: at}
	got := BlocksOf(legacy)
	if len(got) != 1 || got[0].Text != legacy.Body || !got[0].CreatedAt.Equal(at) || !got[0].UpdatedAt.Equal(at) {
		t.Fatalf("BlocksOf(legacy) = %+v", got)
	}
	if got[0].ID == "" {
		t.Error("la boîte héritée n'a pas d'identifiant")
	}

	withBlocks := Note{ID: "n2", Body: "dérivé", Blocks: []Block{{ID: "b1", Text: "un"}, {ID: "b2", Text: "deux"}}}
	if got := BlocksOf(withBlocks); len(got) != 2 || got[1].Text != "deux" {
		t.Errorf("BlocksOf(withBlocks) = %+v", got)
	}

	if got := BlocksOf(Note{ID: "n3"}); len(got) != 0 {
		t.Errorf("BlocksOf(empty) = %+v, want nil", got)
	}
}

// Body reste le texte cherché : la concaténation des boîtes, archivées
// comprises (une boîte archivée reste trouvable par la recherche).
func TestJoinBlocks_DerivesTheSearchableBody(t *testing.T) {
	got := JoinBlocks([]Block{
		{ID: "b1", Text: "premier"},
		{ID: "b2", Text: ""},
		{ID: "b3", Text: "archivé", Archived: true},
	})
	if got != "premier\n\narchivé" {
		t.Errorf("JoinBlocks = %q", got)
	}
	if got := JoinBlocks(nil); got != "" {
		t.Errorf("JoinBlocks(nil) = %q", got)
	}
}

func TestBlockTags_UnionSorted(t *testing.T) {
	got := BlockTags([]Block{
		{Tags: []string{"urgent", "maison"}},
		{Tags: []string{"maison"}},
		{Tags: nil},
		{Tags: []string{"archive"}},
	})
	if strings.Join(got, ",") != "archive,maison,urgent" {
		t.Errorf("BlockTags = %v", got)
	}
}

func TestTaskTitleFrom_StripsMarkersAndKeepsFirstLine(t *testing.T) {
	for in, want := range map[string]string{
		"":                             "",
		"   \n\n":                      "",
		"Appeler le notaire":           "Appeler le notaire",
		"\n\n- Acheter du pain\nautre": "Acheter du pain",
		"* Relire le devis":            "Relire le devis",
		"## Courses":                   "Courses",
		"[ ] Payer EDF":                "Payer EDF",
		"**Rappeler Alice**":           "Rappeler Alice",
	} {
		if got := TaskTitleFrom(in); got != want {
			t.Errorf("TaskTitleFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIndexOfBlock(t *testing.T) {
	bs := []Block{{ID: "a"}, {ID: "b"}}
	if got := indexOfBlock(bs, "b"); got != 1 {
		t.Errorf("indexOfBlock(b) = %d", got)
	}
	if got := indexOfBlock(bs, "z"); got != -1 {
		t.Errorf("indexOfBlock(z) = %d, want -1", got)
	}
}

// Le texte modifiable d'une note : ses boîtes non archivées, à la suite.
func TestActiveText(t *testing.T) {
	n := Note{Blocks: []Block{{ID: "b1", Text: "un"}, {ID: "b2", Text: "caché", Archived: true}, {ID: "b3", Text: "deux"}}}
	if got := ActiveText(n); got != "un\n\ndeux" {
		t.Errorf("ActiveText = %q", got)
	}
	if got := ActiveText(Note{Body: "ancienne"}); got != "ancienne" {
		t.Errorf("ActiveText(note d'avant les boîtes) = %q", got)
	}
}

// Enregistrer le texte d'une note réunit ses boîtes actives en une seule :
// rien de perdu (tags, tâche, liens « ^ »), les boîtes archivées gardées.
func TestSetNoteText(t *testing.T) {
	at := time.Date(2026, 9, 23, 10, 0, 0, 0, time.UTC)
	later := at.Add(time.Hour)
	blocks := []Block{
		{ID: "b1", Text: "un", Tags: []string{"a"}, TaskID: "t1", CaretTasks: []CaretTask{{Line: "x", TaskID: "tx"}}, CreatedAt: at},
		{ID: "b2", Text: "archivé", Archived: true, Tags: []string{"z"}},
		{ID: "b3", Text: "deux", Tags: []string{"b", "a"}, CaretTasks: []CaretTask{{Line: "y", TaskID: "ty"}}},
	}
	got, err := SetNoteText(blocks, "nouveau texte", later)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("SetNoteText = %+v, veut une boîte active + l'archivée", got)
	}
	b := got[0]
	if b.ID != "b1" || b.Text != "nouveau texte" || strings.Join(b.Tags, ",") != "a,b" || b.TaskID != "t1" || len(b.CaretTasks) != 2 || !b.UpdatedAt.Equal(later) || !b.CreatedAt.Equal(at) || b.Archived {
		t.Errorf("boîte active = %+v", b)
	}
	if got[1].ID != "b2" || !got[1].Archived || got[1].Text != "archivé" {
		t.Errorf("boîte archivée = %+v", got[1])
	}
	// L'original n'est pas modifié (les tranches viennent d'un store).
	if blocks[0].Text != "un" {
		t.Error("SetNoteText a modifié les boîtes reçues")
	}
	// Sans boîte (note neuve ou d'avant les boîtes) : une boîte.
	got, err = SetNoteText(nil, "texte", later)
	if err != nil || len(got) != 1 || got[0].ID == "" || got[0].Text != "texte" {
		t.Errorf("SetNoteText(nil) = %+v, %v", got, err)
	}
}
