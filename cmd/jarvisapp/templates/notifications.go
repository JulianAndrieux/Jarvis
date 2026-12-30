package templates

// NotificationsView : la page des notifications.
type NotificationsView struct {
	Items      []NotifItem
	Categories []NotifCategory
}

// NotifItem : une notification affichée.
type NotifItem struct {
	Icon   string
	Title  string
	Body   string
	Link   string // chemin local, ou vide
	At     string
	Unread bool
}

// NotifCategory : une catégorie réglable.
type NotifCategory struct {
	ID      string
	Label   string
	Icon    string
	Enabled bool
}
