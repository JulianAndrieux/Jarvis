// Package projects regroupe, sous un projet, des éléments venus de
// plusieurs endroits de Jarvis — dossiers de documents, emails, notes,
// tâches — et donne à l'assistant un contexte qui dure d'une conversation
// à l'autre (nom, description, consignes propres au projet).
//
// Un projet est cloisonné par environnement, comme les notes : partagé par
// les membres de l'environnement, pas privé à un user. Rattacher, détacher
// et modifier le texte d'un projet sont des modifications humaines : elles
// passent par le journal et le changeset (Overlay, Applier). Créer et
// supprimer un projet sont des actions, immédiates.
//
// Un rattachement (Link) est une entité à part, d'identifiant fixe
// « <projet>/<genre>/<cible> » : deux personnes qui rattachent deux
// éléments différents au même projet ne se gênent jamais au commit.
package projects

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Project : un projet.
type Project struct {
	ID  string        `bson:"project_id" json:"id"`
	Env tenancy.EnvID `bson:"env_id" json:"env"`
	// Name, Description, Instructions : les champs écrits par un humain
	// (cf. Field). Instructions : ajoutées aux consignes de l'assistant
	// quand il travaille dans ce projet.
	Name         string         `bson:"name" json:"name"`
	Description  string         `bson:"description" json:"description"`
	Instructions string         `bson:"instructions" json:"instructions"`
	CreatedAt    time.Time      `bson:"created_at" json:"created_at"`
	UpdatedAt    time.Time      `bson:"updated_at" json:"updated_at"`
	CreatedBy    tenancy.UserID `bson:"created_by,omitempty" json:"created_by,omitempty"`
	// Version augmente à chaque modification d'un champ (diagnostic des
	// conflits ; le contrôle, lui, se fait par champ).
	Version int `bson:"version" json:"version"`
}

// LinkKind : le genre d'un élément rattaché.
type LinkKind string

const (
	KindFolder LinkKind = "folder" // dossier de documents (webapp.Folder)
	KindEmail  LinkKind = "email"
	KindNote   LinkKind = "note"
	KindTask   LinkKind = "task"
)

// Kinds : les genres rattachables, dans l'ordre d'affichage.
var Kinds = []LinkKind{KindFolder, KindEmail, KindNote, KindTask}

// ValidKind : k est un genre rattachable.
func ValidKind(k LinkKind) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Link : un élément rattaché à un projet.
type Link struct {
	ID        string        `bson:"link_id" json:"id"`
	Env       tenancy.EnvID `bson:"env_id" json:"env"`
	ProjectID string        `bson:"project_id" json:"project_id"`
	Kind      LinkKind      `bson:"kind" json:"kind"`
	Target    string        `bson:"target" json:"target"`
	// Label : le libellé de l'élément au moment du rattachement — de quoi
	// afficher un élément supprimé depuis.
	Label     string         `bson:"label" json:"label"`
	CreatedAt time.Time      `bson:"created_at" json:"created_at"`
	CreatedBy tenancy.UserID `bson:"created_by,omitempty" json:"created_by,omitempty"`
}

// LinkID : l'identifiant fixe d'un rattachement.
func LinkID(projectID string, kind LinkKind, target string) string {
	return projectID + "/" + string(kind) + "/" + target
}

// ProjectOfLink : le projet d'un identifiant de rattachement (LinkID).
func ProjectOfLink(linkID string) string {
	p, _, _ := strings.Cut(linkID, "/")
	return p
}

// LinkQuery filtre les rattachements ; un champ vide ne filtre pas.
type LinkQuery struct {
	ProjectID string
	Kind      LinkKind
	Target    string
}

// Matches : l satisfait q. Un seul exemplaire du prédicat, partagé par la
// fake et par l'overlay.
func (q LinkQuery) Matches(l Link) bool {
	if q.ProjectID != "" && l.ProjectID != q.ProjectID {
		return false
	}
	if q.Kind != "" && l.Kind != q.Kind {
		return false
	}
	if q.Target != "" && l.Target != q.Target {
		return false
	}
	return true
}

