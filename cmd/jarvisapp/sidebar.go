package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Barre latérale de l'application (jalon 34) : tâches de la semaine,
// emails à traiter (jalon 39), traitements en cours, erreurs à suivre. Chargée à part par chaque page
// de l'application et rafraîchie toute seule.

// sidebarMax : éléments affichés par bloc (au-delà : « + N »).
const sidebarMax = 8

// weekDays : horizon du bloc « Cette semaine ».
const weekDays = 7

func (s *Server) handleSidebar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	var tasks []notes.Task
	if s.Notes != nil {
		now = s.Notes.Clock()
		tasks, _ = s.Notes.DB(ctx).ListTasks(ctx, notes.TaskQuery{})
	}
	var active, failed []webapp.Job
	for _, st := range []webapp.Status{webapp.StatusRunning, webapp.StatusPending} {
		jobs, _ := s.Jobs.List(ctx, webapp.ListQuery{Status: st, SummaryOnly: true})
		active = append(active, jobs...)
	}
	failed, _ = s.Jobs.List(ctx, webapp.ListQuery{Status: webapp.StatusFailed, SummaryOnly: true, Limit: 50})
	var tks []tickets.Ticket
	if s.Tickets != nil {
		tks, _ = s.Tickets.Store.List(ctx, "")
	}
	var mails, toPay []mail.Mail
	if s.Mail != nil {
		mails, _ = s.Mail.DB(ctx).List(ctx, mail.Query{Category: mail.Action, Limit: 50})
		toPay, _ = s.Mail.DB(ctx).List(ctx, mail.Query{ToPay: true, Limit: 50})
	}
	// Une source illisible laisse son bloc vide plutôt que de casser la
	// barre (affichée sur toutes les pages).
	v := buildSidebar(now, tasks, active, failed, tks, mails)
	var syncSt *dbsync.Status
	var bkSt *backup.Status
	if s.DBSync != nil {
		st := s.DBSync.Status()
		syncSt = &st
	}
	if s.Backups != nil {
		st := s.Backups.Status()
		bkSt = &st
	}
	v.Errors = append(infraErrors(time.Now(), syncSt, bkSt), v.Errors...)
	if len(v.Errors) > sidebarMax {
		v.Errors = v.Errors[:sidebarMax]
	}
	v.Payments, v.PaymentsMore = buildPayments(now, toPay)
	v.Briefs = s.sidebarBriefs(r)
	v.Calendar, v.CalendarOn = s.sidebarCalendar(r, now)
	v.Markets = s.sidebarMarkets(r)
	v.Pending, v.ToValidate = s.pendingCount(r)
	v.AutoCommit = s.AutoCommit
	v.Envs, v.CurrentEnv = s.envOptions(r)
	v.ClaudePause = s.claudePause()
	v.Unread, v.Notifs = s.sidebarNotifications(r)
	w.Header().Set("Cache-Control", "no-store")
	renderPage(w, r, http.StatusOK, templates.Sidebar(v), "sidebar")
}

