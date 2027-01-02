package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/collect"
	"github.com/JulianAndrieux/Jarvis/internal/netwatch"
	"github.com/JulianAndrieux/Jarvis/internal/news"
	"github.com/JulianAndrieux/Jarvis/internal/polymarket"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/watch"
)

// Les options de jarvisapp, regroupées par domaine (audit QUA-02). Noms,
// défauts et aides sont verrouillés par testdata/flags.golden :
// deploy.OverrideFlags relance le binaire (essai à blanc, relecture
// visuelle) avec ces noms, et le lanceur les écrit. Un nouveau flag va
// dans la structure de son domaine, puis le golden est régénéré exprès.

type httpFlags struct {
	Addr, PublicURL, AllowedHosts string
	ListenSocket                  string // --listen-socket : écoute sur un socket Unix
	TailnetOnly                   bool
	AuthConfig, CamerasURL        string
	ModuleDir                     string
	FeaturesFile                  string
}

// networkFlags : surveillance du réseau Tailscale (onglet Réseau, allumé
// dans Admin > Fonctionnalités).
type networkFlags struct {
	Bin, State string
	API        string // clé en lecture seule de la console
	BlockKey   string // clé qui peut bloquer un appareil
	Interval   time.Duration
}

type modelFlags struct {
	VLMURL, VLMModel, VLMVersion   string
	LLMURL, LLMModel, LLMVersion   string
	DPI                            int
	VLMTimeout, LLMTimeout         time.Duration
	VLMConcurrency, LLMConcurrency int
	ModelsFile                     string
}

type mongoFlags struct {
	URI, DB, LocalURI    string
	Sync                 bool
	LocalOnly            string
	FallbackMarker       string
	Jobs, Folders        string
	Tickets, Agents      string
	Notes, Tasks         string
	Projects             string
	ProjectLinks         string
	Markets              string
	Changes, Changeset   string
	ChangesetAutoCommit  bool
	Mail, MailFiles      string
	Assistant            string
	AssistantSettings    string
	AssistantPreferences string
	AssistantSchedules   string
	Notifications        string
	NotificationSettings string
	AccountsPrefix       string
	MarketDataPrefix     string
}

type backupFlags struct {
	On                   bool
	Dir, Time            string
	Keep                 int
	LightSkip            string
	FullDays, FullKeep   int
	UploadCmd, Mongodump string
}

type documentFlags struct {
	WorkDir, OutDir  string
	WatchDir         string
	WatchInterval    time.Duration
	WatchEnv         string
	WatchMaxBacklog  int
	IndexConcurrency int
}

type agentFlags struct {
	URL, Model      string
	ToolOutputChars int
	Thinking        bool
	Temperature     float64
	MaxTokens       int
	ContextChars    int
	Timeout         time.Duration
	Dev, Review     bool
	VisualReview    bool
	ChromePath      string
	WorktreesDir    string
	Deploy          bool
	DeployMarker    string
}

type ticketFlags struct {
	DefaultAgent            string
	Autopilot, AutoPush     bool
	Pickup                  time.Duration
	AutoRetry               int
	RetryDelay              time.Duration
	ClaudeBin, ClaudeModel  string
	ClaudeTimeout           time.Duration
	AuditTickets            bool
	AuditDoc                string
	SecurityAudit           bool
	SecurityAuditInterval   time.Duration
	SecurityAuditMaxAge     time.Duration
	SecurityAuditMaxTickets int
	SecurityAuditState      string
}

type assistantFlags struct {
	On           bool
	Timeout      time.Duration
	Schedules    bool
	DefaultModel string
	Local, Web   bool
	LocalWait    time.Duration
}

type mailFlags struct {
	Config           string
	Interval         time.Duration
	Days             int
	CalendarConfig   string
	CalendarInterval time.Duration
}

type marketFlags struct {
	Polymarket          bool
	Gamma, Clob, Data   string
	Collect             bool
	NewsFeeds, GDELTURL string
	Tags                string
	PerTag              int
	Backfill            time.Duration
}

type notifyFlags struct {
	On bool
}

type monitorFlags struct {
	On               bool
	Interval         time.Duration
	AvailabilityFile string
	AtlasQuotaMB     int64
	NvidiaSMI        string
}

