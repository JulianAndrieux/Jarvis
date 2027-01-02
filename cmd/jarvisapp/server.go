// Package main implémente jarvisapp : l'application web unique qui
// regroupe ce qui était avant deux binaires séparés — cmd/jarvisweb
// (upload/suivi de documents) et cmd/codebrowser (navigateur de classes
// façon Smalltalk / Glamorous Toolkit + page de tests). Une seule page à
// ouvrir en local, une seule nav (Upload · Classes · Tests), un seul
// port. Voir CLAUDE.md, jalon 13.
package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/JulianAndrieux/Jarvis/internal/cameras"
	"github.com/JulianAndrieux/Jarvis/internal/collect"
	"github.com/JulianAndrieux/Jarvis/internal/polymarket"
	"github.com/JulianAndrieux/Jarvis/internal/trading"
	"html"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/codemap"
	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
	"github.com/JulianAndrieux/Jarvis/internal/diagram"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/googleauth"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/netwatch"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/publicurl"
	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
	"github.com/JulianAndrieux/Jarvis/internal/testmap"
	"github.com/JulianAndrieux/Jarvis/internal/testrunner"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
	"github.com/JulianAndrieux/Jarvis/internal/webguard"
)

// Server expose les deux domaines fonctionnels sur un seul routeur :
// upload/suivi de documents (Jobs/Registry, ex-jarvisweb) et navigateur
// de code/tests (ModuleDir + le cache model/categories/results,
// ex-codebrowser). Les deux restent des préoccupations séparées en
// interne (aucune dépendance croisée entre elles) — seule la présentation
// (nav, layout) est commune.
type Server struct {
	// appMap : la carte de l'onglet Carte, gardée tant que le dépôt ne
	// change pas (option features.AppMap).
	appMap appMapCache
	// Network : surveillance de Tailscale (nil = onglet désactivé).
	Network *netwatch.Watcher
	// Cameras : flux des caméras de la maison (nil = onglet désactivé).
	Cameras *cameras.Client
	// Features : options d'activation (nil = toutes éteintes).
	Features *features.Service

	Jobs     *webapp.JobManager
	Registry *doctype.Registry
	// Tickets : outil de tickets et agent d'analyse (jalons 26-27) ; nil
	// désactive l'onglet.
	Tickets *tickets.Manager
	// Agents : les agents du système et leur prompt modifiable (onglet
	// Agents) ; nil désactive l'onglet.
	Agents *agents.Registry
	// Notes : prise de notes et todo (jalon 32) ; nil désactive les onglets.
	Notes *notes.Service
	// Projects : les projets (dossiers, emails, notes et tâches regroupés,
	// consignes de l'assistant) ; nil désactive l'onglet.
	Projects *projects.Service
	// Mail : la boîte de réception relevée et triée (jalon 39) ; nil
	// désactive l'onglet.
	Mail *mail.Service
	// Calendar : les agendas ICS lus en mémoire (ticket « Agenda ») ; nil :
	// pas d'agenda. Visible du seul propriétaire de l'instance.
	Calendar *calendar.Service
	// Assistant : la conversation avec Claude, qui cherche et agit dans les
	// données de Jarvis (jalon 55) ; nil désactive l'onglet.
	Assistant *assistant.Service
	// ClaudeLimits : la pause en cours de Claude (limite d'usage), partagée
	// avec les tickets et l'assistant ; nil : jamais en pause.
	ClaudeLimits *usagelimit.Tracker
	// Schedules : les consignes planifiées de l'assistant (résumé du
	// matin…) ; nil masque la section « Planifiées ».
	Schedules *assistant.Scheduler
	// Notify : notifications de fin de long travail (réponse de
	// l'assistant, document traité, ticket, résumé planifié), sondées par la
	// page ; nil désactive les routes et le badge.
	Notify *notify.Service
	// Market et Trading : marchés Polymarket en lecture seule et liste de
	// suivi (jalon 53) ; l'un ou l'autre nil désactive l'onglet Marchés.
	Market  polymarket.Client
	Trading trading.Store
	// Collect et Collector : prix à la minute et actualités des marchés
	// (jalon 54) ; nil, la fiche d'un marché n'affiche pas d'actualités.
	Collect   collect.Store
	Collector *collect.Collector
	// Accounts : comptes, environnements et sessions (jalon 45). nil
	// désactive l'authentification : l'application se comporte alors comme
	// avant, un seul environnement et aucun écran de connexion — c'est ce
	// qui permet de continuer à la lancer depuis le Dock sans rien
	// configurer.
	Accounts *accounts.Manager
	// OAuth : le client Google. ClientID vide, la connexion Google n'est
	// pas proposée (le lien de secours du propriétaire reste, lui).
	OAuth googleauth.Config
	// Public : l'adresse HTTPS par laquelle l'application est aussi
	// atteinte, derrière un proxy TLS local (--public-url, accès depuis
	// l'iPhone) ; vide = désactivée. OAuthPublic : le même client Google,
	// avec l'adresse de retour publique.
	Public      publicurl.URL
	OAuthPublic googleauth.Config
	// Journal : l'histoire des modifications faites par les humains (jalon
	// 46) ; nil désactive l'onglet Activité.
	Journal changes.Journal
	// Changeset et Committer : les modifications en attente de commit
	// (jalons 48-49), tous genres d'entités confondus ; nil désactive
	// l'onglet Changements et rend les écritures directes.
	Changeset changes.ChangesetStore
	Committer *changes.Committer
	// AutoCommit : les modifications en attente sont appliquées aussitôt
	// (--changeset-auto-commit) ; ne restent sur /changes que les conflits.
	AutoCommit bool
	// LocalLogin : jeton de secours du propriétaire, écrit dans le journal
	// au démarrage — une panne de Google ne doit pas interdire d'ouvrir une
	// application par ailleurs locale.
	LocalLogin *LocalLogin
	// Infra : composants sondés et dessinés sur la page Architecture
	// (jalon 29) ; vide, le schéma est vide.
	Infra projectinfo.Diagram
	// DBSync : la réplication base locale → Atlas (jalon 57) ; nil =
	// désactivée.
	DBSync interface{ Status() dbsync.Status }
	// Backups : les sauvegardes du soir (jalon 57) ; nil = désactivées.
	Backups interface{ Status() backup.Status }
	// FullBackups : les sauvegardes complètes, fichiers compris.
	FullBackups interface{ Status() backup.Status }
	// Unpushed : commits de main pas encore sur GitHub (tickets déployés).
	Unpushed func(ctx context.Context) ([]string, error)

	// Supervision (ticket « Page admin ») : charge de la machine (nil =
	// désactivée), disponibilité, serveurs MongoDB, volumes et dossiers
	// mesurés ; AtlasQuota : le quota déclaré d'Atlas en octets (0 =
	// inconnu) ; WSL : les mesures viennent de la machine virtuelle WSL2.
	SysMon interface {
		Latest() (sysmon.Sample, bool)
		History() []sysmon.Sample
	}
	Availability interface {
		Stats() sysmon.AvailabilityStats
	}
	DBSizers []sysmon.DBSizer
	Volumes  []sysmon.Volume
	DirSizes interface {
		Sizes() ([]sysmon.DirSize, time.Time)
	}
	AtlasQuota int64
	WSL        bool

	ModuleDir string

	mu         sync.RWMutex
	model      *codemap.Model
	categories []testmap.Category
	results    map[string]testrunner.TestResult // clé "pkg\x00nom" -> dernier résultat connu
	modulePath string                           // ex. "github.com/JulianAndrieux/Jarvis", lu depuis go.mod
}

