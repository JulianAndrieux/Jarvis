package appmap

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Lecture statique des sources : go/parser seulement, rien n'est compilé
// ni exécuté.

// templatesPkg : les gabarits, importés par presque tous les écrans ; ils
// ne disent rien de ce qu'un écran fait, donc exclus de Route.Uses.
const templatesPkg = "cmd/jarvisapp/templates"

func skipDir(name string) bool {
	switch name {
	case "testdata", "vendor", "node_modules":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// internalImports : les imports du module, en chemins courts, triés.
func internalImports(f *ast.File, module string) []string {
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if rest, ok := strings.CutPrefix(p, module+"/"); ok {
			out = append(out, rest)
		}
	}
	return out
}

func uniqSorted(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	sort.Strings(xs)
	out := xs[:1]
	for _, x := range xs[1:] {
		if x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}

// parsePackages lit les paquets sous cmd/ et internal/.
func parsePackages(dir, module string) ([]Package, []string) {
	byPath := map[string]*Package{}
	var warnings []string
	fset := token.NewFileSet()
	for _, root := range []string{"cmd", "internal"} {
		base := filepath.Join(dir, root)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s : %v", rel(dir, path), err))
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if path != base && skipDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || !d.Type().IsRegular() {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s : %v", rel(dir, path), err))
				return nil
			}
			pkgPath := rel(dir, filepath.Dir(path))
			p := byPath[pkgPath]
			if p == nil {
				p = &Package{Path: pkgPath}
				byPath[pkgPath] = p
			}
			if strings.HasSuffix(d.Name(), "_test.go") {
				p.TestFiles++
				return nil
			}
			f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s illisible : %v", rel(dir, path), err))
				return nil
			}
			p.Files++
			if !strings.HasSuffix(d.Name(), "_templ.go") {
				p.Lines += bytes.Count(src, []byte("\n"))
			}
			if p.Name == "" {
				p.Name = f.Name.Name
				p.Binary = f.Name.Name == "main"
			}
			if p.Summary == "" && f.Doc != nil {
				p.Summary = new(doc.Package).Synopsis(f.Doc.Text())
			}
			for _, imp := range internalImports(f, module) {
				if imp != pkgPath {
					p.Imports = append(p.Imports, imp)
				}
			}
			p.Interfaces = append(p.Interfaces, exportedInterfaces(f)...)
			return nil
		})
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s : %v", root, err))
		}
	}
	out := make([]Package, 0, len(byPath))
	for _, p := range byPath {
		if p.Files == 0 {
			continue // tests seuls ou fichiers illisibles : pas un paquet lisible
		}
		p.Imports = uniqSorted(p.Imports)
		p.Interfaces = uniqSorted(p.Interfaces)
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	index := map[string]int{}
	for i, p := range out {
		index[p.Path] = i
	}
	for _, p := range out {
		for _, imp := range p.Imports {
			if i, ok := index[imp]; ok {
				out[i].ImportedBy = append(out[i].ImportedBy, p.Path)
			}
		}
	}
	return out, warnings
}

func exportedInterfaces(f *ast.File) []string {
	var out []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !ts.Name.IsExported() {
				continue
			}
			if _, ok := ts.Type.(*ast.InterfaceType); ok {
				out = append(out, ts.Name.Name)
			}
		}
	}
	return out
}

func rel(dir, path string) string {
	r, err := filepath.Rel(dir, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(r)
}

var routeMethods = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Delete": "DELETE", "Patch": "PATCH"}

type parsedFile struct {
	rel  string
	file *ast.File
	uses []string
}

type methodDecl struct {
	file string
	line int
	uses []string
}

// parseRoutes lit les r.Get("/…", h) (et Post, Put, Delete, Patch) des
// fichiers de cmd/jarvisapp ; un motif qui n'est pas un littéral est
// ignoré.
func parseRoutes(dir, module string) ([]Route, []string) {
	app := filepath.Join(dir, "cmd", "jarvisapp")
	entries, err := os.ReadDir(app)
	if err != nil {
		return nil, []string{"routes non lues : " + err.Error()}
	}
	var warnings []string
	var files []parsedFile
	fset := token.NewFileSet()
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || strings.HasSuffix(n, "_templ.go") {
			continue
		}
		path := filepath.Join(app, n)
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			continue // déjà signalé par parsePackages
		}
		var uses []string
		for _, imp := range internalImports(f, module) {
			if imp != templatesPkg && !strings.HasPrefix(imp, templatesPkg+"/") {
				uses = append(uses, imp)
			}
		}
		files = append(files, parsedFile{rel: rel(dir, path), file: f, uses: uniqSorted(uses)})
	}
	methods := map[string]methodDecl{}
	for _, pf := range files {
		for _, d := range pf.file.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil {
				methods[fd.Name.Name] = methodDecl{file: pf.rel, line: fset.Position(fd.Pos()).Line, uses: pf.uses}
			}
		}
	}
	var routes []Route
	for _, pf := range files {
		for _, d := range pf.file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) < 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				method, ok := routeMethods[sel.Sel.Name]
				if !ok {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				pattern, err := strconv.Unquote(lit.Value)
				if err != nil || !strings.HasPrefix(pattern, "/") {
					return true
				}
				r := Route{Method: method, Pattern: pattern, Group: fd.Name.Name, File: pf.rel, Line: fset.Position(call.Pos()).Line, Uses: pf.uses}
				switch h := call.Args[len(call.Args)-1].(type) {
				case *ast.FuncLit:
					r.Handler = "(fonction anonyme)"
				case *ast.SelectorExpr:
					r.Handler = h.Sel.Name
					if md, ok := methods[h.Sel.Name]; ok {
						r.File, r.Line, r.Uses = md.file, md.line, md.uses
					}
				default:
					r.Handler = types.ExprString(h)
				}
				routes = append(routes, r)
				return true
			})
		}
	}
	sort.SliceStable(routes, func(i, j int) bool {
		if routes[i].Pattern != routes[j].Pattern {
			return routes[i].Pattern < routes[j].Pattern
		}
		return routes[i].Method < routes[j].Method
	})
	return routes, warnings
}

// parseCollections lit les options de collections MongoDB de flags.go :
// fs.StringVar(&x, "<nom>-collection", "<défaut>", "<description>"), et
// les préfixes de collections ("<nom>-prefix" dont la description parle
// de collections).
func parseCollections(path string) ([]Collection, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []Collection
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 4 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "StringVar" {
			return true
		}
		name, ok1 := stringLit(call.Args[1])
		def, ok2 := stringLit(call.Args[2])
		desc, ok3 := stringLit(call.Args[3])
		if !ok1 || !ok2 || !ok3 || def == "" {
			return true
		}
		switch {
		case strings.HasSuffix(name, "-collection"):
			out = append(out, Collection{Name: def, Flag: name, Description: desc})
		case strings.HasSuffix(name, "-prefix") && strings.Contains(strings.ToLower(desc), "collections"):
			out = append(out, Collection{Name: def, Flag: name, Description: desc, Prefix: true})
		}
		return true
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
