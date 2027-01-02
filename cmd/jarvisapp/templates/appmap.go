package templates

import (
	"context"
	"net/url"
	"strings"

	"github.com/a-h/templ"

	"github.com/JulianAndrieux/Jarvis/internal/appmap"
	"github.com/JulianAndrieux/Jarvis/internal/features"
)

// Onglet Carte de l'Admin (option features.AppMap) : vues préparées par
// cmd/jarvisapp ; tout le texte (doc, commentaires, messages) est échappé
// par templ.

type appMapTabKey struct{}

// WithAppMapTab : la page montre le lien « Carte ».
func WithAppMapTab(ctx context.Context) context.Context {
	return context.WithValue(ctx, appMapTabKey{}, true)
}

func hasAppMapTab(ctx context.Context) bool { return ctx.Value(appMapTabKey{}) != nil }

// AppMapStat : un chiffre de la synthèse.
type AppMapStat struct {
	Label string
	Value int
}

// RouteView : une route et ce qu'elle utilise.
type RouteView struct {
	appmap.Route
	OwnerOnly bool
}

// RouteGroupView : les routes déclarées par une même fonction.
type RouteGroupView struct {
	Name   string
	Routes []RouteView
}

// PackageView : un paquet de la carte.
type PackageView struct{ appmap.Package }

// DomainView : les paquets d'un domaine de la documentation.
type DomainView struct {
	Name     string
	Packages []PackageView
}

// PackageFocusView : la fiche d'un paquet (?focus=).
type PackageFocusView struct {
	Package PackageView
	Routes  []RouteView
}

// AppMapView : la page Carte.
type AppMapView struct {
	Error    string // carte indisponible
	Warnings []string
	Module   string
	Stats    []AppMapStat
	Groups   []RouteGroupView
	Domains  []DomainView
	Features []features.State
	Flows    []appmap.Flow
	Focus    *PackageFocusView
}

// CollectionRowView : une collection, déclarée ou mesurée.
type CollectionRowView struct {
	Name, Flag, Description string
	Declared, Measured      bool
	Others                  bool // ligne « N autres » de la mesure
	Count, Size             int64
}

// DocFieldView : un champ d'un type de document.
type DocFieldView struct{ Name, JSON, Type, Description string }

// DocTypeView : un type de document du registre.
type DocTypeView struct {
	Name, Description string
	Fields            []DocFieldView
}

// AppMapDataView : le fragment Données.
type AppMapDataView struct {
	Measured bool
	Server   string   // serveur dont viennent les chiffres
	Errors   []string // serveurs non mesurés
	Rows     []CollectionRowView
	DocTypes []DocTypeView
}

// AppMapFocusURL : le lien de la fiche d'un paquet (les / restent lisibles).
func AppMapFocusURL(path string) string {
	return "/admin/map?focus=" + strings.ReplaceAll(url.QueryEscape(path), "%2F", "/")
}

func focusURL(path string) templ.SafeURL { return templ.SafeURL(AppMapFocusURL(path)) }

func dashIfEmpty(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func countText(r CollectionRowView) string {
	if !r.Measured {
		return "—"
	}
	return itoa(int(r.Count))
}

func sizeText(r CollectionRowView) string {
	if !r.Measured {
		return "—"
	}
	return HumanSize(r.Size)
}