func resultKey(pkg, name string) string { return pkg + "\x00" + name }

// Refresh relance l'analyse statique (codemap) et la découverte des
// tests (testmap) pour le navigateur de code — n'affecte pas Jobs. Les
// résultats d'exécution déjà connus sont conservés à travers un rescan
// (rescanner le code ne relance pas les tests).
func (s *Server) Refresh() error {
	model, err := codemap.Analyze(s.ModuleDir, "./...")
	if err != nil {
		return fmt.Errorf("jarvisapp: analyse du code: %w", err)
	}
	categories, err := testmap.Discover(s.ModuleDir)
	if err != nil {
		return fmt.Errorf("jarvisapp: découverte des tests: %w", err)
	}

	s.mu.Lock()
	s.model = model
	s.categories = categories
	if s.results == nil {
		s.results = map[string]testrunner.TestResult{}
	}
	if s.modulePath == "" {
		s.modulePath = readModulePath(s.ModuleDir)
	}
	s.mu.Unlock()
	return nil
}

func readModulePath(moduleDir string) string {
	b, err := os.ReadFile(moduleDir + "/go.mod")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "module "); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

func (s *Server) Routes() chi.Router {
	r := chi.NewRouter()

	// Avant toute route : une requête qui modifie l'état doit venir de
	// l'application elle-même. Sans ce contrôle, un formulaire sur un autre
	// site suffisait à créer un ticket, que la relève automatique prend et
	// que le pilote automatique fait développer puis déployer — voir
	// internal/webguard. Monté ici, sur le routeur racine, pour qu'une route
	// ajoutée plus tard soit couverte sans qu'on y pense (verrouillé par
	// TestMutatingRoutes_RejectCrossSiteRequests).
	// Un handler qui panique ne doit pas emporter le processus : avec
	// plusieurs users, une page en erreur couperait le service de tous.
	// (Constaté en écrivant les tests du jalon 45 : une page
	// d'administration sans modèle de code analysé panique.)
	r.Use(middleware.Recoverer)

	r.Use(webguard.Guard{Logf: log.Printf, ExtraOrigins: s.publicOrigins()}.Middleware)

	// Puis l'identité : chaque requête repart avec la portée de sa session
	// (ou est renvoyée vers la connexion). C'est le seul endroit où une
	// portée entre dans l'application.
	r.Use(s.withScope)
	r.Use(s.withNetworkTab)
	r.Use(s.withAppMapTab)

	s.authRoutes(r)
	s.pwaRoutes(r)

	// Tableau de bord : la page d'accueil de l'application (ticket "Revoir
	// ordre des sections") — l'import vit désormais sur /import. La page
	// ne lit aucune base (contrôle de santé du lanceur) ; les
	// statistiques sont chargées à part.
	r.Get("/", s.handleDashboard)
	r.Get("/dashboard/stats", s.handleDashboardStats)

	// Upload / suivi de documents (ex-cmd/jarvisweb).
	r.Get("/import", s.handleIndex)
	r.Post("/jobs", s.handleSubmitFiles)
	r.Get("/jobs/{id}", s.handleJobStatus)

	// Bibliothèque de documents (jalon 17-18).
	r.Get("/documents", s.handleDocuments)
	r.Get("/documents/{id}", s.handleDocumentDetail)
	r.Get("/documents/{id}/pdf", s.handleDocumentPDF)
	r.Get("/documents/{id}/original", s.handleDocumentOriginal)
	r.Get("/documents/{id}/view", s.handleDocumentView)
	r.Get("/documents/{id}/image", s.handleDocumentImage)
	r.Get("/documents/{id}/thumbnail", s.handleDocumentThumbnail)
	r.Get("/documents/{id}/panel", s.handleDocumentPanel)
	r.Post("/documents/{id}/tags", s.handleDocumentTags)
	r.Post("/documents/{id}/comment", s.handleDocumentComment)
	r.Post("/documents/{id}/reprocess", s.handleDocumentReprocess)
	// Traitement IA à la demande (import en masse) : un document, un dossier.
	r.Post("/documents/{id}/ai", s.handleDocumentAI)
	r.Post("/documents/ai", s.handleFolderAI)
	// Tri d'un dossier par l'assistant (ticket « trier les documents »).
	r.Post("/documents/sort", s.handleDocumentsSort)
	r.Delete("/documents/{id}", s.handleDocumentDelete)
	s.folderRoutes(r)

	// Navigateur de classes + tests (ex-cmd/codebrowser).
	r.Get("/admin/classes", s.handleClasses)
	r.Get("/admin/classes/detail", s.handleClassDetail)
	r.Get("/admin/model", s.handleModel)
	s.ticketRoutes(r)
	s.agentRoutes(r)
	s.notesRoutes(r)
	s.projectRoutes(r)
	s.emailRoutes(r)
	s.calendarRoutes(r)
	s.marketRoutes(r)
	s.cameraRoutes(r)
	s.networkRoutes(r)
	s.assistantRoutes(r)
	s.shortcutsRoutes(r)
	r.Get("/sidebar", s.handleSidebar)
	r.Post("/sidebar/tasks/{id}/toggle", s.handleSidebarToggle)
	s.notificationRoutes(r)
	r.Get("/admin/tests", s.handleTests)
	r.Post("/admin/tests/run", s.handleTestsRun)
	r.Post("/admin/refresh", s.handleRefresh)
	s.activityRoutes(r)
	s.changesetRoutes(r)
	s.environmentRoutes(r)
	s.architectureRoutes(r)
	s.monitoringRoutes(r)
	s.featureRoutes(r)
	s.appMapRoutes(r)

	// Jalon 33 : l'Admin vit sous /admin. Accueil de l'Admin, et les
	// anciennes adresses (favoris) redirigées, paramètres compris.
	r.Get("/admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/architecture", http.StatusSeeOther)
	})
	// /activity : déplacée dans l'Admin par le ticket « Améliorer l'ergonomie ».
	for _, old := range []string{"/agents", "/architecture", "/classes", "/model", "/tests", "/activity"} {
		r.Get(old, redirectToAdmin)
		r.Get(old+"/*", redirectToAdmin)
	}

	return r
}