// appFlags : toutes les options, par domaine.
type appFlags struct {
	HTTP      httpFlags
	Models    modelFlags
	Mongo     mongoFlags
	Backup    backupFlags
	Docs      documentFlags
	Agent     agentFlags
	Tickets   ticketFlags
	Assistant assistantFlags
	Mail      mailFlags
	Markets   marketFlags
	Notify    notifyFlags
	Monitor   monitorFlags
	Sandbox   sandboxFlags
	Log       logFlags
	Network   networkFlags
}

// logFlags : le journal (audit QUA-09).
type logFlags struct {
	Format string // text ou json
}

// registerFlags déclare les options sur fs (flag.CommandLine en service, un
// FlagSet neuf dans les tests) et rend la structure qu'elles remplissent.
func registerFlags(fs *flag.FlagSet) *appFlags {
	f := &appFlags{}
	h, m, db, b, d, a, tk, as, ml, mk, mo := &f.HTTP, &f.Models, &f.Mongo, &f.Backup, &f.Docs, &f.Agent, &f.Tickets, &f.Assistant, &f.Mail, &f.Markets, &f.Monitor

	fs.StringVar(&h.Addr, "addr", "127.0.0.1:8090", "Adresse d'écoute HTTP")
	fs.StringVar(&h.ListenSocket, "listen-socket", "", "Socket Unix où écouter à la place de --addr (instances de contrôle enfermées sans réseau) ; --addr reste l'adresse annoncée")
	fs.StringVar(&m.VLMURL, "vlm-url", "", "URL de base du serveur VLM compatible OpenAI")
	fs.StringVar(&m.VLMModel, "vlm-model", "", "Identifiant du modèle VLM servi")
	fs.StringVar(&m.VLMVersion, "vlm-model-version", "", "Version/quantization du modèle VLM")
	fs.StringVar(&m.LLMURL, "llm-url", "", "URL de base du serveur LLM compatible OpenAI")
	fs.StringVar(&m.LLMModel, "llm-model", "", "Identifiant du modèle LLM servi")
	fs.StringVar(&m.LLMVersion, "llm-model-version", "", "Version/quantization du modèle LLM")
	fs.IntVar(&m.DPI, "dpi", 200, "Résolution de rendu des pages (DPI)")
	fs.DurationVar(&m.VLMTimeout, "vlm-timeout", 600*time.Second, "Timeout par appel VLM")
	fs.DurationVar(&m.LLMTimeout, "llm-timeout", 180*time.Second, "Timeout par appel LLM")
	fs.StringVar(&d.WorkDir, "work-dir", "", "Répertoire des fichiers temporaires de traitement (vide = répertoire temporaire du système)")
	fs.StringVar(&d.OutDir, "out-dir", "", "Répertoire de persistance locale additionnelle des résultats (JSON par page + log de rejeu) ; vide = pas de copie locale")
	fs.StringVar(&db.URI, "mongo-uri", "", "URI de connexion MongoDB (ex: Atlas) — stocke les jobs (document source, statut, résultat) ; vide = variable d'environnement MONGO_URI (préférable : une option est visible de tous dans ps)")
	fs.StringVar(&db.DB, "mongo-db", "jarvis", "Base MongoDB")
	fs.StringVar(&db.Jobs, "mongo-collection", "jobs", "Collection MongoDB pour les jobs")
	fs.StringVar(&h.ModuleDir, "module-dir", "", "Racine du module Go à analyser pour le navigateur de code (vide = répertoire courant)")
	fs.StringVar(&d.WatchDir, "watch-dir", "", "Dossier surveillé pour l'ingestion automatique de PDF ; vide = désactivée")
	fs.DurationVar(&d.WatchInterval, "watch-interval", watch.DefaultInterval, "Intervalle de sondage de --watch-dir")
	fs.StringVar(&d.WatchEnv, "watch-env", string(tenancy.Local), "Environnement auquel appartiennent les fichiers déposés dans --watch-dir : un document ingéré doit avoir un propriétaire")
	fs.IntVar(&d.IndexConcurrency, "index-concurrency", 1, "Imports « stocker et indexer » traités simultanément (conversion + texte natif, CPU seulement, sans modèle ; 1 ou 2)")
	fs.IntVar(&d.WatchMaxBacklog, "watch-max-backlog", 50, "Documents en attente de traitement au-delà desquels --watch-dir ne prend plus de nouveaux fichiers (ils restent dans le dossier jusqu'au passage suivant) ; 0 = sans limite")
	fs.StringVar(&db.Folders, "folders-collection", "folders", "Collection MongoDB des dossiers de la bibliothèque (onglet Documents)")
	fs.IntVar(&m.VLMConcurrency, "vlm-concurrency", 1, "Nombre de pages traitées en parallèle pour le VLM, par document ; 1 (défaut) = séquentiel. Le VLM (appels multimodaux) sature vite en parallèle, cf. CLAUDE.md — ne pas augmenter sans avoir revalidé sur le serveur cible")
	fs.IntVar(&m.LLMConcurrency, "llm-concurrency", 1, "Nombre de pages traitées en parallèle pour l'extraction LLM, par document ; 1 (défaut) = séquentiel. Un contenu dense (page transcrite par le VLM) peut faire échouer le serveur llama.cpp (\"Context size has been exceeded\") au-delà de 1 en parallèle sur ce type de matériel, cf. CLAUDE.md — ne pas augmenter sans avoir revalidé sur le serveur cible")
	fs.StringVar(&a.URL, "agent-url", "", "URL du serveur du modèle de l'agent des tickets (compatible OpenAI, appels d'outils) ; vide = --llm-url")
	fs.StringVar(&a.Model, "agent-model", "", "Modèle de l'agent des tickets ; vide = --llm-model")
	fs.IntVar(&a.ToolOutputChars, "agent-tool-output-chars", 3000, "Taille maximale (caractères) d'une sortie d'outil de l'agent — 3000 pour Qwen3-8B à 8k jetons ; plus pour un modèle à grand contexte")
	fs.BoolVar(&a.Thinking, "agent-thinking", false, "Laisser l'agent des tickets réfléchir avant de répondre (sinon /no_think) — plus lent, meilleur sur les modèles qui en tirent parti")
	fs.StringVar(&m.ModelsFile, "models-file", "", "Profils de modèles (documents / code) que jarvisapp charge selon le travail — écrit par le lanceur (jalon 37) ; vide : les serveurs de modèles sont gérés ailleurs")
	fs.BoolVar(&a.VisualReview, "visual-review", true, "Relecture visuelle des diffs qui touchent une page : captures avant/après jugées par le modèle de vision de l'agent (jalon 38)")
	fs.StringVar(&a.ChromePath, "chrome-path", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "Chrome, pour les captures de la relecture visuelle")
	fs.BoolVar(&a.Review, "agent-review", true, "Relecture du diff vérifié par un agent, selon les standards (onglet Agents), avant la revue humaine (jalon 36)")
	fs.Float64Var(&a.Temperature, "agent-temperature", 0, "Température de l'agent des tickets (0 : déterministe ; Qwen recommande 0,6 pour le code)")
	fs.IntVar(&a.MaxTokens, "agent-max-tokens", 2048, "Jetons générés au plus par réponse de l'agent des tickets (0 : pas de limite) — une réécriture qui s'emballe est coupée vite au lieu de saturer le contexte")
	fs.IntVar(&a.ContextChars, "agent-context-chars", 16000, "Taille maximale (caractères) de la conversation envoyée à l'agent — à adapter au contexte du serveur (8192 jetons aujourd'hui)")
	fs.StringVar(&db.Tickets, "tickets-collection", "tickets", "Collection MongoDB des tickets")
	fs.StringVar(&db.Agents, "agents-collection", "agents", "Collection MongoDB des prompts des agents (onglet Agents)")
	fs.StringVar(&db.Notes, "notes-collection", "notes", "Collection MongoDB des notes (onglet Notes)")
	fs.StringVar(&db.Tasks, "tasks-collection", "tasks", "Collection MongoDB des tâches (section À faire de la page Notes)")
	fs.StringVar(&db.Projects, "projects-collection", "projects", "Collection MongoDB des projets (onglet Projets)")
	fs.StringVar(&db.ProjectLinks, "project-links-collection", "project_links", "Collection MongoDB des éléments rattachés aux projets")
	fs.StringVar(&db.Markets, "markets-collection", "market_watches", "Collection MongoDB des marchés Polymarket suivis (onglet Marchés)")
	fs.StringVar(&f.Network.Bin, "tailscale-bin", "", "Client Tailscale en ligne de commande ; vide = recherché (Linux, Windows vu de WSL, macOS)")
	fs.StringVar(&f.Network.State, "network-state", jarvisFile("network-watch.json"), "Appareils et constats déjà signalés — fichier local 0600 ; vide = en mémoire")
	fs.StringVar(&f.Network.API, "tailscale-api", jarvisFile("tailscale.json"), "Clé en lecture seule de la console Tailscale (JSON client_id, client_secret) : règles d'accès et journal ; fichier absent ou vide = client local seulement, rien ne part")
	fs.StringVar(&f.Network.BlockKey, "tailscale-block-key", jarvisFile("tailscale-blocage.json"), "Clé Tailscale du bouton « Bloquer » (JSON client_id, client_secret ; droit devices:core seul) ; fichier absent = pas de blocage")
	fs.DurationVar(&f.Network.Interval, "network-interval", netwatch.DefaultInterval, "Intervalle des lectures du réseau Tailscale")
	fs.BoolVar(&h.TailnetOnly, "tailnet-only", true, "Ne répondre qu'à Tailscale et à la machine elle-même, jamais au réseau local")
	fs.StringVar(&h.CamerasURL, "cameras-url", "http://127.0.0.1:1984", "Onglet Caméras : adresse locale de go2rtc (vide = désactivé)")
	fs.BoolVar(&mk.Polymarket, "polymarket", true, "Onglet Marchés : lecture de l'API publique de Polymarket (jalon 53, exception réseau n° 7) ; false = aucune requête vers Polymarket")
	fs.StringVar(&mk.Gamma, "polymarket-gamma-url", polymarket.DefaultGammaURL, "API Gamma de Polymarket (marchés, recherche)")
	fs.BoolVar(&mk.Collect, "collect", true, "Collecte des prix à la minute et des actualités des marchés (jalon 54, exception réseau n° 8 : GDELT et flux RSS) ; sans effet si --polymarket=false")
	fs.StringVar(&db.MarketDataPrefix, "market-data-prefix", "market_", "Préfixe des collections MongoDB de la collecte (cibles, prix, actualités)")
	fs.StringVar(&mk.NewsFeeds, "news-feeds", news.FormatFeedList(news.DefaultFeeds), "Flux RSS/Atom relevés (Nom=https://…, séparés par des virgules) ; vide : aucun")
	fs.StringVar(&mk.GDELTURL, "gdelt-url", news.DefaultGDELTURL, "API DOC de GDELT ; vide : GDELT non interrogé")
	fs.StringVar(&mk.Tags, "collect-tags", strings.Join(collect.DefaultTags, ","), "Catégories Polymarket collectées (tags Gamma, séparés par des virgules)")
	fs.IntVar(&mk.PerTag, "collect-per-tag", 10, "Événements les plus actifs collectés par catégorie")
	fs.DurationVar(&mk.Backfill, "collect-backfill", collect.DefaultBackfill, "Profondeur de la première collecte d'un marché (prix à la minute, GDELT)")
	fs.StringVar(&mk.Clob, "polymarket-clob-url", polymarket.DefaultClobURL, "API CLOB de Polymarket (carnets d'ordres)")
	fs.StringVar(&mk.Data, "polymarket-data-url", polymarket.DefaultDataURL, "API data de Polymarket (historique des prix : courbes et collecte à la minute)")
	fs.StringVar(&db.Changes, "changes-collection", "changes", "Collection MongoDB du journal des modifications (onglet Activité)")
	fs.StringVar(&db.Changeset, "changeset-collection", "changeset", "Collection MongoDB des modifications en attente de commit (onglet Changements) ; vide = écritures directes, sans changeset")
	fs.BoolVar(&db.ChangesetAutoCommit, "changeset-auto-commit", true, "Applique les modifications en attente dès qu'elles sont enregistrées (les conflits restent sur l'onglet Changements) ; faux = commit manuel")
	fs.StringVar(&db.Mail, "mail-collection", "emails", "Collection MongoDB des emails relevés (onglet Emails)")
	fs.StringVar(&db.MailFiles, "mail-files-collection", "email_files", "Collection MongoDB du contenu des pièces jointes")
	fs.StringVar(&ml.CalendarConfig, "calendar-config", defaultCalendarConfig(), "Agendas ICS à lire (adresses secrètes chiffrées — fichier local 0600, rempli depuis Emails › Agenda) ; vide = aucun agenda téléchargé")
	fs.DurationVar(&ml.CalendarInterval, "calendar-interval", calendar.DefaultInterval, "Intervalle de rafraîchissement des agendas")
	// Supervision (ticket « Page admin ») : Admin › Supervision.
	fs.BoolVar(&mo.On, "monitor", true, "Supervision de la machine (charge, disponibilité, tailles) dans Admin › Supervision")
	fs.DurationVar(&mo.Interval, "monitor-interval", 15*time.Second, "Intervalle des mesures de charge de la machine")
	fs.StringVar(&mo.AvailabilityFile, "availability-file", defaultAvailabilityFile(), "Journal local de disponibilité de Jarvis (0600) ; vide = en mémoire seulement")
	fs.Int64Var(&mo.AtlasQuotaMB, "atlas-quota-mb", 512, "Quota de stockage d'Atlas en Mo, pour l'espace restant (512 = palier M0 ; 0 = inconnu)")
	fs.StringVar(&mo.NvidiaSMI, "nvidia-smi", "", "Chemin de nvidia-smi (vide = recherche dans le PATH puis WSL ; none = pas de GPU supervisé)")
	fs.StringVar(&ml.Config, "mail-config", defaultMailConfig(), "Configuration de la boîte mail (serveur, adresse, mot de passe d'application — fichier local 0600, jamais dans Atlas, rempli depuis l'onglet Emails) ; vide = pas de relève ni de tri")
	fs.DurationVar(&ml.Interval, "mail-interval", 5*time.Minute, "Intervalle entre deux relèves de la boîte mail")
	fs.IntVar(&ml.Days, "mail-days", 30, "Première relève : les emails des N derniers jours")
	fs.DurationVar(&a.Timeout, "agent-timeout", 15*time.Minute, "Délai d'un appel au modèle de l'agent — un tour qui écrit un fichier entier peut prendre plusieurs minutes sur un modèle local lent")
	fs.StringVar(&tk.ClaudeBin, "claude-bin", "", "Claude Code (CLI claude) pour les tickets confiés à Claude (jalon 41) ; vide = cherché sur le PATH ; introuvable = tickets au modèle local seulement")
	fs.StringVar(&tk.ClaudeModel, "claude-model", "", "Modèle de Claude Code pour les tickets ; vide = celui par défaut du CLI")
	fs.DurationVar(&tk.ClaudeTimeout, "claude-timeout", time.Hour, "Durée maximale d'une session de Claude Code (analyse, développement ou relecture)")
	fs.BoolVar(&as.On, "assistant", true, "Onglet Assistant : Claude cherche et agit dans les données de Jarvis par ses outils (jalon 55, exception n° 9 : ce qu'il lit part à l'API d'Anthropic), ou un modèle local au choix de l'utilisateur ; false = désactivé ; sans effet si aucun modèle n'est disponible")
	fs.StringVar(&db.Assistant, "assistant-collection", "assistant_conversations", "Collection MongoDB des conversations avec l'assistant")
	fs.DurationVar(&as.Timeout, "assistant-timeout", assistant.DefaultTimeout, "Durée maximale d'une réponse de l'assistant")
	fs.BoolVar(&as.Schedules, "assistant-schedules", true, "Consignes planifiées de l'assistant (résumé du matin…) : exécutées à leur heure, en arrière-plan, avec la portée de leur auteur — chacune envoie ce que l'assistant lit à l'API d'Anthropic (exception n° 9) ; false = aucune exécution ni section « Planifiées » ; sans effet sans assistant")
	fs.StringVar(&db.AssistantPreferences, "assistant-preferences-collection", "assistant_preferences", "Collection MongoDB des préférences de l'assistant (proposées par lui, retenues par l'utilisateur), par user et par environnement")
	fs.BoolVar(&f.Notify.On, "notifications", true, "Notifications de fin de long travail (réponse de l'assistant, document traité, ticket, résumé planifié) : la page sonde Jarvis toutes les 15 s, aucun service de push, rien ne sort de la machine ; false = désactivées")
	fs.StringVar(&db.Notifications, "notifications-collection", "notifications", "Collection MongoDB des notifications (gardées 30 jours), par user et par environnement")
	fs.StringVar(&db.NotificationSettings, "notification-settings-collection", "notification_settings", "Collection MongoDB des réglages des notifications, par user et par environnement")
	fs.StringVar(&db.AssistantSettings, "assistant-settings-collection", "assistant_settings", "Collection MongoDB des réglages de l'assistant (validation de ses actions), par user et par environnement")
	fs.StringVar(&as.DefaultModel, "assistant-default-model", assistant.ModelClaude, "Modèle de l'assistant d'un user qui n'a rien choisi : claude, local-documents (le LLM des documents) ou local-code (le modèle de l'agent des tickets) ; indisponible : le premier proposé")
	fs.BoolVar(&as.Local, "assistant-local", true, "Proposer à l'utilisateur les modèles locaux pour l'assistant (rien ne sort de la machine) ; false = Claude seul")
	fs.BoolVar(&as.Web, "assistant-web", true, "Case « autoriser le web pour cette question » de l'assistant (Claude seulement) : WebSearch et WebFetch de Claude Code pour cette question, les recherches et pages demandées partent vers le web via Anthropic (exception n° 9) ; false = case masquée et paramètre refusé ; jamais pour une consigne planifiée")
	fs.DurationVar(&as.LocalWait, "assistant-local-wait", 5*time.Minute, "Attente maximale de la file des modèles locaux par une réponse de l'assistant ; au-delà, une consigne planifiée est reportée et une question échoue")
	fs.StringVar(&db.AssistantSchedules, "assistant-schedules-collection", "assistant_schedules", "Collection MongoDB des consignes planifiées de l'assistant")
	fs.StringVar(&tk.DefaultAgent, "ticket-default-agent", "claude", "Agent proposé par défaut à la création d'un ticket : claude ou local (local si Claude Code est introuvable)")
	fs.BoolVar(&tk.Autopilot, "ticket-autopilot", true, "Pilote automatique des tickets : plan validé sans l'utilisateur, diff déployé si la vérification et la relecture réussissent (sinon il est en échec, puis relancé)")
	fs.BoolVar(&tk.AutoPush, "ticket-auto-push", true, "Pousser main vers GitHub après chaque ticket déployé (jamais de push forcé)")
	fs.BoolVar(&tk.AuditTickets, "audit-tickets", true, "Au démarrage, créer et lancer un ticket par ligne du plan de remédiation de l'audit (une seule fois par ligne)")
	fs.StringVar(&tk.AuditDoc, "audit-doc", projectinfo.AuditPath, "Document d'audit sécurité et qualité, relatif à la racine du module")
	fs.BoolVar(&tk.SecurityAudit, "security-audit", true, "Agent sécurité : Claude Code audite main (lecture seule, instantané git) si main a changé, ouvre un ticket par faille et notifie les critiques ; sans effet sans Claude Code")
	fs.DurationVar(&tk.SecurityAuditInterval, "security-audit-interval", time.Hour, "Intervalle des réveils de l'agent sécurité (un audit seulement si main a changé)")
	fs.DurationVar(&tk.SecurityAuditMaxAge, "security-audit-max-age", 24*time.Hour, "Audit complet du dépôt par l'agent sécurité au moins aussi souvent")
	fs.IntVar(&tk.SecurityAuditMaxTickets, "security-audit-max-tickets", secaudit.DefaultMaxTickets, "Tickets non critiques ouverts par l'agent sécurité à chaque audit, au plus (les critiques le sont toujours)")
	fs.StringVar(&tk.SecurityAuditState, "security-audit-state", defaultSecurityAuditState(), "État de l'agent sécurité (dernier commit audité, constats) — fichier local 0600 ; vide = en mémoire, chaque redémarrage refait un audit complet")
	fs.DurationVar(&tk.Pickup, "ticket-pickup", 5*time.Minute, "Intervalle de la relève des tickets en brouillon (analyse lancée d'elle-même, un ticket à la fois) ; 0 = désactivée")
	fs.IntVar(&tk.AutoRetry, "ticket-auto-retry", 2, "Relances automatiques d'un ticket en échec (par la relève, un ticket à la fois ; budget rendu quand un nouveau plan est proposé) ; 0 = désactivées")
	fs.DurationVar(&tk.RetryDelay, "ticket-retry-delay", 10*time.Minute, "Délai avant la relance automatique d'un ticket en échec, doublé à chaque relance")
	fs.BoolVar(&a.Dev, "agent-dev", true, "Développement automatique des tickets au plan validé (copie de travail git isolée, vérification complète, diff à relire)")
	fs.StringVar(&a.WorktreesDir, "worktrees-dir", "", "Dossier des copies de travail des tickets ; vide = ~/.jarvis/worktrees")
	fs.BoolVar(&a.Deploy, "deploy", true, "Déploiement des tickets au diff accepté : fusion vérifiée dans main, essai à blanc, redémarrage sur la nouvelle version (nécessite --agent-dev)")
	fs.StringVar(&h.FeaturesFile, "features-file", defaultFeaturesFile(), "État des fonctionnalités optionnelles de cette instance (page Admin > Fonctionnalités), toutes éteintes par défaut ; vide = en mémoire, perdu au redémarrage")
	fs.StringVar(&h.PublicURL, "public-url", "", "Adresse HTTPS publique (proxy TLS local : Tailscale Serve…) par laquelle l'application est aussi atteinte, depuis l'iPhone par exemple ; vide = désactivé. L'écoute reste sur --addr. Exige l'authentification (cf. docs/iphone.md)")
	fs.StringVar(&h.AllowedHosts, "allowed-hosts", "", "Noms d'hôte acceptés en plus de localhost, des adresses IP de la machine et de Tailscale, de --public-url et du nom de la machine (séparés par des virgules, ex. nom MagicDNS) ; tout autre en-tête Host reçoit 421 (protection contre le rebinding DNS)")
	fs.StringVar(&h.AuthConfig, "auth-config", defaultAuthConfig(), "Fournisseur d'identité (client OAuth Google + propriétaire de l'instance) — fichier local 0600, jamais une option de ligne de commande (un secret en argument est lisible dans ps) ; fichier absent = authentification désactivée, comportement mono-utilisateur d'avant le jalon 45")
	fs.StringVar(&db.AccountsPrefix, "accounts-prefix", "accounts_", "Préfixe des collections MongoDB des comptes (users, envs, memberships, sessions)")
	fs.StringVar(&a.DeployMarker, "deploy-marker", "", "Marqueur du déploiement en attente de confirmation ; vide = ~/.jarvis/deploy.json (le lanceur lit le même)")
	fs.StringVar(&db.LocalURI, "mongo-local-uri", "", "URI de la base MongoDB locale du serveur (replica set, cf. docs/base-locale.md), utilisée en priorité, Atlas devenant sa réplique (jalon 57) ; vide = variable MONGO_LOCAL_URI ; vide aussi = Atlas seul")
	fs.BoolVar(&db.Sync, "db-sync", true, "Réplication base locale → Atlas (change streams) et resynchronisation après un repli ; sans effet sans base locale")
	fs.StringVar(&db.LocalOnly, "db-local-only", "jobs,jobs_files.files,jobs_files.chunks", "Collections gardées dans la base locale, jamais envoyées à Atlas (les documents : trop gros pour lui) ; sans effet sans base locale")
	fs.StringVar(&db.FallbackMarker, "db-fallback-marker", "", "Marqueur d'un repli sur Atlas (base locale injoignable au démarrage) ; vide = ~/.jarvis/db-fallback.json")
	fs.BoolVar(&b.On, "backup", true, "Sauvegarde quotidienne de la base en service (mongodump, archive compressée)")
	fs.StringVar(&b.Dir, "backup-dir", "", "Dossier des sauvegardes ; vide = ~/.jarvis/backups")
	fs.StringVar(&b.Time, "backup-time", "22:00", "Heure de la sauvegarde quotidienne (HH:MM, heure locale du serveur) ; un créneau manqué est rattrapé au démarrage")
	fs.IntVar(&b.Keep, "backup-keep", backup.DefaultKeep, "Sauvegardes gardées sur le serveur")
	fs.StringVar(&b.LightSkip, "backup-light-skip", "jobs_files.files,jobs_files.chunks", "Collections absentes de la sauvegarde quotidienne (les fichiers des documents), présentes dans la sauvegarde complète")
	fs.IntVar(&b.FullDays, "backup-full-days", 7, "Jours entre deux sauvegardes complètes, fichiers compris (dossier complet/) ; 0 = désactivées, la quotidienne contient alors tout")
	fs.IntVar(&b.FullKeep, "backup-full-keep", 2, "Sauvegardes complètes gardées sur le serveur")
	fs.StringVar(&b.UploadCmd, "backup-upload-cmd", "", "Commande d'envoi de chaque sauvegarde vers un service cloud, lancée sans shell ({file} : chemin de l'archive, {name} : son nom), ex. rclone copyto {file} remote:jarvis/{name} — exception n° 10 ; vide = rien ne part")
	fs.StringVar(&b.Mongodump, "mongodump-bin", "", "mongodump (paquet mongodb-database-tools) ; vide = cherché sur le PATH")
	fs.StringVar(&f.Sandbox.Mode, "sandbox", "auto", "Bac à sable bubblewrap du code des tickets (vérification, essai à blanc, relecture visuelle, sessions de Claude Code) et des conversions de fichiers (audit SEC-17, SEC-13) : auto (si bwrap fonctionne, sinon un avertissement), on (refuse de démarrer sans), off")
	fs.StringVar(&f.Sandbox.Bwrap, "bwrap", "bwrap", "Binaire bubblewrap (paquet bubblewrap)")
	fs.StringVar(&f.Sandbox.Hide, "sandbox-hide", "", "Chemins absolus masqués en plus dans le bac à sable (séparés par des virgules) — ~/.jarvis, ~/.ssh, ~/.claude… le sont déjà")
	fs.StringVar(&f.Sandbox.GoCache, "sandbox-gocache", "", "Cache Go dédié au code des tickets dans le bac à sable ; vide = ~/.cache/jarvis-sandbox/go-build")
	fs.StringVar(&f.Sandbox.Mongod, "check-mongod", "mongod", "Binaire mongod des bases jetables des instances de contrôle (essai à blanc, relecture visuelle) : jamais la vraie base ; vide = mongod du PATH")
	fs.StringVar(&f.Log.Format, "log-format", "text", "Format du journal : text (défaut) ou json — attributs job, ticket, env, user (audit QUA-09)")
	return f
}

