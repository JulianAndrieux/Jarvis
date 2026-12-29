package templates

import (
	"fmt"
	"strings"

	"github.com/JulianAndrieux/Jarvis/internal/mail"
)

// Emails (jalon 39) : vues préparées par cmd/jarvisapp.

// MailRow : un email dans la liste.
type MailRow struct {
	ID          string
	From        string
	Subject     string
	Summary     string
	Date        string
	Category    mail.Category
	Unread      bool
	Attachments int
	TriageError bool
	// Reply : une réponse est attendue ; Question : ce qui est demandé.
	Reply    bool
	Question string
	Archived bool
	// ToPay : quelque chose à payer, pas encore payé ; Amount : « 120,00
	// EUR » ; Due : l'échéance en JJ/MM ; PayReview : à vérifier.
	ToPay     bool
	Amount    string
	Due       string
	PayReview bool
}

// PaymentView : ce qu'il faut pour payer, sur la fiche d'un email. Les
// valeurs viennent d'un email : affichées en texte, le lien jamais
// cliquable.
type PaymentView struct {
	ToPay       bool
	AutoDebit   bool
	Payee       string
	Amount      string // « 120,00 EUR »
	DueDate     string // JJ/MM/AAAA
	Reference   string
	IBAN        string // groupé par 4
	IBANValid   bool
	BIC         string
	Method      string
	Link        string
	Evidence    string
	Confidence  float64
	NeedsReview bool
	Checks      []string
	Sources     []string
	Paid        bool
	PaidAt      string // JJ/MM/AAAA
	Error       string
	Model       string
}

// GroupIBAN : l'IBAN par groupes de 4, comme sur un RIB.
func GroupIBAN(iban string) string {
	var parts []string
	for len(iban) > 4 {
		parts = append(parts, iban[:4])
		iban = iban[4:]
	}
	if iban != "" {
		parts = append(parts, iban)
	}
	return strings.Join(parts, " ")
}

// paymentMethodLabel : le moyen de paiement, lisible.
func paymentMethodLabel(m string) string {
	switch m {
	case "virement":
		return "Virement"
	case "prelevement":
		return "Prélèvement"
	case "carte":
		return "Carte bancaire"
	case "lien":
		return "Paiement en ligne"
	case "cheque":
		return "Chèque"
	case "autre":
		return "Autre"
	}
	return m
}

// MailFilter : un filtre par catégorie.
type MailFilter struct {
	Label  string
	Href   string
	Active bool
}

// MailListView : la boîte de réception.
type MailListView struct {
	Status  mail.Status
	Rows    []MailRow
	Search  string
	Filters []MailFilter
	// Category : le filtre choisi ("" : la vue par défaut), gardé par la
	// recherche.
	Category string
	// ReplyView : seulement les emails à répondre ; Hidden : les autres,
	// triés et masqués ; Pending : ceux que le modèle n'a pas encore
	// analysés (masqués aussi).
	ReplyView bool
	Hidden    int
	Pending   int
	// NoReplyCount : les emails triés sans réponse attendue, archivables
	// d'un clic ; Back : l'adresse de la liste, pour y revenir sans HTMX.
	NoReplyCount int
	Back         string
}

// archiveNoReplyLabel : le libellé du bouton d'archivage groupé.
func archiveNoReplyLabel(n int) string {
	if n == 1 {
		return "🗄 Archiver l'email sans réponse attendue"
	}
	return fmt.Sprintf("🗄 Archiver les %d emails sans réponse attendue", n)
}

// hiddenLine : ce que la vue « à répondre » masque.
func hiddenLine(v MailListView) string {
	var parts []string
	if v.Hidden > 0 {
		parts = append(parts, plural(v.Hidden, "email masqué", "emails masqués")+" : pas de réponse attendue")
	}
	if v.Pending > 0 {
		parts = append(parts, plural(v.Pending, "email", "emails")+" en cours d'analyse par le modèle local")
	}
	return strings.Join(parts, " · ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// MailAttachmentView : une pièce jointe.
type MailAttachmentView struct {
	Index    int
	Filename string
	Size     string
	Stored   bool
	DocID    string
	DocName  string
}

// MailView : un email ouvert.
type MailView struct {
	Mail mail.Mail
	To   string
	Cc   string
	Date string
	// TaskInput : la tâche proposée (l'action suggérée, sinon l'objet).
	TaskInput string
	// Payment : le bloc de paiement (nil : rien à payer).
	Payment     *PaymentView
	Attachments []MailAttachmentView
	Tasks       []TaskGroupView
	Notes       []NoteCard
	// CanDraft : « Préparer une réponse » est offert (assistant et dépôt
	// de brouillons disponibles, expéditeur qui n'est pas automatique).
	CanDraft bool
	// Drafts : les brouillons de réponse, du plus récent au plus ancien.
	Drafts []MailDraftView
}

// MailDraftView : un brouillon de réponse gardé dans Jarvis.
type MailDraftView struct {
	Date        string
	To          string
	Subject     string
	Text        string
	Instruction string
	Mailbox     string
	InMailbox   bool
	Error       string
	ByAssistant bool
}

// MailSettingsView : la configuration de la boîte.
type MailSettingsView struct {
	Host       string
	User       string
	Configured bool
	Error      string
	// Calendar : lien vers les réglages de l'agenda (agenda activé et
	// portée du propriétaire).
	Calendar bool
}

func categoryChip(c mail.Category) string { return "chip chip-cat-" + string(c) }

func mailStatusLine(st mail.Status) string {
	if st.Running {
		return "relève en cours…"
	}
	if st.LastSync.IsZero() {
		return "pas encore relevée"
	}
	line := "relevée à " + st.LastSync.Local().Format("15:04")
	if st.LastNew > 0 {
		line += fmt.Sprintf(" (%d nouveaux)", st.LastNew)
	}
	return line
}

// SizeLabel : une taille lisible (octets, Ko, Mo).
func SizeLabel(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f Mo", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d Ko", n>>10)
	}
	return fmt.Sprintf("%d octets", n)
}
