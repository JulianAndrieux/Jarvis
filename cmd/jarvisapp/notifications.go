package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Notifications (ticket « Notifications : prévenir quand un long travail
// est fini ») : la page sonde GET /events/since toutes les 15 s — pas de
// WebSocket, pas de service de push, rien ne sort de la machine — et
// affiche une notification du navigateur si l'utilisateur l'a autorisée.

func (s *Server) notificationRoutes(r chi.Router) {
	r.Get("/events/since", s.handleEventsSince)
	r.Get("/notifications", s.handleNotifications)
	r.Post("/notifications/seen", s.handleNotificationsSeen)
	r.Post("/notifications/settings", s.handleNotificationSettings)
}

func (s *Server) notifyEnabled(w http.ResponseWriter, r *http.Request) bool {
	if s.Notify == nil {
		http.NotFound(w, r)
		return false
	}
	return true
}

type eventJSON struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
	Link     string `json:"link,omitempty"`
	At       string `json:"at"`
}

type feedResponse struct {
	Now    string      `json:"now"`
	Events []eventJSON `json:"events"`
	Unread int         `json:"unread"`
}

// handleEventsSince : les événements du user depuis t (RFC 3339) ; sans t,
// aucun événement — seulement l'heure du serveur, pour initialiser le
// curseur du script.
func (s *Server) handleEventsSince(w http.ResponseWriter, r *http.Request) {
	if !s.notifyEnabled(w, r) {
		return
	}
	var since time.Time
	if raw := r.URL.Query().Get("t"); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			http.Error(w, "t : date RFC 3339 attendue", http.StatusBadRequest)
			return
		}
		since = t
	}
	feed, err := s.Notify.Feed(r.Context(), since)
	if err != nil {
		serverError(w, err)
		return
	}
	out := feedResponse{Now: feed.Now.UTC().Format(time.RFC3339Nano), Events: []eventJSON{}, Unread: feed.Unread}
	for _, e := range feed.Events {
		out.Events = append(out.Events, eventJSON{ID: e.ID, Kind: string(e.Kind), Category: string(e.Kind.Category()),
			Title: e.Title, Body: e.Body, Link: e.Link, At: e.At.UTC().Format(time.RFC3339Nano)})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

// handleNotifications : les dernières notifications et les réglages ;
// ouvrir la page marque tout comme lu.
func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	if !s.notifyEnabled(w, r) {
		return
	}
	ctx := r.Context()
	evs, err := s.Notify.Recent(ctx, 50)
	if err != nil {
		serverError(w, err)
		return
	}
	st, err := s.Notify.Settings(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	v := templates.NotificationsView{}
	for _, c := range notify.Categories() {
		v.Categories = append(v.Categories, templates.NotifCategory{ID: string(c), Label: c.Label(), Icon: c.Icon(), Enabled: st.Enabled(c)})
	}
	for _, e := range evs {
		v.Items = append(v.Items, templates.NotifItem{Icon: e.Kind.Category().Icon(), Title: e.Title, Body: e.Body,
			Link: e.Link, At: e.At.Local().Format("02/01 15:04"), Unread: e.At.After(st.SeenAt)})
	}
	if err := s.Notify.MarkSeen(ctx); err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	renderPage(w, r, http.StatusOK, templates.NotificationsPage(v), "notifications")
}

func (s *Server) handleNotificationsSeen(w http.ResponseWriter, r *http.Request) {
	if !s.notifyEnabled(w, r) {
		return
	}
	if err := s.Notify.MarkSeen(r.Context()); err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("HX-Trigger", "notifications-seen")
	w.WriteHeader(http.StatusNoContent)
}

// handleNotificationSettings : les catégories cochées sont actives, les
// autres désactivées.
func (s *Server) handleNotificationSettings(w http.ResponseWriter, r *http.Request) {
	if !s.notifyEnabled(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	on := map[string]bool{}
	for _, c := range r.Form["enabled"] {
		on[c] = true
	}
	for _, c := range notify.Categories() {
		if err := s.Notify.SetEnabled(r.Context(), c, on[string(c)]); err != nil {
			serverError(w, err)
			return
		}
	}
	http.Redirect(w, r, "/notifications", http.StatusSeeOther)
}

// sidebarNotifications : le nombre de nouveautés et les 3 dernières non
// lues ; rien si la lecture échoue (comme les autres blocs).
func (s *Server) sidebarNotifications(r *http.Request) (int, []templates.SideItem) {
	if s.Notify == nil {
		return 0, nil
	}
	ctx := r.Context()
	n, err := s.Notify.Unread(ctx)
	if err != nil || n == 0 {
		return 0, nil
	}
	st, err := s.Notify.Settings(ctx)
	if err != nil {
		return n, nil
	}
	evs, err := s.Notify.Recent(ctx, 3)
	if err != nil {
		return n, nil
	}
	var out []templates.SideItem
	for _, e := range evs {
		if !e.At.After(st.SeenAt) {
			continue
		}
		href := e.Link
		if href == "" {
			href = "/notifications"
		}
		out = append(out, templates.SideItem{Href: href, Icon: e.Kind.Category().Icon(), Title: e.Title,
			Detail: e.At.Local().Format("15:04"), Full: e.Body})
	}
	return n, out
}

// --- Ponts : des crochets des services vers les notifications ---

func publishCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// errLine : la première ligne d'une erreur (le corps est borné par
// notify.Service).
func errLine(s string) string { return firstLine(s, notify.MaxBody) }

// documentNotifier prévient le user qui a demandé un traitement.
func documentNotifier(n *notify.Service) func(context.Context, webapp.Job, tenancy.UserID) {
	return func(_ context.Context, job webapp.Job, user tenancy.UserID) {
		e := notify.Event{User: user, Link: "/documents/" + job.ID}
		if job.Status == webapp.StatusFailed {
			e.Kind, e.Title, e.Body = notify.KindDocumentFailed, "Échec du traitement", job.Filename+" — "+errLine(job.Err)
		} else {
			e.Kind, e.Title = notify.KindDocumentDone, "Document traité"
			e.Body = job.Filename + " — aucun type reconnu"
			if job.DocType != "" {
				e.Body = job.Filename + " — " + job.DocType
			}
		}
		ctx, cancel := publishCtx()
		defer cancel()
		n.Publish(ctx, job.Env, e)
	}
}

// assistantNotifier : une réponse de l'assistant est prête.
func assistantNotifier(n *notify.Service) func(tenancy.Scope, string, assistant.Message) {
	return func(sc tenancy.Scope, convID string, msg assistant.Message) {
		e := notify.Event{User: sc.User, Kind: notify.KindAssistantReply, Link: "/assistant/" + convID,
			Title: "Réponse de l'assistant prête", Body: msg.Text}
		if msg.Error != "" {
			e.Title, e.Body = "L'assistant n'a pas pu répondre", errLine(msg.Error)
		}
		ctx, cancel := publishCtx()
		defer cancel()
		n.Publish(ctx, sc.Env, e)
	}
}

// scheduleNotifier : un résumé planifié a abouti ou échoué.
func scheduleNotifier(n *notify.Service) func(tenancy.Scope, assistant.Schedule, string, assistant.ScheduleRun) {
	return func(sc tenancy.Scope, sch assistant.Schedule, convID string, run assistant.ScheduleRun) {
		e := notify.Event{User: sc.User, Kind: notify.KindScheduleReady, Link: "/assistant/" + convID,
			Title: sch.Title, Body: "Résumé planifié prêt"}
		if run.Status == assistant.RunError {
			e.Kind, e.Body = notify.KindScheduleFailed, "Échec : "+errLine(run.Error)
		}
		ctx, cancel := publishCtx()
		defer cancel()
		n.Publish(ctx, sc.Env, e)
	}
}

// ticketNotifier : les tickets sont globaux et réservés au propriétaire —
// leurs événements vivent dans l'environnement local, visibles de lui seul.
func ticketNotifier(n *notify.Service) func(tickets.Ticket) {
	return func(t tickets.Ticket) {
		e := notify.Event{OwnerOnly: true, Link: "/tickets/" + t.ID, Title: t.Title}
		switch t.Status {
		case tickets.Deployed:
			e.Kind, e.Body = notify.KindTicketDeployed, "Ticket déployé"
		case tickets.Failed:
			e.Kind, e.Body = notify.KindTicketFailed, "Ticket en échec"
		default:
			e.Kind, e.Body = notify.KindTicketWaiting, "En attente de ta validation : "+t.Status.Label()
		}
		ctx, cancel := publishCtx()
		defer cancel()
		n.Publish(ctx, tenancy.Local, e)
	}
}
