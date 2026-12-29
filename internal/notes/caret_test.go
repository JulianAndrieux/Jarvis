package notes

import (
	"strings"
	"testing"
)

// Une ligne qui commence par « ^ » (éventuellement après une puce) est une
// tâche à faire ; un « ^ » ailleurs n'est que du texte.
func TestCaretLines(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"début de ligne", "^ Appeler Paul demain", []string{"Appeler Paul demain"}},
		{"sans espace", "^Payer EDF", []string{"Payer EDF"}},
		{"puce tiret", "- ^ Payer EDF !", []string{"Payer EDF !"}},
		{"puce étoile et plus", "* ^ un\n+ ^ deux", []string{"un", "deux"}},
		{"indentée", "   ^ indentée", []string{"indentée"}},
		{"milieu de ligne", "x^2 vaut quatre\nil faut ^ ceci", nil},
		{"vide", "^\n^   \n- ^ ", nil},
		{"bloc de code", "```\n^ pas une tâche\n```\n^ une tâche", []string{"une tâche"}},
		{"doublon", "^ Appeler Paul\n^ Appeler Paul", []string{"Appeler Paul"}},
		{"CRLF", "intro\r\n^ Appeler Paul\r\nfin", []string{"Appeler Paul"}},
		{"ordre", "^ b\ntexte\n^ a", []string{"b", "a"}},
	} {
		if got := CaretLines(c.text); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s : CaretLines(%q) = %q, veut %q", c.name, c.text, got, c.want)
		}
	}
}

// Dans le texte affiché, une ligne « ^ » devient une case : vide si la
// tâche est ouverte ou inconnue, cochée et barrée si elle est faite.
func TestRenderCaretLines(t *testing.T) {
	text := "Intro\n^ Appeler Paul demain !\n  - ^ Payer EDF\n```\n^ code\n```\nx^2"
	state := func(line string) (bool, bool) {
		switch line {
		case "Payer EDF":
			return true, true
		}
		return false, false
	}
	got := RenderCaretLines(text, state)
	want := "Intro\n- ☐ Appeler Paul demain !\n  - ✅ ~~Payer EDF~~\n```\n^ code\n```\nx^2"
	if got != want {
		t.Errorf("RenderCaretLines =\n%s\nveut\n%s", got, want)
	}
	if got := RenderCaretLines("rien\nà voir", nil); got != "rien\nà voir" {
		t.Errorf("sans ligne ^ : %q", got)
	}
}
