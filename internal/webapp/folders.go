package webapp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Dossiers de la bibliothèque (ticket « dossiers et import qui garde les
// sous-dossiers »).
//
// Un dossier est une entité à identifiant ; un document pointe vers un
// identifiant (Job.FolderID), jamais vers un chemin. Les chemins
// (« /Factures/2025 ») sont calculés à partir de l'arbre (FolderTree) :
// c'est sous cette forme qu'ils entrent (import, dossier surveillé,
// assistant) et sortent (affichage). Renommer ou déplacer un dossier ne
// touche donc qu'un champ d'un seul dossier — ses sous-dossiers et ses
// documents suivent d'eux-mêmes, sans réécrire des milliers de documents.
// La racine est l'absence de dossier (FolderID vide).

// Folder est un dossier de la bibliothèque d'un environnement.
type Folder struct {
	ID string
	// Env : renseigné par le store à la lecture, comme Job.Env.
	Env tenancy.EnvID
	// ParentID : "" pour un dossier à la racine.
	ParentID  string
	Name      string
	CreatedAt time.Time
	// Version monte à chaque écriture (ancrage du changeset).
	Version int
}

var (
	ErrFolderExists      = errors.New("un dossier de ce nom existe déjà à cet endroit")
	ErrFolderNotEmpty    = errors.New("le dossier n'est pas vide")
	ErrFolderCycle       = errors.New("un dossier ne peut pas être déplacé dans lui-même ni dans un de ses sous-dossiers")
	ErrInvalidFolderName = errors.New("nom de dossier invalide")
	ErrFolderNotFound    = errors.New("dossier introuvable")
	ErrFoldersDisabled   = errors.New("les dossiers ne sont pas configurés")
)

// FolderStore est le port de persistance des dossiers. Comme Store : une
// vue sans portée refuse tout (tenancy.ErrNoEnv), et deux environnements
// ne se voient jamais.
type FolderStore interface {
	For(scope tenancy.Scope) FolderStore
	// CreateFolder enregistre f (ID fourni par l'appelant, Name déjà
	// nettoyé). ErrFolderExists si un frère porte déjà ce nom, sans tenir
	// compte de la casse.
	CreateFolder(ctx context.Context, f Folder) (Folder, error)
	GetFolder(ctx context.Context, id string) (Folder, bool, error)
	ListFolders(ctx context.Context) ([]Folder, error)
	// SetFolderName / SetFolderParent : écritures ciblées d'un seul champ.
	// ErrFolderNotFound, ErrFolderExists (collision avec un frère). Le
	// contrôle des boucles est fait par l'appelant, qui a l'arbre.
	SetFolderName(ctx context.Context, id, name string) error
	SetFolderParent(ctx context.Context, id, parentID string) error
	// DeleteFolder ne vérifie pas la vacuité : c'est le JobManager qui la
	// vérifie (il voit aussi les documents et le changeset).
	DeleteFolder(ctx context.Context, id string) error
}

// MaxFolderNameLen borne un nom de dossier (en caractères), comme la
// plupart des systèmes de fichiers.
const MaxFolderNameLen = 255

// CleanFolderName rend le nom normalisé (espaces retirés, Unicode NFC —
// macOS rend les noms de fichiers en NFD), ou ErrInvalidFolderName.
func CleanFolderName(name string) (string, error) {
	name = norm.NFC.String(strings.TrimSpace(name))
	switch {
	case name == "":
		return "", fmt.Errorf("%w : nom vide", ErrInvalidFolderName)
	case name == "." || name == "..":
		return "", fmt.Errorf("%w : %q", ErrInvalidFolderName, name)
	case strings.ContainsAny(name, `/\`):
		return "", fmt.Errorf("%w : %q contient un séparateur (/ ou \\)", ErrInvalidFolderName, name)
	case utf8.RuneCountInString(name) > MaxFolderNameLen:
		return "", fmt.Errorf("%w : plus de %d caractères", ErrInvalidFolderName, MaxFolderNameLen)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w : caractère de contrôle", ErrInvalidFolderName)
		}
	}
	return name, nil
}

// NameKey : la clé d'unicité d'un nom parmi ses frères (sans casse, comme
// sous Windows).
func NameKey(name string) string { return strings.ToLower(norm.NFC.String(name)) }

// ParseFolderPath découpe un chemin saisi (« /Factures/2025 »,
// « Factures\2025 ») en noms nettoyés. Vide ou « / » : la racine (nil).
func ParseFolderPath(path string) ([]string, error) {
	path = strings.ReplaceAll(path, `\`, "/")
	var out []string
	for _, seg := range strings.Split(path, "/") {
		if strings.TrimSpace(seg) == "" {
			continue
		}
		name, err := CleanFolderName(seg)
		if err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}

// maxFolderDepth borne toute remontée dans l'arbre : une boucle dans les
// données (écrite par deux commits croisés, par exemple) ne doit jamais
// faire tourner une page sans fin.
const maxFolderDepth = 64

// FolderTree est l'arbre des dossiers d'un environnement, calculé en
// mémoire à partir de ListFolders.
type FolderTree struct {
	byID     map[string]Folder
	children map[string][]Folder
}

// FolderEntry : un dossier dans l'ordre d'affichage, avec sa profondeur.
type FolderEntry struct {
	Folder
	Depth int
	Path  string
}

// NewFolderTree construit l'arbre. Un dossier dont le parent est inconnu
// est rattaché à la racine (jamais perdu).
func NewFolderTree(folders []Folder) *FolderTree {
	t := &FolderTree{byID: map[string]Folder{}, children: map[string][]Folder{}}
	for _, f := range folders {
		t.byID[f.ID] = f
	}
	for _, f := range folders {
		parent := f.ParentID
		if _, ok := t.byID[parent]; !ok {
			parent = ""
		}
		t.children[parent] = append(t.children[parent], f)
	}
	for k := range t.children {
		c := t.children[k]
		sort.Slice(c, func(i, j int) bool { return NameKey(c[i].Name) < NameKey(c[j].Name) })
	}
	return t
}

// Get rend le dossier id.
func (t *FolderTree) Get(id string) (Folder, bool) {
	f, ok := t.byID[id]
	return f, ok
}

// parent : le parent effectif (inconnu = racine).
func (t *FolderTree) parent(f Folder) string {
	if _, ok := t.byID[f.ParentID]; !ok {
		return ""
	}
	return f.ParentID
}

// Breadcrumb : les dossiers de la racine jusqu'à id compris.
func (t *FolderTree) Breadcrumb(id string) []Folder {
	var rev []Folder
	cur := id
	for i := 0; cur != "" && i < maxFolderDepth; i++ {
		f, ok := t.byID[cur]
		if !ok {
			break
		}
		rev = append(rev, f)
		cur = t.parent(f)
	}
	out := make([]Folder, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

// Path : le chemin lisible de id (« / » pour la racine).
func (t *FolderTree) Path(id string) string {
	crumbs := t.Breadcrumb(id)
	if len(crumbs) == 0 {
		return "/"
	}
	var b strings.Builder
	for _, f := range crumbs {
		b.WriteString("/")
		b.WriteString(f.Name)
	}
	return b.String()
}

// Children : les sous-dossiers directs de id, triés par nom.
func (t *FolderTree) Children(id string) []Folder { return t.children[id] }

// Child : le sous-dossier de parentID nommé name (sans casse).
func (t *FolderTree) Child(parentID, name string) (Folder, bool) {
	key := NameKey(name)
	for _, f := range t.children[parentID] {
		if NameKey(f.Name) == key {
			return f, true
		}
	}
	return Folder{}, false
}

// Resolve : l'identifiant du dossier au chemin donné ("" pour la racine).
func (t *FolderTree) Resolve(path string) (string, bool) {
	names, err := ParseFolderPath(path)
	if err != nil {
		return "", false
	}
	cur := ""
	for _, n := range names {
		f, ok := t.Child(cur, n)
		if !ok {
			return "", false
		}
		cur = f.ID
	}
	return cur, true
}

// Descendants : id et tous ses sous-dossiers (id "" : tout l'arbre,
// racine comprise).
func (t *FolderTree) Descendants(id string) []string {
	out := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(out); i++ {
		for _, c := range t.children[out[i]] {
			if !seen[c.ID] {
				seen[c.ID] = true
				out = append(out, c.ID)
			}
		}
	}
	return out
}

// IsDescendant : id est ancestor lui-même ou un de ses sous-dossiers.
func (t *FolderTree) IsDescendant(id, ancestor string) bool {
	cur := id
	for i := 0; i <= maxFolderDepth; i++ {
		if cur == ancestor {
			return true
		}
		f, ok := t.byID[cur]
		if !ok || cur == "" {
			return false
		}
		cur = t.parent(f)
	}
	return true // boucle dans les données : on se garde de l'aggraver
}

// All : tous les dossiers atteignables depuis la racine, en profondeur
// d'abord (l'ordre d'affichage de l'arbre).
func (t *FolderTree) All() []FolderEntry {
	var out []FolderEntry
	seen := map[string]bool{}
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		if depth > maxFolderDepth {
			return
		}
		for _, f := range t.children[parent] {
			if seen[f.ID] {
				continue
			}
			seen[f.ID] = true
			out = append(out, FolderEntry{Folder: f, Depth: depth, Path: t.Path(f.ID)})
			walk(f.ID, depth+1)
		}
	}
	walk("", 0)
	return out
}
