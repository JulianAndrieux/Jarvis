package webapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// DefaultListLimit borne le nombre de jobs retournés par List quand
// ListQuery.Limit vaut 0 — la bibliothèque de documents (jalon 17)
// n'affiche jamais une liste non bornée.
const DefaultListLimit = 200

// ListQuery filtre/borne un appel à Store.List.
type ListQuery struct {
	// Search, si non vide, ne retient que les jobs dont Filename,
	// DocType, un des Tags, Comment ou SearchText (le texte du document —
	// jalon 18, "chercher dans les documents") contient cette
	// sous-chaîne (insensible à la casse) — la barre de recherche de la
	// bibliothèque de documents.
	Search string
	// Status, si non vide, ne retient que les jobs dans cet état exact —
	// utilisé par JobManager.RecoverOrphaned (jalon 20) pour retrouver
	// les jobs laissés "pending"/"running" par un process précédent.
	Status Status
	// Limit : 0 -> DefaultListLimit.
	Limit int
	// SummaryOnly, si vrai, autorise le Store à omettre les champs lourds
	// (Content, Result, Thumbnail, Progress) des jobs retournés — la grille de la
	// bibliothèque de documents (jalon 22) n'affiche que des métadonnées,
	// et charger jusqu'à DefaultListLimit PDF complets pour ça était du
	// gaspillage. Un job ainsi chargé ne doit jamais être repassé tel quel
	// à Update (il écraserait Result par nil).
	SummaryOnly bool
	// Format, si non vide, ne retient que les fichiers de cette famille
	// ("pdf", "sheet"... cf. internal/formats) — filtre par type de la
	// bibliothèque (jalon 25). Un job antérieur au jalon 25, sans format
	// enregistré, est un PDF.
	Format string
	// CreatedFrom / CreatedBefore filtrent sur la date d'import
	// (CreatedAt), intervalle semi-ouvert [CreatedFrom, CreatedBefore) ;
	// une borne nulle ne filtre pas — filtre par date de la bibliothèque
	// (ticket "Ajouter un filtre sur les documents").
	CreatedFrom   time.Time
	CreatedBefore time.Time
	// SourceHash, si non vide, ne retient que les fichiers de ce SHA-256
	// exact — doublons de l'import en masse.
	SourceHash string
	// Folder, si non vide (forme normalisée, cf. NormalizeFolder), ne
	// retient que les jobs de ce dossier et de ses sous-dossiers — le
	// préfixe porte sur un segment entier ("OneDrive" ne retient pas
	// "OneDriveX").
	Folder string
	// ExcludeIndexOnly écarte les jobs de l'import en masse en mode
	// « stocker et indexer » (Job.IndexOnly) : l'attente du calme avant un
	// déploiement ne les compte pas — ils sont relancés au redémarrage
	// (RecoverOrphaned), et un import de milliers de fichiers bloquerait
	// sinon tout déploiement pendant des heures.
	ExcludeIndexOnly bool
}