// check vérifie les options obligatoires et rend l'URI MongoDB (--mongo-uri,
// sinon MONGO_URI).
func (f *appFlags) check(getenv func(string) string) (string, error) {
	if f.Models.VLMURL == "" || f.Models.VLMModel == "" {
		return "", errors.New("--vlm-url et --vlm-model sont requis")
	}
	if f.Models.LLMURL == "" || f.Models.LLMModel == "" {
		return "", errors.New("--llm-url et --llm-model sont requis")
	}
	conn := mongoURI(f.Mongo.URI, getenv)
	if conn == "" {
		return "", errors.New("MONGO_URI (ou --mongo-uri) est requis (les jobs sont persistés dans MongoDB)")
	}
	return conn, nil
}

// resolve remplit les défauts dérivés : l'agent des tickets reprend le LLM
// des documents, les marqueurs vont dans ~/.jarvis.
func (f *appFlags) resolve(home string) {
	if f.Mongo.FallbackMarker == "" {
		f.Mongo.FallbackMarker = filepath.Join(home, ".jarvis", "db-fallback.json")
	}
	if f.Agent.URL == "" {
		f.Agent.URL = f.Models.LLMURL
	}
	if f.Agent.Model == "" {
		f.Agent.Model = f.Models.LLMModel
	}
	if f.Agent.DeployMarker == "" {
		f.Agent.DeployMarker = filepath.Join(home, ".jarvis", "deploy.json")
	}
}