// redirectToAdmin : une ancienne adresse de page d'administration mène à
// la même page sous /admin.
func redirectToAdmin(w http.ResponseWriter, r *http.Request) {
	target := "/admin" + r.URL.Path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

// --- Upload / suivi de documents ---

// handleIndex sert la page d'import (/import depuis le tableau de bord —
// le contrôle de santé du lanceur vise « / », donc le tableau de bord).
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Réponse déjà commencée : une erreur de rendu (le client qui ferme la
	// connexion) se journalise, un http.Error arriverait trop tard
	// ("superfluous WriteHeader").
	var paths []string
	if s.foldersEnabled() {
		if tree, err := s.Jobs.FolderTree(r.Context()); err == nil {
			for _, e := range tree.All() {
				paths = append(paths, e.Path)
			}
		} else {
			fmt.Fprintf(os.Stderr, "jarvisapp: dossiers : %v\n", err)
		}
	}
	if err := templates.Upload(s.Registry.Names(), paths, r.URL.Query().Get("folder")).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render index: %v\n", err)
	}
}

func (s *Server) handleJobStatus(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	job, ok, err := s.Jobs.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "erreur de lecture du job : "+err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.renderJob(w, r, job)
}

func (s *Server) renderJob(w http.ResponseWriter, r *http.Request, job webapp.Job) {
	view := buildResultView(job)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.JobFragment(job, view).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render job %s: %v\n", job.ID, err)
	}
}

