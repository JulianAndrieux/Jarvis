package filegen

import (
	"html"
	"regexp"
	"strings"
)

// documentCSS : la seule feuille de style du document (polices système,
// aucune ressource à charger).
const documentCSS = `body{font-family:"Liberation Sans",Arial,Helvetica,sans-serif;font-size:11pt;line-height:1.4}h1{font-size:20pt}h2{font-size:16pt}h3{font-size:13pt}table{border-collapse:collapse}th,td{border:1px solid #888;padding:3pt 6pt}th{background:#eee}pre{background:#f4f4f4;padding:6pt;font-family:"Liberation Mono",monospace;font-size:9pt}code{font-family:"Liberation Mono",monospace}blockquote{border-left:3pt solid #ccc;margin-left:0;padding-left:8pt;color:#444}`

// maxQuoteDepth : citations imbriquées au-delà, rendues comme du texte.
const maxQuoteDepth = 8

var (
	headingRE = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	hrRE      = regexp.MustCompile(`^\s*([-*_])(\s*[-*_]){2,}\s*$`)
	listRE    = regexp.MustCompile(`^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$`)
	sepRE     = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	imageRE   = regexp.MustCompile(`!\[([^\]]*)\]\(([^)]*)\)`)
	linkRE    = regexp.MustCompile(`\[([^\]]*)\]\(([^)]*)\)`)
	strongRE  = regexp.MustCompile(`\*\*(.+?)\*\*|__(.+?)__`)
	delRE     = regexp.MustCompile(`~~(.+?)~~`)
	emStarRE  = regexp.MustCompile(`\*([^*\s][^*]*)\*`)
	emUnderRE = regexp.MustCompile(`(^|[^\pL\pN_])_([^_\s][^_]*)_($|[^\pL\pN_])`)
)

// MarkdownHTML convertit du Markdown en page HTML complète. Tout le texte
// est échappé avant la mise en forme ; seules des balises d'une liste
// blanche, sans aucun attribut, sont émises (meta charset excepté). Une
// image devient « [image non incluse : alt] », un lien « texte (url) » en
// texte, et le HTML brut est affiché échappé : LibreOffice n'a donc jamais
// rien à aller chercher.
func MarkdownHTML(title, md string) string {
	var b strings.Builder
	b.WriteString(`<html><head><meta charset="utf-8"><title>`)
	b.WriteString(html.EscapeString(cleanText(title)))
	b.WriteString(`</title><style>`)
	b.WriteString(documentCSS)
	b.WriteString(`</style></head><body>`)
	md = strings.ReplaceAll(md, "\r\n", "\n")
	md = strings.ReplaceAll(md, "\t", "    ")
	md = cleanText(md)
	renderBlocks(&b, strings.Split(md, "\n"), 0)
	b.WriteString(`</body></html>`)
	return b.String()
}

func renderBlocks(b *strings.Builder, lines []string, depth int) {
	for i := 0; i < len(lines); {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			i++
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence := trimmed[:3]
			var code []string
			i++
			for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), fence) {
				code = append(code, lines[i])
				i++
			}
			i++ // la clôture (ou la fin)
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
		case headingRE.MatchString(trimmed):
			m := headingRE.FindStringSubmatch(trimmed)
			n := string(rune('0' + len(m[1])))
			b.WriteString("<h" + n + ">" + inline(m[2]) + "</h" + n + ">\n")
			i++
		case hrRE.MatchString(line):
			b.WriteString("<hr>\n")
			i++
		case strings.HasPrefix(trimmed, ">") && depth < maxQuoteDepth:
			var inner []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				s := strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")
				inner = append(inner, strings.TrimPrefix(s, " "))
				i++
			}
			b.WriteString("<blockquote>")
			renderBlocks(b, inner, depth+1)
			b.WriteString("</blockquote>\n")
		case strings.HasPrefix(trimmed, "|") && i+1 < len(lines) && sepRE.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-"):
			header := splitRow(trimmed)
			i += 2
			b.WriteString("<table><thead><tr>")
			for _, c := range header {
				b.WriteString("<th>" + inline(c) + "</th>")
			}
			b.WriteString("</tr></thead><tbody>")
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				b.WriteString("<tr>")
				for _, c := range splitRow(strings.TrimSpace(lines[i])) {
					b.WriteString("<td>" + inline(c) + "</td>")
				}
				b.WriteString("</tr>")
				i++
			}
			b.WriteString("</tbody></table>\n")
		case listRE.MatchString(line):
			i = renderList(b, lines, i)
		default:
			var para []string
			for i < len(lines) {
				l := lines[i]
				t := strings.TrimSpace(l)
				if t == "" || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") || headingRE.MatchString(t) ||
					hrRE.MatchString(l) || listRE.MatchString(l) || (strings.HasPrefix(t, ">") && depth < maxQuoteDepth) {
					break
				}
				para = append(para, inline(t))
				i++
			}
			if len(para) == 0 { // garde-fou : jamais de boucle sans avancer
				para = append(para, inline(trimmed))
				i++
			}
			b.WriteString("<p>" + strings.Join(para, "\n") + "</p>\n")
		}
	}
}

