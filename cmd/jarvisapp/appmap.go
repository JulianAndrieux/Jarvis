package main

import (
	"context"
	"log/slog"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/appmap"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
)

// Onglet Carte de l'Admin (option features.AppMap) : la carte de Jarvis,
// lue dans le dépôt (internal/appmap) et jointe à ce que la Supervision
// mesure déjà. Deux GET sans action, réservés au propriétaire comme tout
// /admin. Option éteinte : ni lien, ni route (404), rien n'est lu.

func (s *Server) appMapRoutes(r chi.Router) {
	r.Get("/admin/map", s.handleAppMap)
	r.Get("/admin/map/data", s.handleAppMapData)
}

func (s *Server) appMapOn() bool { return s.Features.Enabled(features.AppMap) }

// withAppMapTab : le lien de l'onglet, seulement s'il est actif.
func (s *Server) withAppMapTab(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.appMapOn() && (!s.authEnabled() || scopeOf(r).IsOwner()) {
			r = r.WithContext(templates.WithAppMapTab(r.Context()))
		}
		next.ServeHTTP(w, r)
	})
}

// appMapCache garde la dernière carte tant que l'empreinte du dépôt ne
// change pas. Un échec n'est jamais gardé ; sans empreinte (pas de dépôt
// git), la carte est reconstruite à chaque visite.
type appMapCache struct {
	mu sync.Mutex
	fp string
	m  *appmap.Map
	// Remplaçables par les tests ; nil : projectinfo.Fingerprint, appmap.Build.
	fingerprint func(ctx context.Context, dir string) (string, error)
	build       func(dir string) (*appmap.Map, error)
}