// --- Bibliothèque de documents ---
//
// Un "document" de cette bibliothèque EST un webapp.Job : même donnée,
// juste une seconde porte d'entrée (naviguer par date/recherche plutôt
// que suivre l'upload qui vient de se terminer). Aucune duplication de
// modèle ni de logique de rendu : le statut/l'extraction réutilisent
// templates.JobFragment tel quel, y compris son polling HTMX existant
// (GET /jobs/{id}) — un document en cours de ré-extraction s'actualise
// donc sans code de polling supplémentaire.

// documentRow : l'entrée d'un job dans une grille de documents
// (bibliothèque, tableau de bord). dateLayout laisse chaque page choisir
// la longueur de sa date ; l'heure est toujours locale (MongoDB rend les
// dates en UTC).
func documentRow(j webapp.Job, dateLayout string) templates.DocumentRow {
	fam := familyOf(j)
	return templates.DocumentRow{
		ID: j.ID, Filename: j.Filename, DocType: j.DocType,
		Status: string(j.Status), Tags: j.Tags,
		CreatedAt:    j.CreatedAt.Local().Format(dateLayout),
		Family:       fam,
		Ext:          strings.ToUpper(strings.TrimPrefix(fileExt(j.Filename), ".")),
		HasThumbnail: fam.Pipeline(),
		FolderID:     j.FolderID,
		Generated:    j.Generated,
	}
}

// importDateRange : l'intervalle de dates d'import de la bibliothèque.
func importDateRange(fromStr, toStr string) (from, before time.Time, msg string) {
	return dateRange(fromStr, toStr, "aucun document ne peut correspondre")
}

