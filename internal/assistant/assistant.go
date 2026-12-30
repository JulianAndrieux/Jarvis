// Package assistant : l'assistant de Jarvis (jalon 55) — une conversation
// où Claude cherche dans les documents, les emails, les notes et les
// tâches de l'utilisateur, et agit par les fonctions de Jarvis (créer une
// tâche, une note, taguer un document, archiver un email…).
//
// Exception explicite à « aucune donnée ne sort de la machine », décidée
// par l'utilisateur (cf. CLAUDE.md, exception 9) : ce que l'assistant lit
// pour répondre part à l'API d'Anthropic — sauf si l'utilisateur choisit un
// modèle local (ModelOption, internal/assistantlocal) : alors rien ne sort.
//
// Le paquet ne connaît ni HTTP ni le CLI de Claude : il reçoit un Runner
// (le modèle) et lui offre des outils (internal/mcp) qui agissent avec la
// portée de celui qui pose la question.
package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Role : l'auteur d'un message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Step : une chose que l'assistant a faite pendant une réponse (un outil
// appelé). Action : il a modifié quelque chose ; Link : où le voir.
type Step struct {
	Tool    string    `bson:"tool"`
	Summary string    `bson:"summary"`
	Link    string    `bson:"link"`
	Action  bool      `bson:"action"`
	Failed  bool      `bson:"failed"`
	Error   string    `bson:"error"`
	At      time.Time `bson:"at"`
	// Pending : l'action attend la validation de l'utilisateur (mode
	// validation) — elle n'est pas encore appliquée.
	Pending bool `bson:"pending"`
	// Web : une recherche ou une page lue sur le web (WebSearch, WebFetch
	// de Claude Code) — montrée en évidence dans le fil.
	Web bool `bson:"web,omitempty"`
	// Download : l'adresse de téléchargement d'un fichier créé par
	// l'assistant (create_file) — un bouton sous la réponse.
	Download string `bson:"download,omitempty"`
}

// Message : un tour de la conversation.
type Message struct {
	Role Role   `bson:"role"`
	Text string `bson:"text"`
	// Steps : ce que l'assistant a fait pour cette réponse.
	Steps []Step `bson:"steps"`
	// Error : la réponse n'a pas abouti (Text est alors vide).
	Error string `bson:"error"`
	// Limited : l'échec vient de la limite d'usage de Claude (Error est
	// alors le message lisible, avec l'heure de reprise).
	Limited bool      `bson:"limited,omitempty"`
	At      time.Time `bson:"at"`
	// Provenance de la réponse : consignes données au modèle, coût et
	// nombre de tours rapportés par le CLI.
	System  string  `bson:"system"`
	CostUSD float64 `bson:"cost_usd"`
	Turns   int     `bson:"turns"`
	// ReplyID : l'identifiant d'une réponse de l'assistant. Les
	// modifications qu'elle a produites le portent
	// (changes.Op.Ref = "<conversation>/<ReplyID>") ; vide pour une
	// question, ou une réponse d'avant ce réglage.
	ReplyID string `bson:"reply_id"`
	// Model : le libellé du modèle qui a répondu (vide : une question, ou
	// une réponse d'avant le choix du modèle — Claude).
	Model string `bson:"model"`
	// Attachments : les fichiers joints à une question (importés dans
	// Documents) ; Auto : question écrite par Jarvis (relance automatique
	// quand un document joint a fini son traitement).
	Attachments []Attachment `bson:"attachments"`
	Auto        bool         `bson:"auto"`
	// Web : sur une question, l'utilisateur a autorisé le web pour elle ;
	// sur une réponse, le web a été offert au modèle.
	Web bool `bson:"web,omitempty"`
}

// Attachment : un fichier déposé dans la conversation — un document de
// Jarvis, que l'assistant lit avec read_document.
type Attachment struct {
	DocID    string `bson:"doc_id"`
	Filename string `bson:"filename"`
	Format   string `bson:"format"`
	// Status : le statut du document au moment de la question.
	Status string `bson:"status"`
	// Duplicate : le fichier était déjà dans Documents, pas réimporté.
	Duplicate bool `bson:"duplicate"`
}

// MaxAttachments : fichiers joints au plus par question.
const MaxAttachments = 5

// Conversation : un fil avec l'assistant, privé à son auteur.
type Conversation struct {
	ID string `bson:"_id"`
	// Env et User : renseignés par le Store, jamais par l'appelant.
	Env   tenancy.EnvID  `bson:"env_id"`
	User  tenancy.UserID `bson:"user_id"`
	Title string         `bson:"title"`
	// ScheduleID : la consigne planifiée dont c'est la conversation (vide :
	// une conversation ordinaire).
	ScheduleID string `bson:"schedule_id"`
	// ProjectID : le projet de la conversation (vide : aucun). Ses
	// consignes s'ajoutent à celles de l'assistant, et ses outils de
	// recherche sont limités au projet par défaut.
	ProjectID string `bson:"project_id"`
	// Model : l'option de modèle fixée à l'ouverture (ModelOption.ID) ;
	// vide : le réglage du user, relu à chaque réponse.
	Model    string    `bson:"model"`
	Messages []Message `bson:"messages"`
	// Running : une réponse est en préparation depuis RunStartedAt ; Live :
	// ses étapes au fil de l'eau (vidées quand la réponse est enregistrée).
	Running      bool      `bson:"running"`
	RunStartedAt time.Time `bson:"run_started_at"`
	Live         []Step    `bson:"live"`
	CreatedAt    time.Time `bson:"created_at"`
	UpdatedAt    time.Time `bson:"updated_at"`
}

// Active : une réponse est réellement en préparation. Au-delà de limit,
// le processus qui la préparait a disparu (redémarrage) : la conversation
// n'est plus tenue pour occupée — aucune passe de reprise au démarrage
// n'est nécessaire.
func (c Conversation) Active(now time.Time, limit time.Duration) bool {
	return c.Running && now.Sub(c.RunStartedAt) < limit
}

var (
	// ErrNotFound : conversation inconnue (ou celle d'un autre).
	ErrNotFound = errors.New("assistant: conversation introuvable")
	// ErrBusy : une réponse est déjà en préparation dans cette conversation.
	ErrBusy = errors.New("assistant: une réponse est déjà en préparation")
)

// MaxList : conversations ramenées par List.
const MaxList = 100

// Store persiste les conversations (MongoStore en production, FakeStore en
// test). Une conversation appartient à un user dans un environnement :
// celle d'un autre est introuvable.
type Store interface {
	// For rend la même persistance vue depuis une portée. Sans
	// environnement, chaque méthode refuse (tenancy.ErrNoEnv).
	For(scope tenancy.Scope) Store
	Create(ctx context.Context, c Conversation) error
	Get(ctx context.Context, id string) (Conversation, bool, error)
	// List : la plus récemment modifiée d'abord, sans les messages.
	List(ctx context.Context) ([]Conversation, error)
	// Begin ajoute le message de l'utilisateur et marque la conversation
	// occupée, d'un seul geste : refusé (ErrBusy) si une réponse est en
	// préparation depuis staleBefore ou après.
	Begin(ctx context.Context, id string, user Message, staleBefore time.Time) error
	// Append ajoute un message sans toucher à l'état occupé (un créneau
	// planifié sauté, par exemple).
	Append(ctx context.Context, id string, msg Message) error
	// AddStep ajoute une étape à la réponse en préparation.
	AddStep(ctx context.Context, id string, step Step) error
	// Finish enregistre la réponse et libère la conversation.
	Finish(ctx context.Context, id string, reply Message) error
	Delete(ctx context.Context, id string) error
}
