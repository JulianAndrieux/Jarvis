package templates

import (
	"bytes"
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

func TestDnDAttrs_OffAreEmpty(t *testing.T) {
	for name, a := range map[string]templ.Attributes{
		"libraryAttrs":    libraryAttrs(false),
		"dragFolderAttrs": dragFolderAttrs("x", "", false),
		"dropFolderAttrs": dropFolderAttrs("x", false),
		"dragDocAttrs":    dragDocAttrs("x", "", false),
	} {
		if len(a) != 0 {
			t.Errorf("%s éteint = %v, veut vide", name, a)
		}
	}
}

func TestDnDAttrs_On(t *testing.T) {
	if got, want := libraryAttrs(true), (templ.Attributes{"data-folder-dnd": "1"}); !maps.Equal(got, want) {
		t.Errorf("libraryAttrs = %v", got)
	}
	want := templ.Attributes{"draggable": "true", "data-drag-folder": "b", "data-folder-parent": "a", "data-drop-folder": "b"}
	if got := dragFolderAttrs("b", "a", true); !maps.Equal(got, want) {
		t.Errorf("dragFolderAttrs = %v, veut %v", got, want)
	}
	if got := dropFolderAttrs("", true); len(got) != 1 || got["data-drop-folder"] != "" {
		t.Errorf("dropFolderAttrs racine = %v", got)
	} else if _, ok := got["data-drop-folder"]; !ok {
		t.Error("dropFolderAttrs racine : clé absente")
	}
	want = templ.Attributes{"draggable": "true", "data-drag-doc": "d", "data-doc-folder": "a"}
	if got := dragDocAttrs("d", "a", true); !maps.Equal(got, want) {
		t.Errorf("dragDocAttrs = %v, veut %v", got, want)
	}
}

func TestDnDAttrs_Escaped(t *testing.T) {
	evil := `x"><script>alert(1)</script>`
	v := DocumentsView{
		Folders: true, DragDrop: true, FolderID: evil,
		Breadcrumb: []FolderOption{{ID: evil, Path: "/A"}},
		Tree:       []FolderNode{{ID: evil, Parent: evil, Name: "A"}},
		Subfolders: []FolderNode{{ID: evil, Parent: evil, Name: "B"}},
		Docs:       []DocumentRow{{ID: evil, Filename: "f.pdf", FolderID: evil}},
	}
	var buf bytes.Buffer
	if err := DocumentsPage(v).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "<script>alert(1)") {
		t.Error("un identifiant de dossier n'est pas échappé dans les attributs du glisser-déposer")
	}
	if !strings.Contains(buf.String(), "data-drag-folder=") {
		t.Error("le rendu allumé doit porter les attributs")
	}
}