// dateRange convertit les dates saisies (AAAA-MM-JJ, bornes incluses,
// heure locale) en intervalle semi-ouvert [from, before). Une date
// refusée n'est pas appliquée : msg l'explique. nothingMatches nomme ce
// qui ne peut pas correspondre quand les bornes sont inversées.
func dateRange(fromStr, toStr, nothingMatches string) (from, before time.Time, msg string) {
	parse := func(v string) (time.Time, bool) {
		if v == "" {
			return time.Time{}, true
		}
		d, err := time.ParseInLocation("2006-01-02", v, time.Local)
		return d, err == nil
	}
	from, okFrom := parse(fromStr)
	to, okTo := parse(toStr)
	if !okFrom || !okTo {
		return time.Time{}, time.Time{}, "Date invalide (format attendu : AAAA-MM-JJ) : le filtre par date n'est pas appliqué."
	}
	if !to.IsZero() {
		before = to.AddDate(0, 0, 1) // le jour de fin est inclus
	}
	if !from.IsZero() && !to.IsZero() && to.Before(from) {
		msg = "La date de fin précède la date de début : " + nothingMatches + "."
	}
	return from, before, msg
}

// typeFilters : les filtres par type de la bibliothèque (jalon 25).
func typeFilters(active string) []templates.TypeFilter {
	families := []formats.Family{formats.PDF, formats.Word, formats.Sheet, formats.Slides, formats.CSV, formats.Text, formats.Image, formats.Email, formats.HTML, formats.Other}
	out := []templates.TypeFilter{{Value: "", Label: "Tous", Active: active == ""}}
	for _, f := range families {
		out = append(out, templates.TypeFilter{Value: string(f), Label: f.Label(), Active: active == string(f)})
	}
	return out
}

func (s *Server) handleDocumentDetail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	job, ok, err := s.Jobs.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "erreur de lecture du document : "+err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}

	view := buildResultView(job)
	view.Folder = s.folderInfo(r, job)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.DocumentDetailPage(job, view, s.Registry.Names()).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render document detail %s: %v\n", id, err)
	}
}

func (s *Server) handleDocumentTags(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}

	tags := splitTags(r.FormValue("tags"))
	if err := s.Jobs.SetTags(r.Context(), id, tags); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.TagsForm(id, tags).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render tags form %s: %v\n", id, err)
	}
}

func (s *Server) handleDocumentComment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	comment := strings.TrimSpace(r.FormValue("comment"))
	if err := s.Jobs.SetComment(r.Context(), id, comment); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.CommentForm(id, comment, true).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render comment form %s: %v\n", id, err)
	}
}

func (s *Server) handleDocumentReprocess(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}

	docType := r.FormValue("doc_type")
	if err := s.Jobs.Reprocess(r.Context(), id, docType); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	s.handleDocumentPanel(w, r)
}

// handleDocumentAI lance le traitement IA (priorité basse) d'un document
// stocké — typiquement indexé par l'import en masse — et rend le volet,
// qui se sonde lui-même pendant le traitement.
func (s *Server) handleDocumentAI(w http.ResponseWriter, r *http.Request) {
	err := s.Jobs.ProcessWithAI(r.Context(), chi.URLParam(r, "id"))
	switch {
	case errors.Is(err, webapp.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, webapp.ErrBusy):
		http.Error(w, "document déjà en cours de traitement", http.StatusConflict)
		return
	case errors.Is(err, webapp.ErrNotIndexed):
		http.Error(w, "document déjà traité par l'IA — change son type pour le ré-extraire", http.StatusConflict)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.handleDocumentPanel(w, r)
}

// handleFolderAI met en file (priorité basse) le traitement IA de tous
// les documents indexés d'un dossier.
func (s *Server) handleFolderAI(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide : "+err.Error(), http.StatusBadRequest)
		return
	}
	// L'identifiant du dossier (sous-dossiers compris) ; jamais la racine.
	folder := r.FormValue("folder")
	if folder == "" {
		http.Error(w, "dossier manquant : la racine (toute la bibliothèque) n'est pas acceptée", http.StatusBadRequest)
		return
	}
	n, err := s.Jobs.ProcessFolderWithAI(r.Context(), folder)
	if errors.Is(err, webapp.ErrFolderNotFound) || errors.Is(err, webapp.ErrFoldersDisabled) {
		http.Error(w, "dossier introuvable", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<p class="ok-box">%d documents mis en file (priorité basse).</p>`, n)
	if err != nil {
		fmt.Fprintf(w, `<p class="error-box">Certains documents n'ont pas pu être mis en file : %s</p>`, html.EscapeString(err.Error()))
	}
}

// handleDocumentPanel rend le volet droit de la vue détail (jalon 22) :
// sondé par lui-même tant que le traitement tourne, et renvoyé par la
// relance d'extraction pour remplacer le volet en place.
func (s *Server) handleDocumentPanel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	job, ok, err := s.Jobs.Get(r.Context(), id)
	if err != nil {
		http.Error(w, "erreur de lecture du document : "+err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}

	view := buildResultView(job)
	view.Folder = s.folderInfo(r, job)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.DocumentPanel(job, view, s.Registry.Names()).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render document panel %s: %v\n", id, err)
	}
}

