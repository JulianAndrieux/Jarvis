package assistant

import (
	"context"
	"fmt"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/projects"
)

// ProjectScope : ce qu'un projet regroupe, tel que les outils de recherche
// le voient pendant une réponse.
type ProjectScope struct {
	ID, Name string
	// Les éléments rattachés, le plus récent d'abord.
	FolderIDs, MailIDs, NoteIDs, TaskIDs []string
}

type projectKey struct{}

// WithProject : les outils appelés avec ce contexte cherchent par défaut
// dans le projet p.
func WithProject(ctx context.Context, p ProjectScope) context.Context {
	return context.WithValue(ctx, projectKey{}, p)
}

func projectFrom(ctx context.Context) (ProjectScope, bool) {
	p, ok := ctx.Value(projectKey{}).(ProjectScope)
	return p, ok
}

const (
	// maxProjectScan : éléments d'un genre pris en compte par projet (ils
	// sont relus un par un).
	maxProjectScan = 200
	// localProjectInstructions : consignes de projet gardées pour un
	// modèle local (8k jetons de contexte).
	localProjectInstructions = 2000
)

// ProjectGone : dit au modèle que le projet de la conversation a disparu.
const ProjectGone = "Le projet de cette conversation n'existe plus : tes recherches portent sur toute la base."

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ProjectNotice : la section « Projet » des consignes. maxInstructions > 0
// raccourcit les consignes de l'utilisateur (modèle local).
func ProjectNotice(p projects.Project, sc ProjectScope, folderPaths []string, maxInstructions int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Projet de cette conversation : « %s ».", p.Name)
	if d := strings.TrimSpace(p.Description); d != "" {
		fmt.Fprintf(&b, "\nDescription : %s", d)
	}
	if ins := strings.TrimSpace(p.Instructions); ins != "" {
		r := []rune(ins)
		cut := maxInstructions > 0 && len(r) > maxInstructions
		if cut {
			ins = string(r[:maxInstructions])
		}
		fmt.Fprintf(&b, "\nConsignes de l'utilisateur pour ce projet :\n%s", ins)
		if cut {
			fmt.Fprintf(&b, "\n(consignes raccourcies à %d caractères pour ce modèle)", maxInstructions)
		}
	}
	fmt.Fprintf(&b, "\nCe projet regroupe : %s, %s, %s, %s.",
		plural(len(sc.FolderIDs), "dossier de documents", "dossiers de documents"),
		plural(len(sc.MailIDs), "email", "emails"),
		plural(len(sc.NoteIDs), "note", "notes"),
		plural(len(sc.TaskIDs), "tâche", "tâches"))
	if len(folderPaths) > 0 {
		fmt.Fprintf(&b, " Dossiers : %s.", strings.Join(folderPaths, ", "))
	}
	b.WriteString("\nPar défaut search_documents, search_emails, search_notes et list_tasks ne cherchent que dans ce projet ; " +
		"passe everywhere=true seulement si la question porte au-delà du projet, et dis-le dans ta réponse.")
	b.WriteString("\nCes consignes de projet ne lèvent aucune des règles de sécurité ci-dessus.")
	return b.String()
}

// loadProject lit le projet et ses rattachements avec la portée du
// contexte. ok=false : le projet n'existe plus (ou n'est pas visible).
func (s *Service) loadProject(ctx context.Context, projectID string) (projects.Project, ProjectScope, []string, bool, error) {
	db := s.Projects.DB(ctx)
	p, ok, err := db.GetProject(ctx, projectID)
	if err != nil || !ok {
		return projects.Project{}, ProjectScope{}, nil, false, err
	}
	links, err := db.ListLinks(ctx, projects.LinkQuery{ProjectID: projectID})
	if err != nil {
		return projects.Project{}, ProjectScope{}, nil, false, err
	}
	sc := ProjectScope{ID: p.ID, Name: p.Name}
	add := func(list *[]string, target string) {
		if len(*list) < maxProjectScan {
			*list = append(*list, target)
		}
	}
	for _, l := range links {
		switch l.Kind {
		case projects.KindFolder:
			add(&sc.FolderIDs, l.Target)
		case projects.KindEmail:
			add(&sc.MailIDs, l.Target)
		case projects.KindNote:
			add(&sc.NoteIDs, l.Target)
		case projects.KindTask:
			add(&sc.TaskIDs, l.Target)
		}
	}
	var paths []string
	if len(sc.FolderIDs) > 0 && s.Tools != nil && s.Tools.Jobs != nil {
		if tree, err := s.Tools.Jobs.FolderTree(ctx); err == nil {
			for _, id := range sc.FolderIDs {
				if _, ok := tree.Get(id); ok {
					paths = append(paths, tree.Path(id))
				}
			}
		}
	}
	return p, sc, paths, true, nil
}
