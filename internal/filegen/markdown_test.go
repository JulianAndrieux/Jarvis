package filegen

import (
	"regexp"
	"strings"
	"testing"
)

func body(h string) string {
	i := strings.Index(h, "<body>")
	j := strings.LastIndex(h, "</body>")
	if i < 0 || j < 0 {
		return h
	}
	return h[i+len("<body>") : j]
}

func TestMarkdownHTML_Structure(t *testing.T) {
	md := strings.Join([]string{
		"# Titre",
		"",
		"Un paragraphe avec **gras**, *italique*, _aussi_, ~~barré~~ et `code`.",
		"suite du paragraphe",
		"",
		"## Liste",
		"",
		"- un",
		"  - imbriqué",
		"- deux",
		"",
		"1. premier",
		"2. second",
		"",
		"> citation",
		"",
		"```",
		"**pas gras** <b>",
		"```",
		"",
		"---",
		"",
		"| Poste | Montant |",
		"|---|---:|",
		"| Loyer | 1250 |",
	}, "\n")
	h := body(MarkdownHTML("Doc", md))
	for _, want := range []string{
		"<h1>Titre</h1>", "<h2>Liste</h2>",
		"<strong>gras</strong>", "<em>italique</em>", "<em>aussi</em>", "<del>barré</del>", "<code>code</code>",
		"suite du paragraphe",
		"<ul><li>un<ul><li>imbriqué</li></ul></li><li>deux</li></ul>",
		"<ol><li>premier</li><li>second</li></ol>",
		"<blockquote>", "citation",
		"<pre><code>**pas gras** &lt;b&gt;</code></pre>",
		"<hr>",
		"<table><thead><tr><th>Poste</th><th>Montant</th></tr></thead><tbody><tr><td>Loyer</td><td>1250</td></tr></tbody></table>",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("absent : %s\n---\n%s", want, h)
		}
	}
}

var tagRE = regexp.MustCompile(`<\s*/?\s*([a-zA-Z0-9]+)([^>]*)>`)

var allowedTags = map[string]bool{}

func init() {
	for _, t := range strings.Fields("html head meta title style body h1 h2 h3 h4 h5 h6 p ul ol li blockquote pre code hr table thead tbody tr th td strong em del br") {
		allowedTags[t] = true
	}
}

func TestMarkdownHTML_NeutralizesRemoteAndRawHTML(t *testing.T) {
	md := strings.Join([]string{
		"![pixel](https://evil.example/p.png)",
		"",
		`<img src="https://evil.example/x.png">`,
		"",
		"<script>alert(1)</script>",
		"",
		`<iframe src="https://evil.example/f"></iframe>`,
		"",
		`<link rel=stylesheet href="https://evil.example/s.css">`,
		"",
		"<style>@import url(https://evil.example/a.css)</style>",
		"",
		"[clic](javascript:alert(1))",
		"",
		"<https://evil.example/a>",
		"",
		"- ![dans liste](https://evil.example/l.png)",
		"",
		"| ![t](https://evil.example/t.png) |",
		"|---|",
		"| <img src=x> |",
	}, "\n")
	h := MarkdownHTML(`<img src="https://evil.example/title.png">`, md)
	for _, m := range tagRE.FindAllStringSubmatch(h, -1) {
		name := strings.ToLower(m[1])
		if !allowedTags[name] {
			t.Fatalf("balise hors liste blanche : %s\n%s", m[0], h)
		}
		if strings.TrimSpace(m[2]) != "" && !(name == "meta" && m[2] == ` charset="utf-8"`) {
			t.Fatalf("attribut : %s", m[0])
		}
	}
	if got := strings.Count(h, "<style>"); got != 1 {
		t.Fatalf("%d balises style", got)
	}
	start := strings.Index(h, "<style>") + len("<style>")
	end := strings.Index(h, "</style>")
	if h[start:end] != documentCSS {
		t.Fatalf("style modifié : %s", h[start:end])
	}
	if strings.Contains(documentCSS, "url(") || strings.Contains(documentCSS, "@import") {
		t.Fatal("la feuille de style fixe charge une ressource")
	}
	if !strings.Contains(h, "[image non incluse : pixel]") || !strings.Contains(h, "[image non incluse : dans liste]") {
		t.Fatalf("image non signalée :\n%s", h)
	}
	if strings.Contains(h, "evil.example/p.png") {
		t.Fatal("l'URL d'une image est reprise")
	}
	if !strings.Contains(h, "&lt;script&gt;") || !strings.Contains(h, "clic (javascript:alert(1))") {
		t.Fatalf("échappement :\n%s", h)
	}
}

func TestMarkdownHTML_EscapesTitle(t *testing.T) {
	h := MarkdownHTML("<b>Titre & co</b>", "texte")
	if !strings.Contains(h, "<title>&lt;b&gt;Titre &amp; co&lt;/b&gt;</title>") {
		t.Fatalf("%s", h)
	}
}

func TestMarkdownHTML_LinkText(t *testing.T) {
	h := body(MarkdownHTML("", "voir [le site](https://exemple.fr/a?b=1&c=2) et **[gras](x)**"))
	if !strings.Contains(h, "le site (https://exemple.fr/a?b=1&amp;c=2)") || !strings.Contains(h, "<strong>gras (x)</strong>") {
		t.Fatalf("%s", h)
	}
}
