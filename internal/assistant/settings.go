package assistant

import (
	"context"
	"errors"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Mode : ce que deviennent les modifications que l'assistant fait par ses
// outils.
type Mode string

const (
	// ModeImmediate : elles suivent le chemin des modifications de
	// l'utilisateur (appliquées aussitôt avec le commit automatique). Le
	// défaut.
	ModeImmediate Mode = "immediate"
	// ModeValidate : elles restent dans le changeset de l'utilisateur
	// jusqu'à ce qu'il les valide, même avec le commit automatique.
	ModeValidate Mode = "validate"
)

// Valid : un mode connu.
func (m Mode) Valid() bool { return m == ModeImmediate || m == ModeValidate }

// Settings : les réglages de l'assistant d'un user dans un environnement.
// Une préférence privée : hors changeset et hors journal, comme les
// consignes planifiées.
type Settings struct {
	// Env et User : renseignés par le store, jamais par l'appelant.
	Env  tenancy.EnvID  `bson:"env_id"`
	User tenancy.UserID `bson:"user_id"`
	Mode Mode           `bson:"mode"`
	// Model : le modèle choisi (ModelClaude…) ; vide : celui par défaut.
	Model     string    `bson:"model"`
	UpdatedAt time.Time `bson:"updated_at"`
}

// SettingsStore persiste les réglages, un par (environnement, user).
type SettingsStore interface {
	// For rend la même persistance vue depuis une portée. Sans
	// environnement, chaque méthode refuse (tenancy.ErrNoEnv).
	For(scope tenancy.Scope) SettingsStore
	// Get : ok=false si le user n'a encore rien réglé.
	Get(ctx context.Context) (Settings, bool, error)
	// Set remplace le réglage du user.
	Set(ctx context.Context, s Settings) error
}

// ErrValidationUnavailable : le mode validation demande un changeset
// (--changeset-collection).
var ErrValidationUnavailable = errors.New("assistant: validation impossible sans changeset")

// ValidationNotice : ajouté par le code aux consignes en mode validation —
// pas dans DefaultInstructions, que l'utilisateur peut modifier.
const ValidationNotice = `Mode validation : les modifications que tu fais par les outils ne sont pas appliquées ; elles attendent la validation de l'utilisateur. Quand un outil répond pending_validation, dis que l'action est « en attente de ta validation », jamais qu'elle est faite. draft_email_reply (un brouillon déposé dans la boîte, jamais envoyé), create_file (un fichier ajouté à Documents) et create_folder (un dossier créé dans Documents), eux, s'appliquent tout de suite (applied_now). archive_email et mark_email_paid attendent la validation, comme les autres.`

// DeleteNotice : ajouté par le code aux consignes dès que les outils des
// documents sont offerts, quel que soit le mode.
const DeleteNotice = `Suppression des doublons : delete_duplicate_document attend toujours la validation de l'utilisateur, même hors mode validation (pending_validation). Dis que la suppression est « en attente de ta validation » (onglet Changements, ou sous ma réponse), jamais qu'elle est faite.`