// handleDocumentThumbnail sert la miniature PNG de la première page
// (jalon 22), générée au premier appel puis conservée en base. Elle ne
// change jamais pour un document donné : cache navigateur long.
func (s *Server) handleDocumentThumbnail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	png, ok, err := s.Jobs.Thumbnail(r.Context(), id)
	if err != nil {
		thumbnailError(w, r, err)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(png)
}

// handleDocumentDelete supprime définitivement un document (jalon 18).
// Répond avec HX-Redirect plutôt qu'un fragment : que l'appel vienne de
// la liste ou de la page de détail, le navigateur est renvoyé vers
// /documents, qui reflète alors l'état à jour — plus simple et plus
// robuste qu'essayer de retirer une ligne/naviguer différemment selon
// l'origine de l'appel.
func (s *Server) handleDocumentDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Jobs.Delete(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("HX-Redirect", "/documents")
	w.WriteHeader(http.StatusOK)
}

// splitTags découpe une liste de tags séparés par des virgules, en
// ignorant les entrées vides (espaces superflus, virgules successives).
func splitTags(raw string) []string {
	var tags []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			tags = append(tags, part)
		}
	}
	return tags
}

// --- Rescan (partagé) ---

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if err := s.Refresh(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/classes", http.StatusFound)
}

// --- Classes ---

func (s *Server) packageSummaries() []templates.PackageSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]templates.PackageSummary, 0, len(s.model.Packages))
	for _, pkg := range s.model.Packages {
		types := make([]templates.TypeSummary, 0, len(pkg.Types))
		for _, t := range pkg.Types {
			types = append(types, templates.TypeSummary{Name: t.Name, Kind: string(t.Kind)})
		}
		out = append(out, templates.PackageSummary{Path: pkg.Path, Label: s.shortPath(pkg.Path), Types: types})
	}
	return out
}

func (s *Server) typeDetail(pkgPath, name string) (templates.TypeDetailView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, ok := s.model.Type(pkgPath, name)
	if !ok {
		return templates.TypeDetailView{}, false
	}
	return s.typeDetailView(t), true
}

func (s *Server) handleClasses(w http.ResponseWriter, r *http.Request) {
	packages := s.packageSummaries()

	var selected *templates.TypeDetailView
	if pkg, name := r.URL.Query().Get("pkg"), r.URL.Query().Get("name"); pkg != "" && name != "" {
		if d, ok := s.typeDetail(pkg, name); ok {
			selected = &d
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ClassesPage(packages, selected).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render classes: %v\n", err)
	}
}

func (s *Server) handleClassDetail(w http.ResponseWriter, r *http.Request) {
	pkg, name := r.URL.Query().Get("pkg"), r.URL.Query().Get("name")
	d, ok := s.typeDetail(pkg, name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.TypeDetail(d).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render detail: %v\n", err)
	}
}

// handleModel affiche le diagramme navigable du modèle de données (jalon
// 24) centré sur un type : ?pkg=&name= (liens du diagramme) ou ?t=pkg#Nom
// (sélecteur), sinon le type le plus connecté. ?depth= (1-3) et
// ?impl=1 (relations "implémente") règlent l'étendue.
func (s *Server) handleModel(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	pkg, name := q.Get("pkg"), q.Get("name")
	if t := q.Get("t"); t != "" {
		pkg, name, _ = strings.Cut(t, "#")
	}
	opts := diagram.Options{Depth: 1, Implements: q.Get("impl") == "1"}
	if d, err := strconv.Atoi(q.Get("depth")); err == nil && d >= 1 && d <= 3 {
		opts.Depth = d
	}

	s.mu.RLock()
	focus := codemap.TypeRef{Package: pkg, Name: name}
	if pkg == "" || name == "" {
		focus, _ = s.defaultModelFocus()
	}
	view, ok := s.modelPageView(focus, opts)
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ModelPage(view).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render model: %v\n", err)
	}
}

