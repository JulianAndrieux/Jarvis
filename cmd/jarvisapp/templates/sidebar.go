package templates

// SideItem : un traitement en cours ou une erreur, dans la barre latérale.
type SideItem struct {
	Href   string
	Icon   string
	Title  string
	Detail string
	// Full : le texte complet (erreur), affiché au survol.
	Full string
}

// SidebarView : la barre latérale de l'application (jalon 34).
type SidebarView struct {
	// Unread : notifications non lues ; Notifs : les dernières d'entre
	// elles (3 au plus).
	Unread int
	Notifs []SideItem
	// Briefs : consignes planifiées de l'assistant exécutées aujourd'hui,
	// dont la conversation n'a pas encore été ouverte.
	Briefs []SideItem
	// Calendar : événements de l'agenda restants aujourd'hui et demain ;
	// CalendarOn : un agenda est visible (sinon, pas de bloc).
	Calendar   []SideItem
	CalendarOn bool
	Week       []TaskView // tâches en retard ou à échéance dans les 7 jours
	WeekMore   int        // tâches de la semaine non affichées
	Mails      []SideItem // emails « à traiter » de la semaine sans tâche
	// Payments : emails à payer, en retard, sans échéance ou à échéance
	// sous 14 jours ; PaymentsMore : ceux non affichés.
	Payments     []SideItem
	PaymentsMore int
	// Markets : marchés suivis dont le prix a bougé au-delà du seuil en
	// 24 h (jalon 53).
	Markets []SideItem
	Running []SideItem
	Errors  []SideItem
	// Pending : nombre de modifications en attente de commit (jalon 48). Un
	// compteur permanent, parce qu'un changeset oublié est invisible de
	// tous — y compris de son auteur.
	Pending int
	// ToValidate : actions de l'assistant en attente de ma validation
	// (comptées à part : elles ne sont ni en conflit ni oubliées).
	ToValidate int
	// AutoCommit : commit automatique actif — ce qui reste en attente est
	// en conflit, pas privé.
	AutoCommit bool
	// Envs : mes environnements, pour le sélecteur (jalon 51). Il n'apparaît
	// qu'au-delà d'un seul : choisir entre une possibilité n'est pas un
	// choix. Le changement passe par la session, jamais par l'URL.
	Envs       []EnvOption
	CurrentEnv string
	// ClaudePause : fin de la limite d'usage de Claude en cours, « 18:40 »
	// ("" : Claude disponible).
	ClaudePause string
}

// EnvOption : un environnement proposé dans le sélecteur.
type EnvOption struct {
	ID   string
	Name string
}