// renderList rend les éléments de liste consécutifs à partir de lines[i]
// (imbrication par indentation) et rend l'indice de la ligne suivante.
func renderList(b *strings.Builder, lines []string, i int) int {
	type level struct {
		indent int
		tag    string
	}
	var stack []level
	for i < len(lines) {
		m := listRE.FindStringSubmatch(lines[i])
		if m == nil {
			// Une ligne indentée continue l'élément en cours.
			if len(stack) > 0 && strings.TrimSpace(lines[i]) != "" && strings.HasPrefix(lines[i], " ") {
				b.WriteString("\n" + inline(strings.TrimSpace(lines[i])))
				i++
				continue
			}
			break
		}
		indent, tag := len(m[1]), "ul"
		if m[2][0] >= '0' && m[2][0] <= '9' {
			tag = "ol"
		}
		switch {
		case len(stack) == 0:
			b.WriteString("<" + tag + "><li>")
			stack = append(stack, level{indent, tag})
		case indent > stack[len(stack)-1].indent:
			b.WriteString("<" + tag + "><li>")
			stack = append(stack, level{indent, tag})
		default:
			for len(stack) > 1 && indent < stack[len(stack)-1].indent {
				top := stack[len(stack)-1]
				b.WriteString("</li></" + top.tag + ">")
				stack = stack[:len(stack)-1]
			}
			top := &stack[len(stack)-1]
			b.WriteString("</li>")
			if top.tag != tag {
				b.WriteString("</" + top.tag + "><" + tag + ">")
				top.tag = tag
			}
			b.WriteString("<li>")
		}
		b.WriteString(inline(m[3]))
		i++
	}
	for len(stack) > 0 {
		b.WriteString("</li></" + stack[len(stack)-1].tag + ">")
		stack = stack[:len(stack)-1]
	}
	b.WriteString("\n")
	return i
}

// splitRow : les cellules d'une ligne de tableau « | a | b | ».
func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = strings.TrimSuffix(line, "|")
	}
	line = strings.ReplaceAll(line, `\|`, "\x00")
	parts := strings.Split(line, "|")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(strings.ReplaceAll(p, "\x00", "|"))
	}
	return parts
}

// inline : la mise en forme d'une ligne. Les portions de code sont
// échappées telles quelles ; le reste perd images et liens (gardés en
// texte), est échappé, puis reçoit gras, italique et barré.
func inline(s string) string {
	parts := strings.Split(s, "`")
	var b strings.Builder
	for i, p := range parts {
		switch {
		case i%2 == 1 && i < len(parts)-1:
			b.WriteString("<code>" + html.EscapeString(p) + "</code>")
		case i%2 == 1: // accent grave non fermé
			b.WriteString(format("`" + p))
		default:
			b.WriteString(format(p))
		}
	}
	return b.String()
}

func format(s string) string {
	s = imageRE.ReplaceAllStringFunc(s, func(m string) string {
		alt := strings.TrimSpace(imageRE.FindStringSubmatch(m)[1])
		if alt == "" {
			return "[image non incluse]"
		}
		return "[image non incluse : " + alt + "]"
	})
	s = linkRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := linkRE.FindStringSubmatch(m)
		text, url := strings.TrimSpace(sub[1]), strings.TrimSpace(sub[2])
		switch {
		case url == "" || url == text:
			return text
		case text == "":
			return url
		}
		return text + " (" + url + ")"
	})
	s = html.EscapeString(s)
	s = strongRE.ReplaceAllStringFunc(s, func(m string) string {
		return "<strong>" + m[2:len(m)-2] + "</strong>"
	})
	s = delRE.ReplaceAllString(s, "<del>$1</del>")
	s = emStarRE.ReplaceAllString(s, "<em>$1</em>")
	s = emUnderRE.ReplaceAllString(s, "$1<em>$2</em>$3")
	return s
}