// NormalizeFolder ramène le chemin d'un dossier à sa forme stockée :
// séparateur "/", sans "/" en tête ni en fin, segments vides et "."
// retirés, espaces autour des segments retirés. ".." est refusé.
//
// Minimum ajouté par le ticket « Import en masse » (le ticket des dossiers
// n'était pas dans main) : un seul champ (Job.Folder), une seule
// normalisation, un seul filtre (ListQuery.Folder) — à absorber par le
// ticket des dossiers.
func NormalizeFolder(s string) (string, error) {
	var parts []string
	for _, p := range strings.Split(strings.ReplaceAll(s, `\`, "/"), "/") {
		p = strings.TrimSpace(p)
		switch p {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("webapp: dossier %q : « .. » interdit", s)
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "/"), nil
}

// Matches dit si un job satisfait la requête — hors cloisonnement par
// environnement (c'est la portée du store qui s'en charge), hors tri et
// hors limite.
//
// Le prédicat est en Go, et c'est délibéré : il était déjà écrit dans
// FakeStore.List, MongoStore exprime le même filtre en $regex, et le
// contrat commun aux deux (mongo_store_test.go) surveille qu'ils
// s'accordent. L'extraire ici en fait le seul exemplaire, et le rend
// réutilisable par l'overlay du changeset (jalon 48), qui doit appliquer
// la même requête à des entités modifiées en mémoire que Mongo ne peut
// pas filtrer.
func (q ListQuery) Matches(j Job) bool {
	if q.Status != "" && j.Status != q.Status {
		return false
	}
	if q.Format != "" && string(familyOf(j)) != q.Format {
		return false
	}
	if q.SourceHash != "" && j.SourceHash != q.SourceHash {
		return false
	}
	if q.ExcludeIndexOnly && j.IndexOnly {
		return false
	}
	if q.Folder != "" && j.Folder != q.Folder && !strings.HasPrefix(j.Folder, q.Folder+"/") {
		return false
	}
	if !q.CreatedFrom.IsZero() && j.CreatedAt.Before(q.CreatedFrom) {
		return false
	}
	if !q.CreatedBefore.IsZero() && !j.CreatedAt.Before(q.CreatedBefore) {
		return false
	}
	if q.Search == "" {
		return true
	}
	return jobMatchesSearch(j, strings.ToLower(q.Search))
}

func jobMatchesSearch(j Job, lowerSearch string) bool {
	if strings.Contains(strings.ToLower(j.Filename), lowerSearch) {
		return true
	}
	if strings.Contains(strings.ToLower(j.DocType), lowerSearch) {
		return true
	}
	for _, tag := range j.Tags {
		if strings.Contains(strings.ToLower(tag), lowerSearch) {
			return true
		}
	}
	if strings.Contains(strings.ToLower(j.Comment), lowerSearch) {
		return true
	}
	return strings.Contains(strings.ToLower(j.SearchText), lowerSearch)
}

// Store est le port de persistance des jobs : création, lecture, mise à
// jour de statut/résultat, liste (pour la bibliothèque de documents).
// Même principe que triage.TextExtractor / vlm.Client / llm.Client /
// bbox.Extractor — une implémentation réelle (MongoStore) et une Fake en
// mémoire pour les tests (FakeStore), aucun autre code du paquet ne
// connaît la différence.
type Store interface {
	// For rend la même persistance vue depuis un environnement : toutes
	// les lectures et écritures de la vue rendue portent sur ce seul
	// environnement. C'est le seul moyen d'accéder aux données — un store
	// sans portée refuse toute opération (tenancy.ErrNoEnv) plutôt que de
	// travailler dans un environnement vide.
	For(scope tenancy.Scope) Store
	// Create persiste job (déjà pourvu d'un ID par l'appelant) et retourne
	// l'enregistrement tel que persisté. job.Content est écrit comme
	// FileOriginal ; Get ne le recharge jamais (voir ReadFile).
	Create(ctx context.Context, job Job) (Job, error)
	// Get retourne le job id, s'il existe. ok=false (err=nil) signifie
	// "non trouvé" ; err non-nil signifie un échec de la couche de
	// persistance elle-même.
	Get(ctx context.Context, id string) (job Job, ok bool, err error)
	// Update réécrit l'état d'un job déjà créé (statut, type de document,
	// résultat, erreur, FinishedAt...) — jamais les tags ni le commentaire
	// (SetTags/SetComment), ni la miniature ni l'avancement. Une implémentation est libre
	// de ne mettre à jour que les champs qui changent réellement après
	// création (ex. ne pas retransmettre Content à chaque appel) : Update
	// reçoit l'état complet souhaité, pas un diff.
	Update(ctx context.Context, job Job) error
	// List retourne les jobs correspondant à q, triés du plus récent au
	// plus ancien (CreatedAt décroissant) — la bibliothèque de documents,
	// jalon 17.
	List(ctx context.Context, q ListQuery) ([]Job, error)
	// Count : le nombre de jobs correspondant à q (Limit et SummaryOnly
	// ignorés) — le tableau de bord veut un total, sans charger les jobs
	// eux-mêmes. Mêmes filtres que List, exactement.
	Count(ctx context.Context, q ListQuery) (int, error)
	// Delete supprime définitivement le job id — jalon 18. Une erreur
	// est retournée si id n'existe pas (jamais un succès silencieux sur
	// rien à supprimer).
	Delete(ctx context.Context, id string) error
	// SetThumbnail enregistre la miniature (PNG) de la première page du
	// job id — jalon 22. Écriture ciblée, distincte d'Update : Update
	// reçoit un Job complet, qui peut venir d'une liste SummaryOnly sans
	// miniature. Erreur si id n'existe pas.
	SetThumbnail(ctx context.Context, id string, png []byte) error
	// SetProgress enregistre l'avancement du traitement en cours du job
	// id (texte déjà lu, étape, compteurs) — jalon 23. nil l'efface.
	// Écriture ciblée, comme SetThumbnail : Update ne touche jamais à
	// l'avancement, pour qu'un Job en mémoire (qui ne le porte pas) ne
	// l'efface pas en terminant. Erreur si id n'existe pas.
	SetProgress(ctx context.Context, id string, progress *pipeline.Progress) error
	// SetTags et SetComment remplacent les tags / le commentaire du job
	// id — écritures ciblées, comme SetThumbnail : relire puis réécrire
	// tout le job via Update pouvait annuler une fin de traitement
	// écrite dans la même fenêtre (constat du jalon 39). Erreur si id
	// n'existe pas.
	SetTags(ctx context.Context, id string, tags []string) error
	SetComment(ctx context.Context, id, comment string) error

	// WriteFile enregistre (ou remplace) le fichier name du job id —
	// jalon 25 : les fichiers vivent à part des métadonnées (GridFS côté
	// MongoStore), sans limite de 16 Mo ni rechargement à chaque lecture
	// du job. Erreur si id n'existe pas.
	WriteFile(ctx context.Context, id string, name FileName, data []byte) error
	// ReadFile lit le fichier name du job id ; ok=false (err=nil) s'il
	// n'existe pas.
	ReadFile(ctx context.Context, id string, name FileName) (data []byte, ok bool, err error)
}

// FileName désigne un des fichiers rattachés à un job.
type FileName string

const (
	// FileOriginal est le fichier tel que déposé — écrit par Create à
	// partir de Job.Content.
	FileOriginal FileName = "original"
	// FileRendition est la version PDF d'un fichier non-PDF (aperçu,
	// miniature, entrée du pipeline).
	FileRendition FileName = "rendition.pdf"
	// FilePreview est l'aperçu natif éventuel (feuilles de calcul en
	// HTML, image HEIC/TIFF en JPEG).
	FilePreview FileName = "preview"
)