// Field : un champ texte d'un projet, modifiable par un humain. Sa valeur
// est aussi le nom du champ en base.
type Field string

const (
	FieldName         Field = "name"
	FieldDescription  Field = "description"
	FieldInstructions Field = "instructions"
)

// Fields : les champs texte, dans l'ordre.
var Fields = []Field{FieldName, FieldDescription, FieldInstructions}

// ValidField : f est un champ texte d'un projet.
func ValidField(f Field) bool {
	for _, x := range Fields {
		if x == f {
			return true
		}
	}
	return false
}

// Get : la valeur du champ f de p.
func (p Project) Get(f Field) string {
	switch f {
	case FieldName:
		return p.Name
	case FieldDescription:
		return p.Description
	case FieldInstructions:
		return p.Instructions
	}
	return ""
}

// set écrit la valeur du champ f (champ inconnu : rien).
func (p *Project) set(f Field, v string) {
	switch f {
	case FieldName:
		p.Name = v
	case FieldDescription:
		p.Description = v
	case FieldInstructions:
		p.Instructions = v
	}
}

// Bornes (en caractères, pas en octets).
const (
	MaxName            = 200
	MaxDescription     = 2000
	MaxInstructions    = 8000
	MaxLinksPerProject = 1000
)

var (
	ErrNotFound     = errors.New("projets: introuvable")
	ErrLinkExists   = errors.New("projets: déjà rattaché à ce projet")
	ErrInvalidKind  = errors.New("projets: genre d'élément inconnu")
	ErrInvalidName  = errors.New("projets: le nom est obligatoire")
	ErrInvalidField = errors.New("projets: champ inconnu")
	ErrTooLong      = errors.New("projets: texte trop long")
	ErrTooManyLinks = errors.New("projets: trop d'éléments rattachés")
)

// Store persiste projets et rattachements (MongoStore en production,
// FakeStore en test).
type Store interface {
	// For : la même persistance vue depuis un environnement. Sans portée,
	// toute opération est refusée (tenancy.ErrNoEnv).
	For(scope tenancy.Scope) Store
	CreateProject(ctx context.Context, p Project) error
	GetProject(ctx context.Context, id string) (Project, bool, error)
	// ListProjects : par nom, sans casse.
	ListProjects(ctx context.Context) ([]Project, error)
	// SetProjectText : écriture ciblée d'un champ texte (Version
	// incrémentée, UpdatedAt = at) ; projet inconnu : ErrNotFound.
	SetProjectText(ctx context.Context, id string, f Field, value string, at time.Time) error
	// DeleteProject retire le projet et ses rattachements (jamais les
	// éléments eux-mêmes).
	DeleteProject(ctx context.Context, id string) error
	// AddLink : l.ID est imposé par le store (LinkID) ; déjà rattaché :
	// ErrLinkExists.
	AddLink(ctx context.Context, l Link) error
	RemoveLink(ctx context.Context, projectID string, kind LinkKind, target string) error
	// ListLinks : le plus récent d'abord.
	ListLinks(ctx context.Context, q LinkQuery) ([]Link, error)
}

// SortProjects : par nom sans casse, puis par identifiant.
func SortProjects(ps []Project) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := strings.ToLower(ps[i].Name), strings.ToLower(ps[j].Name)
		if a != b {
			return a < b
		}
		return ps[i].ID < ps[j].ID
	})
}

// SortLinks : le plus récent d'abord, puis par identifiant.
func SortLinks(ls []Link) {
	sort.SliceStable(ls, func(i, j int) bool {
		if !ls[i].CreatedAt.Equal(ls[j].CreatedAt) {
			return ls[i].CreatedAt.After(ls[j].CreatedAt)
		}
		return ls[i].ID < ls[j].ID
	})
}