// worktreesRoot : le dossier des copies de travail des tickets.
func worktreesRoot(flagValue, home string) string {
	if flagValue != "" {
		return flagValue
	}
	return filepath.Join(home, ".jarvis", "worktrees")
}

// defaultAvailabilityFile : ~/.jarvis/availability.json ("" si le dossier
// personnel est inconnu : disponibilité suivie en mémoire).
func defaultAvailabilityFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "availability.json")
}

// defaultCalendarConfig : ~/.jarvis/calendar.json ("" si le dossier
// personnel est inconnu : aucun agenda).
func defaultCalendarConfig() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "calendar.json")
}

// defaultMailConfig : ~/.jarvis/mail.json ("" si le dossier personnel est
// inconnu : relève désactivée).
func defaultMailConfig() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "mail.json")
}

// mongoURI : l'option --mongo-uri si elle est donnée, sinon MONGO_URI.
// Le lanceur passe l'URI par l'environnement : en argument, son mot de
// passe serait lisible par tout utilisateur de la machine (ps).
func mongoURI(flagValue string, getenv func(string) string) string {
	if flagValue != "" {
		return flagValue
	}
	return getenv("MONGO_URI")
}

// defaultAuthConfig : ~/.jarvis/oauth.json ("" si le dossier personnel est
// inconnu : authentification désactivée).
func defaultAuthConfig() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "oauth.json")
}

// defaultSecretKey : ~/.jarvis/secret.key, la clé qui chiffre les
// identifiants de services tiers (mot de passe de la boîte mail). Elle ne
// quitte jamais la machine : c'est ce qui rend vérifiable « aucun mot de
// passe enregistré en clair hors de l'hôte ». Dossier personnel inconnu :
// la clé est posée à côté du binaire, faute de mieux.
func defaultSecretKey() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "secret.key"
	}
	return filepath.Join(home, ".jarvis", "secret.key")
}

// splitList : une liste séparée par des virgules, sans éléments vides.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