// handleSidebarToggle coche une tâche depuis la barre, et la renvoie à
// jour.
func (s *Server) handleSidebarToggle(w http.ResponseWriter, r *http.Request) {
	if !s.notesEnabled(w) {
		return
	}
	if _, err := s.Notes.ToggleTask(r.Context(), chi.URLParam(r, "id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	s.handleSidebar(w, r)
}

// buildSidebar choisit ce que la barre affiche.
func buildSidebar(now time.Time, tasks []notes.Task, active, failed []webapp.Job, tks []tickets.Ticket, mails []mail.Mail) templates.SidebarView {
	var v templates.SidebarView

	// Emails à traiter de la semaine, sauf ceux déjà devenus une tâche.
	handled := map[string]bool{}
	for _, t := range tasks {
		if t.MailID != "" {
			handled[t.MailID] = true
		}
	}
	for _, m := range mails {
		if m.Archived || m.Triage.Category != mail.Action || handled[m.ID] || m.Date.Before(now.AddDate(0, 0, -weekDays)) || len(v.Mails) == sidebarMax {
			continue
		}
		from := m.From.Name
		if from == "" {
			from = m.From.Email
		}
		v.Mails = append(v.Mails, templates.SideItem{Href: "/emails/" + m.ID, Icon: "📧", Title: m.Subject, Detail: from, Full: m.Triage.Summary})
	}

	horizon := notes.DateOf(now.AddDate(0, 0, weekDays))
	var week []notes.Task
	for _, t := range tasks {
		if !t.Done && t.Due != "" && t.Due <= horizon {
			week = append(week, t)
		}
	}
	for _, g := range notes.GroupTasks(week, now) {
		for _, t := range g.Tasks {
			if len(v.Week) == sidebarMax {
				v.WeekMore++
				continue
			}
			v.Week = append(v.Week, templates.TaskView{
				ID: t.ID, Title: t.Title, Due: t.Due, Priority: t.Priority, NoteID: t.NoteID,
				DueLabel: notes.DueLabel(t.Due, now), Overdue: g.Bucket == notes.Overdue,
			})
		}
	}

	for _, j := range active {
		detail := "Traitement en cours"
		if j.Status == webapp.StatusPending {
			detail = "En attente"
		}
		v.Running = append(v.Running, templates.SideItem{Href: "/documents/" + j.ID, Icon: "📄", Title: j.Filename, Detail: detail})
	}
	for _, t := range tks {
		item := templates.SideItem{Href: "/tickets/" + t.ID, Icon: "🎫", Title: t.Title}
		switch t.Status {
		case tickets.Analyzing, tickets.Developing, tickets.Deploying:
			item.Detail = t.Status.Label()
			v.Running = append(v.Running, item)
		case tickets.Paused:
			// Limite d'usage de Claude : il reprendra seul, pas une erreur.
			item.Detail = "En pause — reprise vers " + usagelimit.Clock(t.ResumeAt)
			v.Running = append(v.Running, item)
		case tickets.Queued:
			item.Detail = t.Status.Label()
			v.Running = append(v.Running, item)
		case tickets.PlanReady, tickets.Review:
			item.Detail = "À valider : " + t.Status.Label()
			v.Running = append(v.Running, item)
		case tickets.Failed:
			item.Detail = t.Status.Label()
			v.Errors = append(v.Errors, item)
		}
	}
	for _, j := range failed {
		v.Errors = append(v.Errors, templates.SideItem{Href: "/documents/" + j.ID, Icon: "📄", Title: j.Filename, Detail: firstLine(j.Err, 90), Full: j.Err})
	}
	if len(v.Running) > sidebarMax {
		v.Running = v.Running[:sidebarMax]
	}
	if len(v.Errors) > sidebarMax {
		v.Errors = v.Errors[:sidebarMax]
	}
	return v
}

// claudePause : l'heure de fin de la limite d'usage de Claude en cours ("" :
// pas de pause).
func (s *Server) claudePause() string {
	if until, ok := s.ClaudeLimits.Until(); ok {
		return usagelimit.Clock(until)
	}
	return ""
}

// infraAlertAfter : une erreur de réplication ou de sauvegarde n'est
// signalée qu'au-delà de cette durée (une coupure réseau de quelques
// secondes ne doit pas alerter).
const infraAlertAfter = 15 * time.Minute

// infraErrors : réplication vers Atlas ou sauvegarde du soir en échec
// durable (jalon 57). nil = composant désactivé.
func infraErrors(now time.Time, sync *dbsync.Status, bk *backup.Status) []templates.SideItem {
	var out []templates.SideItem
	if sync != nil && sync.LastError != "" && now.Sub(sync.LastErrorSince) >= infraAlertAfter {
		out = append(out, templates.SideItem{Href: "/admin/architecture", Icon: "🗄", Title: "Réplication vers Atlas",
			Detail: firstLine(sync.LastError, 90), Full: sync.LastError})
	}
	if bk != nil {
		last := bk.LastSuccess
		switch {
		case bk.LastError != "" && (last == nil || bk.LastAttemptAt.After(last.At)) && now.Sub(bk.LastAttemptAt) >= infraAlertAfter:
			out = append(out, templates.SideItem{Href: "/admin/architecture", Icon: "🗄", Title: "Sauvegarde de la base",
				Detail: firstLine(bk.LastError, 90), Full: bk.LastError})
		case last != nil && last.UploadError != "":
			out = append(out, templates.SideItem{Href: "/admin/architecture", Icon: "🗄", Title: "Sauvegarde : envoi vers le cloud",
				Detail: firstLine(last.UploadError, 90), Full: last.UploadError})
		}
	}
	return out
}

// firstLine : la première ligne d'un message d'erreur, bornée.
func firstLine(s string, max int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// envOptions : mes environnements et celui que je regarde, pour le
// sélecteur de la barre latérale. Sans comptes configurés, il n'y en a
// qu'un : pas de sélecteur.
func (s *Server) envOptions(r *http.Request) ([]templates.EnvOption, string) {
	scope := scopeOf(r)
	if s.Accounts == nil || scope.User == "" {
		return nil, string(scope.Env)
	}
	envs, err := s.Accounts.EnvironmentsOf(r.Context(), scope.User)
	if err != nil {
		// Une source illisible laisse le sélecteur vide plutôt que de casser
		// la barre, comme ses autres blocs.
		return nil, string(scope.Env)
	}
	out := make([]templates.EnvOption, 0, len(envs))
	for _, e := range envs {
		name := e.Name
		if name == "" {
			name = string(e.ID)
		}
		out = append(out, templates.EnvOption{ID: string(e.ID), Name: name})
	}
	return out, string(scope.Env)
}