// --- Tests ---

func (s *Server) categoryViews() []templates.TestCategoryView {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]templates.TestCategoryView, 0, len(s.categories))
	for _, cat := range s.categories {
		rows := make([]templates.TestRowView, 0, len(cat.Tests))
		for _, tf := range cat.Tests {
			row := templates.TestRowView{Name: tf.Name, File: tf.File, Line: tf.Line, Integration: tf.Integration, Code: s.testSourceView(tf)}
			if res, ok := s.results[resultKey(cat.Package, tf.Name)]; ok {
				row.Status = string(res.Status)
				row.Elapsed = res.Elapsed
				row.Output = res.Output
			}
			rows = append(rows, row)
		}
		out = append(out, templates.TestCategoryView{Package: cat.Package, Label: s.shortPath(cat.Package), Tests: rows})
	}
	return out
}

func (s *Server) categoryView(pkg string) (templates.TestCategoryView, bool) {
	for _, cat := range s.categoryViews() {
		if cat.Package == pkg {
			return cat, true
		}
	}
	return templates.TestCategoryView{}, false
}

func (s *Server) handleTests(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.TestsPage(s.categoryViews()).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render tests: %v\n", err)
	}
}

// handleTestsRun lance `go test` selon les paramètres de requête :
//   - aucun paramètre -> tout le module
//   - ?pkg=... -> uniquement ce package (une catégorie)
//   - ?pkg=...&name=... -> un seul test
//   - ?integration=1 -> ajoute -tags=integration
func (s *Server) handleTestsRun(w http.ResponseWriter, r *http.Request) {
	pkg := r.URL.Query().Get("pkg")
	name := r.URL.Query().Get("name")
	integration := r.URL.Query().Get("integration") == "1"

	opts := testrunner.Options{
		Dir:         s.ModuleDir,
		Patterns:    []string{"./..."},
		Integration: integration,
		Timeout:     5 * time.Minute,
	}
	if pkg != "" {
		s.mu.RLock()
		prefix := s.modulePath + "/"
		s.mu.RUnlock()
		opts.Patterns = []string{"./" + strings.TrimPrefix(pkg, prefix)}
	}
	if name != "" {
		opts.Run = "^" + name + "$"
	}

	ctx, cancel := context.WithTimeout(r.Context(), opts.Timeout+10*time.Second)
	defer cancel()

	results, err := testrunner.Run(ctx, opts)
	if err != nil {
		http.Error(w, "échec de lancement de go test : "+err.Error(), http.StatusInternalServerError)
		return
	}

	s.recordResults(results)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	switch {
	case name != "" && pkg != "":
		cat, ok := s.categoryView(pkg)
		if !ok {
			http.NotFound(w, r)
			return
		}
		for _, row := range cat.Tests {
			if row.Name == name {
				if err := templates.TestRow(pkg, row).Render(r.Context(), w); err != nil {
					fmt.Fprintf(os.Stderr, "jarvisapp: render row: %v\n", err)
				}
				return
			}
		}
		http.NotFound(w, r)
	case pkg != "":
		cat, ok := s.categoryView(pkg)
		if !ok {
			http.NotFound(w, r)
			return
		}
		if err := templates.TestCategoryCard(cat).Render(r.Context(), w); err != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: render category: %v\n", err)
		}
	default:
		if err := templates.TestCategories(s.categoryViews()).Render(r.Context(), w); err != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: render categories: %v\n", err)
		}
	}
}

// recordResults met à jour le cache des derniers résultats connus à
// partir d'une exécution de go test -json.
func (s *Server) recordResults(pkgResults []testrunner.PackageResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pr := range pkgResults {
		for _, tr := range pr.Tests {
			s.results[resultKey(pr.Package, tr.Name)] = tr
		}
	}
}