// get rend la carte, et un avertissement si elle n'a pas pu être gardée.
func (c *appMapCache) get(ctx context.Context, dir string) (*appmap.Map, string, error) {
	fingerprint, build := c.fingerprint, c.build
	if fingerprint == nil {
		fingerprint = projectinfo.Fingerprint
	}
	if build == nil {
		build = appmap.Build
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	fp, fpErr := fingerprint(ctx, dir)
	if fpErr == nil && c.m != nil && fp == c.fp {
		return c.m, "", nil
	}
	m, err := build(dir)
	if err != nil {
		return nil, "", err
	}
	if fpErr != nil {
		return m, "Empreinte du dépôt indisponible, carte recalculée à chaque visite : " + fpErr.Error(), nil
	}
	c.fp, c.m = fp, m
	return m, "", nil
}

func (s *Server) handleAppMap(w http.ResponseWriter, r *http.Request) {
	if !s.appMapOn() {
		http.NotFound(w, r)
		return
	}
	m, warn, err := s.appMap.get(r.Context(), s.ModuleDir)
	if err != nil {
		slog.ErrorContext(r.Context(), "jarvisapp: carte de l'application indisponible", "dir", s.ModuleDir, "err", err)
		renderAgentPage(w, r, http.StatusOK, templates.AppMapPage(templates.AppMapView{Error: err.Error()}), "carte")
		return
	}
	v, ok := buildAppMapView(m, r.URL.Query().Get("focus"), s.Features.List())
	if !ok {
		http.Error(w, "Paquet inconnu.", http.StatusNotFound)
		return
	}
	if warn != "" {
		v.Warnings = append([]string{warn}, v.Warnings...)
	}
	renderAgentPage(w, r, http.StatusOK, templates.AppMapPage(v), "carte")
}

func (s *Server) handleAppMapData(w http.ResponseWriter, r *http.Request) {
	if !s.appMapOn() {
		http.NotFound(w, r)
		return
	}
	var cols []appmap.Collection
	if m, _, err := s.appMap.get(r.Context(), s.ModuleDir); err == nil {
		cols = m.Collections
	}
	servers := querySizers(r.Context(), s.DBSizers, monitorStorageTimeout)
	renderAgentPage(w, r, http.StatusOK, templates.AppMapData(buildAppMapData(cols, servers, s.Registry)), "carte, données")
}

func routeViews(rs []appmap.Route) []templates.RouteView {
	out := make([]templates.RouteView, 0, len(rs))
	for _, r := range rs {
		out = append(out, templates.RouteView{Route: r, OwnerOnly: requiresOwner(r.Pattern)})
	}
	return out
}

// undocumented : le domaine des paquets absents de la documentation.
const undocumented = "Non décrits dans la documentation"

// buildAppMapView prépare la page ; faux si focus nomme un paquet inconnu.
func buildAppMapView(m *appmap.Map, focus string, feats []features.State) (templates.AppMapView, bool) {
	v := templates.AppMapView{Module: m.Module, Warnings: m.Warnings, Features: feats, Flows: m.Flows}
	if focus != "" {
		p, ok := m.Package(focus)
		if !ok {
			return v, false
		}
		v.Focus = &templates.PackageFocusView{Package: templates.PackageView{Package: p}, Routes: routeViews(m.RoutesUsing(focus))}
	}

	groups := map[string][]appmap.Route{}
	for _, r := range m.Routes {
		groups[r.Group] = append(groups[r.Group], r)
	}
	names := make([]string, 0, len(groups))
	for n := range groups {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v.Groups = append(v.Groups, templates.RouteGroupView{Name: n, Routes: routeViews(groups[n])})
	}

	var order []string
	domains := map[string][]templates.PackageView{}
	var binaries, lines, tests, ifaces int
	for _, p := range m.Packages {
		d := p.Domain
		if d == "" {
			d = undocumented
		}
		if _, seen := domains[d]; !seen && d != undocumented {
			order = append(order, d)
		}
		domains[d] = append(domains[d], templates.PackageView{Package: p})
		if p.Binary {
			binaries++
		}
		lines += p.Lines
		tests += p.TestFiles
		ifaces += len(p.Interfaces)
	}
	if len(domains[undocumented]) > 0 {
		order = append(order, undocumented)
	}
	for _, d := range order {
		v.Domains = append(v.Domains, templates.DomainView{Name: d, Packages: domains[d]})
	}

	on := 0
	for _, f := range feats {
		if f.On {
			on++
		}
	}
	v.Stats = []templates.AppMapStat{
		{Label: "paquets", Value: len(m.Packages) - binaries},
		{Label: "binaires", Value: binaries},
		{Label: "routes", Value: len(m.Routes)},
		{Label: "interfaces (ports)", Value: ifaces},
		{Label: "lignes de Go", Value: lines},
		{Label: "fichiers de tests", Value: tests},
		{Label: "collections déclarées", Value: len(m.Collections)},
		{Label: "options allumées", Value: on},
		{Label: "flux sortants", Value: len(m.Flows)},
	}
	return v, true
}

// buildAppMapData joint les collections déclarées aux mesures du premier
// serveur qui a répondu : déclarées d'abord, puis préfixes, puis celles
// qu'aucune option ne déclare, puis la ligne « N autres » de la mesure.
func buildAppMapData(cols []appmap.Collection, servers []sysmon.ServerSizes, reg *doctype.Registry) templates.AppMapDataView {
	var v templates.AppMapDataView
	var measured []sysmon.CollectionSize
	for _, srv := range servers {
		if srv.Err != "" {
			v.Errors = append(v.Errors, srv.Server.Name+" : "+srv.Err)
			continue
		}
		if !v.Measured {
			v.Measured, v.Server, measured = true, srv.Server.Name, srv.Collections
		}
	}
	used := make([]bool, len(measured))
	var prefixes []templates.CollectionRowView
	for _, c := range cols {
		row := templates.CollectionRowView{Name: c.Name, Flag: c.Flag, Description: c.Description, Declared: true}
		for i, mc := range measured {
			if used[i] || mc.Others {
				continue
			}
			if (c.Prefix && strings.HasPrefix(mc.Name, c.Name)) || (!c.Prefix && mc.Name == c.Name) {
				used[i], row.Measured = true, true
				row.Count += mc.Count
				row.Size += mc.Weight()
			}
		}
		if c.Prefix {
			row.Name += "*"
			prefixes = append(prefixes, row)
		} else {
			v.Rows = append(v.Rows, row)
		}
	}
	v.Rows = append(v.Rows, prefixes...)
	var others []templates.CollectionRowView
	for i, mc := range measured {
		if used[i] {
			continue
		}
		row := templates.CollectionRowView{Name: mc.Name, Measured: true, Others: mc.Others, Count: mc.Count, Size: mc.Weight()}
		if mc.Others {
			others = append(others, row)
		} else {
			v.Rows = append(v.Rows, row)
		}
	}
	v.Rows = append(v.Rows, others...)
	v.DocTypes = docTypeViews(reg)
	return v
}

// docTypeViews : les types du registre et leurs champs exportés.
func docTypeViews(reg *doctype.Registry) []templates.DocTypeView {
	if reg == nil {
		return nil
	}
	var out []templates.DocTypeView
	for _, r := range reg.Registrations() {
		d := templates.DocTypeView{Name: r.Name, Description: r.Description}
		if r.Type != nil && r.Type.Kind() == reflect.Struct {
			for i := 0; i < r.Type.NumField(); i++ {
				f := r.Type.Field(i)
				if !f.IsExported() {
					continue
				}
				json, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if json == "-" {
					continue
				}
				d.Fields = append(d.Fields, templates.DocFieldView{Name: f.Name, JSON: json, Type: fieldType(f.Type), Description: f.Tag.Get("desc")})
			}
		}
		out = append(out, d)
	}
	return out
}

// fieldType : le type d'un champ, sans l'enveloppe schema.Field[…].
func fieldType(t reflect.Type) string {
	s := t.String()
	if inner, ok := strings.CutPrefix(s, "schema.Field["); ok && strings.HasSuffix(inner, "]") {
		return strings.TrimSuffix(inner, "]")
	}
	return s
}
