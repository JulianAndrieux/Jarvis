package notes

import (
	"strings"
)

// Les lignes « ^ » d'une note (ticket « Enlever tâches et simplifier
// notes ») : une ligne qui commence par « ^ », éventuellement après une
// puce Markdown, est une tâche à faire. Fonctions pures — la création des
// tâches est faite par Service.syncCaretTasks.

// caretLine lit une ligne : son indentation, et le texte après « ^ » si
// c'est une ligne de tâche (ok=false sinon, ou si ce texte est vide).
func caretLine(line string) (indent, content string, ok bool) {
	rest := strings.TrimLeft(line, " \t")
	indent = line[:len(line)-len(rest)]
	for _, bullet := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(rest, bullet) {
			rest = strings.TrimLeft(rest[len(bullet):], " \t")
			break
		}
	}
	if !strings.HasPrefix(rest, "^") {
		return "", "", false
	}
	content = strings.TrimSpace(rest[1:])
	return indent, content, content != ""
}

// splitLines : les lignes du texte (CRLF accepté), et pour chacune si
// elle est dans un bloc de code (``` … ```, clôtures comprises), où un
// « ^ » n'est que du texte.
func splitLines(text string) (lines []string, inCode []bool) {
	lines = strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	inCode = make([]bool, len(lines))
	code := false
	for i, line := range lines {
		fence := strings.HasPrefix(strings.TrimSpace(line), "```")
		if fence {
			code = !code
		}
		inCode[i] = code || fence
	}
	return lines, inCode
}

// CaretLines : le texte des lignes « ^ » du texte, dans l'ordre, sans
// doublon. Un « ^ » au milieu d'une ligne (x^2) ou dans un bloc de code
// ne compte pas.
func CaretLines(text string) []string {
	var out []string
	seen := map[string]bool{}
	lines, inCode := splitLines(text)
	for i, line := range lines {
		if inCode[i] {
			continue
		}
		if _, content, ok := caretLine(line); ok && !seen[content] {
			seen[content] = true
			out = append(out, content)
		}
	}
	return out
}

// RenderCaretLines : le texte à afficher, chaque ligne « ^ » remplacée par
// une case — « - ☐ titre » (tâche ouverte ou inconnue) ou « - ✅ ~~titre~~ »
// (faite). state dit, pour le texte d'une ligne, si sa tâche est faite et
// si elle est connue (nil : toutes inconnues). Les autres lignes ne
// bougent pas.
func RenderCaretLines(text string, state func(line string) (done, known bool)) string {
	lines, inCode := splitLines(text)
	changed := false
	for i, line := range lines {
		if inCode[i] {
			continue
		}
		indent, content, ok := caretLine(line)
		if !ok {
			continue
		}
		done := false
		if state != nil {
			d, known := state(content)
			done = d && known
		}
		if done {
			lines[i] = indent + "- ✅ ~~" + content + "~~"
		} else {
			lines[i] = indent + "- ☐ " + content
		}
		changed = true
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}
