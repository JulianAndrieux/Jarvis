package appmap

import "strings"

// Lecture des tableaux Markdown de la documentation d'architecture : une
// section (titre exact), ses lignes de tableau, en-têtes et séparateurs
// sautés, cellules nettoyées de leur mise en forme.

// PackageDoc : le rôle d'un paquet et son domaine dans la documentation.
type PackageDoc struct{ Role, Domain string }

// sectionLines : les lignes sous le titre heading, jusqu'au titre de
// niveau 2 suivant (nil si le titre est absent).
func sectionLines(md, heading string) []string {
	lines := strings.Split(md, "\n")
	for i, l := range lines {
		if strings.TrimRight(l, " \r") != heading {
			continue
		}
		var out []string
		for _, l := range lines[i+1:] {
			if strings.HasPrefix(l, "## ") {
				break
			}
			out = append(out, strings.TrimRight(l, "\r"))
		}
		return out
	}
	return nil
}

func isRow(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "|") }

// cells découpe une ligne de tableau ; `\|` est un | dans une cellule.
func cells(l string) []string {
	l = strings.TrimSpace(l)
	l = strings.TrimPrefix(l, "|")
	if strings.HasSuffix(l, "|") && !strings.HasSuffix(l, `\|`) {
		l = l[:len(l)-1]
	}
	var out []string
	var cur strings.Builder
	for i := 0; i < len(l); i++ {
		switch {
		case l[i] == '\\' && i+1 < len(l) && l[i+1] == '|':
			cur.WriteByte('|')
			i++
		case l[i] == '|':
			out = append(out, plain(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(l[i])
		}
	}
	return append(out, plain(cur.String()))
}

// plain retire backticks et gras ; le texte reste à échapper à l'affichage.
func plain(s string) string {
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "**", "")
	return strings.TrimSpace(s)
}

func isSeparator(l string) bool {
	if !isRow(l) {
		return false
	}
	for _, c := range cells(l) {
		if strings.Trim(c, ":- ") != "" || !strings.Contains(c, "-") {
			return false
		}
	}
	return true
}

// tableRows parcourt les lignes de tableau de la section ; fn reçoit aussi
// le dernier intertitre en gras rencontré.
func tableRows(md, heading string, fn func(bold string, row []string)) {
	lines := sectionLines(md, heading)
	bold := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if len(t) > 4 && strings.HasPrefix(t, "**") && strings.HasSuffix(t, "**") {
			bold = plain(t)
			continue
		}
		if !isRow(l) || isSeparator(l) || (i+1 < len(lines) && isSeparator(lines[i+1])) {
			continue
		}
		fn(bold, cells(l))
	}
}

// tables : les lignes de tableau de la section, cellules nettoyées.
func tables(md, heading string) [][]string {
	var out [][]string
	tableRows(md, heading, func(_ string, row []string) { out = append(out, row) })
	return out
}

func isPackagePath(s string) bool {
	return (strings.HasPrefix(s, "internal/") || strings.HasPrefix(s, "cmd/")) && !strings.ContainsAny(s, " \t")
}

// PackageRoles : rôle et domaine de chaque paquet décrit dans les sections
// « Paquets » (domaine : l'intertitre en gras) et « Binaires ».
func PackageRoles(md string) map[string]PackageDoc {
	out := map[string]PackageDoc{}
	add := func(domain string, row []string) {
		if len(row) >= 2 && isPackagePath(row[0]) {
			out[row[0]] = PackageDoc{Role: row[1], Domain: domain}
		}
	}
	tableRows(md, binariesHeading, func(_ string, row []string) { add("Binaires", row) })
	tableRows(md, packagesHeading, add)
	return out
}

// FlowsFrom : le tableau des flux de données sortants.
func FlowsFrom(md string) []Flow {
	var out []Flow
	for _, row := range tables(md, flowsHeading) {
		if len(row) >= 4 {
			out = append(out, Flow{Num: row[0], What: row[1], To: row[2], Cut: row[3]})
		}
	}
	return out
}
