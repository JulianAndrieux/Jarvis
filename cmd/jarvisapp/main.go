// Command jarvisapp est l'application web unique de Jarvis : upload et
// suivi de documents (le pipeline triage -> parsing -> extraction) et
// navigateur de code/tests façon Smalltalk / Glamorous Toolkit, sur un
// seul port. Remplace les deux anciens binaires cmd/jarvisweb et
// cmd/codebrowser — voir CLAUDE.md, jalon 13.
//
// Les jobs (documents uploadés, statut, résultat) sont persistés dans
// MongoDB (Atlas en production) — voir CLAUDE.md pour la portée de
// l'exception explicite à "aucune donnée ne sort de la machine" que ça
// représente. L'inférence (VLM, LLM), elle, continue de tourner en local
// via les serveurs pointés par --vlm-url/--llm-url.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"github.com/JulianAndrieux/Jarvis/internal/collect"
	"github.com/JulianAndrieux/Jarvis/internal/news"
	"github.com/JulianAndrieux/Jarvis/internal/polymarket"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/trading"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/bbox"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/cameras"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/classify"
	"github.com/JulianAndrieux/Jarvis/internal/claudecode"
	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
	"github.com/JulianAndrieux/Jarvis/internal/deploy"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/googleauth"
	"github.com/JulianAndrieux/Jarvis/internal/llm"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/models"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/parsing"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
	"github.com/JulianAndrieux/Jarvis/internal/store"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/visual"
	"github.com/JulianAndrieux/Jarvis/internal/vlm"
	"github.com/JulianAndrieux/Jarvis/internal/watch"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
	"github.com/JulianAndrieux/Jarvis/internal/workspace"
)

//go:embed static
var staticFS embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "Adresse d'écoute HTTP")
	vlmURL := flag.String("vlm-url", "", "URL de base du serveur VLM compatible OpenAI")
	vlmModel := flag.String("vlm-model", "", "Identifiant du modèle VLM servi")
	vlmVersion := flag.String("vlm-model-version", "", "Version/quantization du modèle VLM")
	llmURL := flag.String("llm-url", "", "URL de base du serveur LLM compatible OpenAI")
	llmModel := flag.String("llm-model", "", "Identifiant du modèle LLM servi")
	llmVersion := flag.String("llm-model-version", "", "Version/quantization du modèle LLM")
	dpi := flag.Int("dpi", 200, "Résolution de rendu des pages (DPI)")
	vlmTimeout := flag.Duration("vlm-timeout", 600*time.Second, "Timeout par appel VLM")
	llmTimeout := flag.Duration("llm-timeout", 180*time.Second, "Timeout par appel LLM")
	workDir := flag.String("work-dir", "", "Répertoire des fichiers temporaires de traitement (vide = répertoire temporaire du système)")
	outDir := flag.String("out-dir", "", "Répertoire de persistance locale additionnelle des résultats (JSON par page + log de rejeu) ; vide = pas de copie locale")
	mongoURIFlag := flag.String("mongo-uri", "", "URI de connexion MongoDB (ex: Atlas) — stocke les jobs (document source, statut, résultat) ; vide = variable d'environnement MONGO_URI (préférable : une option est visible de tous dans ps)")
	mongoDB := flag.String("mongo-db", "jarvis", "Base MongoDB")
	mongoCollection := flag.String("mongo-collection", "jobs", "Collection MongoDB pour les jobs")
	moduleDir := flag.String("module-dir", "", "Racine du module Go à analyser pour le navigateur de code (vide = répertoire courant)")
	watchDir := flag.String("watch-dir", "", "Dossier surveillé pour l'ingestion automatique de PDF ; vide = désactivée")
	watchInterval := flag.Duration("watch-interval", watch.DefaultInterval, "Intervalle de sondage de --watch-dir")
	watchEnv := flag.String("watch-env", string(tenancy.Local), "Environnement auquel appartiennent les fichiers déposés dans --watch-dir : un document ingéré doit avoir un propriétaire")
	indexConcurrency := flag.Int("index-concurrency", 1, "Imports « stocker et indexer » traités simultanément (conversion + texte natif, CPU seulement, sans modèle ; 1 ou 2)")
	watchMaxBacklog := flag.Int("watch-max-backlog", 50, "Documents en attente de traitement au-delà desquels --watch-dir ne prend plus de nouveaux fichiers (ils restent dans le dossier jusqu'au passage suivant) ; 0 = sans limite")
	foldersCollection := flag.String("folders-collection", "folders", "Collection MongoDB des dossiers de la bibliothèque (onglet Documents)")
	vlmConcurrency := flag.Int("vlm-concurrency", 1, "Nombre de pages traitées en parallèle pour le VLM, par document ; 1 (défaut) = séquentiel. Le VLM (appels multimodaux) sature vite en parallèle, cf. CLAUDE.md — ne pas augmenter sans avoir revalidé sur le serveur cible")
	llmConcurrency := flag.Int("llm-concurrency", 1, "Nombre de pages traitées en parallèle pour l'extraction LLM, par document ; 1 (défaut) = séquentiel. Un contenu dense (page transcrite par le VLM) peut faire échouer le serveur llama.cpp (\"Context size has been exceeded\") au-delà de 1 en parallèle sur ce type de matériel, cf. CLAUDE.md — ne pas augmenter sans avoir revalidé sur le serveur cible")
	agentURL := flag.String("agent-url", "", "URL du serveur du modèle de l'agent des tickets (compatible OpenAI, appels d'outils) ; vide = --llm-url")
	agentModel := flag.String("agent-model", "", "Modèle de l'agent des tickets ; vide = --llm-model")
	agentToolOutput := flag.Int("agent-tool-output-chars", 3000, "Taille maximale (caractères) d'une sortie d'outil de l'agent — 3000 pour Qwen3-8B à 8k jetons ; plus pour un modèle à grand contexte")
	agentThinking := flag.Bool("agent-thinking", false, "Laisser l'agent des tickets réfléchir avant de répondre (sinon /no_think) — plus lent, meilleur sur les modèles qui en tirent parti")
	modelsFile := flag.String("models-file", "", "Profils de modèles (documents / code) que jarvisapp charge selon le travail — écrit par le lanceur (jalon 37) ; vide : les serveurs de modèles sont gérés ailleurs")
	visualReview := flag.Bool("visual-review", true, "Relecture visuelle des diffs qui touchent une page : captures avant/après jugées par le modèle de vision de l'agent (jalon 38)")
	chromePath := flag.String("chrome-path", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "Chrome, pour les captures de la relecture visuelle")
	agentReview := flag.Bool("agent-review", true, "Relecture du diff vérifié par un agent, selon les standards (onglet Agents), avant la revue humaine (jalon 36)")
	agentTemperature := flag.Float64("agent-temperature", 0, "Température de l'agent des tickets (0 : déterministe ; Qwen recommande 0,6 pour le code)")
	agentMaxTokens := flag.Int("agent-max-tokens", 2048, "Jetons générés au plus par réponse de l'agent des tickets (0 : pas de limite) — une réécriture qui s'emballe est coupée vite au lieu de saturer le contexte")
	agentContext := flag.Int("agent-context-chars", 16000, "Taille maximale (caractères) de la conversation envoyée à l'agent — à adapter au contexte du serveur (8192 jetons aujourd'hui)")
	ticketsCollection := flag.String("tickets-collection", "tickets", "Collection MongoDB des tickets")
	agentsCollection := flag.String("agents-collection", "agents", "Collection MongoDB des prompts des agents (onglet Agents)")
	notesCollection := flag.String("notes-collection", "notes", "Collection MongoDB des notes (onglet Notes)")
	tasksCollection := flag.String("tasks-collection", "tasks", "Collection MongoDB des tâches (section À faire de la page Notes)")
	projectsCollection := flag.String("projects-collection", "projects", "Collection MongoDB des projets (onglet Projets)")
	projectLinksCollection := flag.String("project-links-collection", "project_links", "Collection MongoDB des éléments rattachés aux projets")
	marketsCollection := flag.String("markets-collection", "market_watches", "Collection MongoDB des marchés Polymarket suivis (onglet Marchés)")
	tailnet := flag.Bool("tailnet-only", true, "Ne répondre qu'à Tailscale et à la machine elle-même, jamais au réseau local")
	camerasURL := flag.String("cameras-url", "http://127.0.0.1:1984", "Onglet Caméras : adresse locale de go2rtc (vide = désactivé)")
	polymarketOn := flag.Bool("polymarket", true, "Onglet Marchés : lecture de l'API publique de Polymarket (jalon 53, exception réseau n° 7) ; false = aucune requête vers Polymarket")
	polymarketGamma := flag.String("polymarket-gamma-url", polymarket.DefaultGammaURL, "API Gamma de Polymarket (marchés, recherche)")
	collectOn := flag.Bool("collect", true, "Collecte des prix à la minute et des actualités des marchés (jalon 54, exception réseau n° 8 : GDELT et flux RSS) ; sans effet si --polymarket=false")
	marketDataPrefix := flag.String("market-data-prefix", "market_", "Préfixe des collections MongoDB de la collecte (cibles, prix, actualités)")
	newsFeeds := flag.String("news-feeds", news.FormatFeedList(news.DefaultFeeds), "Flux RSS/Atom relevés (Nom=https://…, séparés par des virgules) ; vide : aucun")
	gdeltURL := flag.String("gdelt-url", news.DefaultGDELTURL, "API DOC de GDELT ; vide : GDELT non interrogé")
	collectTags := flag.String("collect-tags", strings.Join(collect.DefaultTags, ","), "Catégories Polymarket collectées (tags Gamma, séparés par des virgules)")
	collectPerTag := flag.Int("collect-per-tag", 10, "Événements les plus actifs collectés par catégorie")
	collectBackfill := flag.Duration("collect-backfill", collect.DefaultBackfill, "Profondeur de la première collecte d'un marché (prix à la minute, GDELT)")
	polymarketClob := flag.String("polymarket-clob-url", polymarket.DefaultClobURL, "API CLOB de Polymarket (carnets d'ordres)")
	polymarketData := flag.String("polymarket-data-url", polymarket.DefaultDataURL, "API data de Polymarket (historique des prix : courbes et collecte à la minute)")
	changesCollection := flag.String("changes-collection", "changes", "Collection MongoDB du journal des modifications (onglet Activité)")
	changesetCollection := flag.String("changeset-collection", "changeset", "Collection MongoDB des modifications en attente de commit (onglet Changements) ; vide = écritures directes, sans changeset")
	changesetAutoCommit := flag.Bool("changeset-auto-commit", true, "Applique les modifications en attente dès qu'elles sont enregistrées (les conflits restent sur l'onglet Changements) ; faux = commit manuel")
	mailCollection := flag.String("mail-collection", "emails", "Collection MongoDB des emails relevés (onglet Emails)")
	mailFilesCollection := flag.String("mail-files-collection", "email_files", "Collection MongoDB du contenu des pièces jointes")
	calendarConfig := flag.String("calendar-config", defaultCalendarConfig(), "Agendas ICS à lire (adresses secrètes chiffrées — fichier local 0600, rempli depuis Emails › Agenda) ; vide = aucun agenda téléchargé")
	calendarInterval := flag.Duration("calendar-interval", calendar.DefaultInterval, "Intervalle de rafraîchissement des agendas")
	// Supervision (ticket « Page admin ») : Admin › Supervision.
	monitorOn := flag.Bool("monitor", true, "Supervision de la machine (charge, disponibilité, tailles) dans Admin › Supervision")
	monitorInterval := flag.Duration("monitor-interval", 15*time.Second, "Intervalle des mesures de charge de la machine")
	availabilityFile := flag.String("availability-file", defaultAvailabilityFile(), "Journal local de disponibilité de Jarvis (0600) ; vide = en mémoire seulement")
	atlasQuotaMB := flag.Int64("atlas-quota-mb", 512, "Quota de stockage d'Atlas en Mo, pour l'espace restant (512 = palier M0 ; 0 = inconnu)")
	nvidiaSMI := flag.String("nvidia-smi", "", "Chemin de nvidia-smi (vide = recherche dans le PATH puis WSL ; none = pas de GPU supervisé)")
	mailConfig := flag.String("mail-config", defaultMailConfig(), "Configuration de la boîte mail (serveur, adresse, mot de passe d'application — fichier local 0600, jamais dans Atlas, rempli depuis l'onglet Emails) ; vide = pas de relève ni de tri")
	mailInterval := flag.Duration("mail-interval", 5*time.Minute, "Intervalle entre deux relèves de la boîte mail")
	mailDays := flag.Int("mail-days", 30, "Première relève : les emails des N derniers jours")
	agentTimeout := flag.Duration("agent-timeout", 15*time.Minute, "Délai d'un appel au modèle de l'agent — un tour qui écrit un fichier entier peut prendre plusieurs minutes sur un modèle local lent")
	claudeBin := flag.String("claude-bin", "", "Claude Code (CLI claude) pour les tickets confiés à Claude (jalon 41) ; vide = cherché sur le PATH ; introuvable = tickets au modèle local seulement")
	claudeModel := flag.String("claude-model", "", "Modèle de Claude Code pour les tickets ; vide = celui par défaut du CLI")
	claudeTimeout := flag.Duration("claude-timeout", time.Hour, "Durée maximale d'une session de Claude Code (analyse, développement ou relecture)")
	assistantOn := flag.Bool("assistant", true, "Onglet Assistant : Claude cherche et agit dans les données de Jarvis par ses outils (jalon 55, exception n° 9 : ce qu'il lit part à l'API d'Anthropic), ou un modèle local au choix de l'utilisateur ; false = désactivé ; sans effet si aucun modèle n'est disponible")
	assistantCollection := flag.String("assistant-collection", "assistant_conversations", "Collection MongoDB des conversations avec l'assistant")
	assistantTimeout := flag.Duration("assistant-timeout", assistant.DefaultTimeout, "Durée maximale d'une réponse de l'assistant")
	assistantSchedules := flag.Bool("assistant-schedules", true, "Consignes planifiées de l'assistant (résumé du matin…) : exécutées à leur heure, en arrière-plan, avec la portée de leur auteur — chacune envoie ce que l'assistant lit à l'API d'Anthropic (exception n° 9) ; false = aucune exécution ni section « Planifiées » ; sans effet sans assistant")
	assistantPreferencesCollection := flag.String("assistant-preferences-collection", "assistant_preferences", "Collection MongoDB des préférences de l'assistant (proposées par lui, retenues par l'utilisateur), par user et par environnement")
	notificationsOn := flag.Bool("notifications", true, "Notifications de fin de long travail (réponse de l'assistant, document traité, ticket, résumé planifié) : la page sonde Jarvis toutes les 15 s, aucun service de push, rien ne sort de la machine ; false = désactivées")
	notificationsCollection := flag.String("notifications-collection", "notifications", "Collection MongoDB des notifications (gardées 30 jours), par user et par environnement")
	notificationSettingsCollection := flag.String("notification-settings-collection", "notification_settings", "Collection MongoDB des réglages des notifications, par user et par environnement")
	assistantSettingsCollection := flag.String("assistant-settings-collection", "assistant_settings", "Collection MongoDB des réglages de l'assistant (validation de ses actions), par user et par environnement")
	assistantDefaultModel := flag.String("assistant-default-model", assistant.ModelClaude, "Modèle de l'assistant d'un user qui n'a rien choisi : claude, local-documents (le LLM des documents) ou local-code (le modèle de l'agent des tickets) ; indisponible : le premier proposé")
	assistantLocal := flag.Bool("assistant-local", true, "Proposer à l'utilisateur les modèles locaux pour l'assistant (rien ne sort de la machine) ; false = Claude seul")
	assistantWeb := flag.Bool("assistant-web", true, "Case « autoriser le web pour cette question » de l'assistant (Claude seulement) : WebSearch et WebFetch de Claude Code pour cette question, les recherches et pages demandées partent vers le web via Anthropic (exception n° 9) ; false = case masquée et paramètre refusé ; jamais pour une consigne planifiée")
	assistantLocalWait := flag.Duration("assistant-local-wait", 5*time.Minute, "Attente maximale de la file des modèles locaux par une réponse de l'assistant ; au-delà, une consigne planifiée est reportée et une question échoue")
	assistantSchedulesCollection := flag.String("assistant-schedules-collection", "assistant_schedules", "Collection MongoDB des consignes planifiées de l'assistant")
	ticketAgent := flag.String("ticket-default-agent", "claude", "Agent proposé par défaut à la création d'un ticket : claude ou local (local si Claude Code est introuvable)")
	ticketAutopilot := flag.Bool("ticket-autopilot", true, "Pilote automatique des tickets : plan validé sans l'utilisateur, diff déployé si la vérification et la relecture réussissent (sinon il est en échec, puis relancé)")
	ticketAutoPush := flag.Bool("ticket-auto-push", true, "Pousser main vers GitHub après chaque ticket déployé (jamais de push forcé)")
	auditTickets := flag.Bool("audit-tickets", true, "Au démarrage, créer et lancer un ticket par ligne du plan de remédiation de l'audit (une seule fois par ligne)")
	auditDoc := flag.String("audit-doc", projectinfo.AuditPath, "Document d'audit sécurité et qualité, relatif à la racine du module")
	securityAudit := flag.Bool("security-audit", true, "Agent sécurité : Claude Code audite main (lecture seule, instantané git) si main a changé, ouvre un ticket par faille et notifie les critiques ; sans effet sans Claude Code")
	securityAuditInterval := flag.Duration("security-audit-interval", time.Hour, "Intervalle des réveils de l'agent sécurité (un audit seulement si main a changé)")
	securityAuditMaxAge := flag.Duration("security-audit-max-age", 24*time.Hour, "Audit complet du dépôt par l'agent sécurité au moins aussi souvent")
	securityAuditMaxTickets := flag.Int("security-audit-max-tickets", secaudit.DefaultMaxTickets, "Tickets non critiques ouverts par l'agent sécurité à chaque audit, au plus (les critiques le sont toujours)")
	securityAuditState := flag.String("security-audit-state", defaultSecurityAuditState(), "État de l'agent sécurité (dernier commit audité, constats) — fichier local 0600 ; vide = en mémoire, chaque redémarrage refait un audit complet")
	ticketPickup := flag.Duration("ticket-pickup", 5*time.Minute, "Intervalle de la relève des tickets en brouillon (analyse lancée d'elle-même, un ticket à la fois) ; 0 = désactivée")
	ticketAutoRetry := flag.Int("ticket-auto-retry", 2, "Relances automatiques d'un ticket en échec (par la relève, un ticket à la fois ; budget rendu quand un nouveau plan est proposé) ; 0 = désactivées")
	ticketRetryDelay := flag.Duration("ticket-retry-delay", 10*time.Minute, "Délai avant la relance automatique d'un ticket en échec, doublé à chaque relance")
	agentDev := flag.Bool("agent-dev", true, "Développement automatique des tickets au plan validé (copie de travail git isolée, vérification complète, diff à relire)")
	worktreesDir := flag.String("worktrees-dir", "", "Dossier des copies de travail des tickets ; vide = ~/.jarvis/worktrees")
	deployOn := flag.Bool("deploy", true, "Déploiement des tickets au diff accepté : fusion vérifiée dans main, essai à blanc, redémarrage sur la nouvelle version (nécessite --agent-dev)")
	publicURL := flag.String("public-url", "", "Adresse HTTPS publique (proxy TLS local : Tailscale Serve…) par laquelle l'application est aussi atteinte, depuis l'iPhone par exemple ; vide = désactivé. L'écoute reste sur --addr. Exige l'authentification (cf. docs/iphone.md)")
	allowedHosts := flag.String("allowed-hosts", "", "Noms d'hôte acceptés en plus de localhost, des adresses IP de la machine et de Tailscale, de --public-url et du nom de la machine (séparés par des virgules, ex. nom MagicDNS) ; tout autre en-tête Host reçoit 421 (protection contre le rebinding DNS)")
	authConfig := flag.String("auth-config", defaultAuthConfig(), "Fournisseur d'identité (client OAuth Google + propriétaire de l'instance) — fichier local 0600, jamais une option de ligne de commande (un secret en argument est lisible dans ps) ; fichier absent = authentification désactivée, comportement mono-utilisateur d'avant le jalon 45")
	accountsPrefix := flag.String("accounts-prefix", "accounts_", "Préfixe des collections MongoDB des comptes (users, envs, memberships, sessions)")
	deployMarker := flag.String("deploy-marker", "", "Marqueur du déploiement en attente de confirmation ; vide = ~/.jarvis/deploy.json (le lanceur lit le même)")
	mongoLocalFlag := flag.String("mongo-local-uri", "", "URI de la base MongoDB locale du serveur (replica set, cf. docs/base-locale.md), utilisée en priorité, Atlas devenant sa réplique (jalon 57) ; vide = variable MONGO_LOCAL_URI ; vide aussi = Atlas seul")
	dbSync := flag.Bool("db-sync", true, "Réplication base locale → Atlas (change streams) et resynchronisation après un repli ; sans effet sans base locale")
	dbLocalOnly := flag.String("db-local-only", "jobs,jobs_files.files,jobs_files.chunks", "Collections gardées dans la base locale, jamais envoyées à Atlas (les documents : trop gros pour lui) ; sans effet sans base locale")
	dbFallbackMarker := flag.String("db-fallback-marker", "", "Marqueur d'un repli sur Atlas (base locale injoignable au démarrage) ; vide = ~/.jarvis/db-fallback.json")
	backupOn := flag.Bool("backup", true, "Sauvegarde quotidienne de la base en service (mongodump, archive compressée)")
	backupDir := flag.String("backup-dir", "", "Dossier des sauvegardes ; vide = ~/.jarvis/backups")
	backupTime := flag.String("backup-time", "22:00", "Heure de la sauvegarde quotidienne (HH:MM, heure locale du serveur) ; un créneau manqué est rattrapé au démarrage")
	backupKeep := flag.Int("backup-keep", backup.DefaultKeep, "Sauvegardes gardées sur le serveur")
	backupLight := flag.String("backup-light-skip", "jobs_files.files,jobs_files.chunks", "Collections absentes de la sauvegarde quotidienne (les fichiers des documents), présentes dans la sauvegarde complète")
	backupFullDays := flag.Int("backup-full-days", 7, "Jours entre deux sauvegardes complètes, fichiers compris (dossier complet/) ; 0 = désactivées, la quotidienne contient alors tout")
	backupFullKeep := flag.Int("backup-full-keep", 2, "Sauvegardes complètes gardées sur le serveur")
	backupUpload := flag.String("backup-upload-cmd", "", "Commande d'envoi de chaque sauvegarde vers un service cloud, lancée sans shell ({file} : chemin de l'archive, {name} : son nom), ex. rclone copyto {file} remote:jarvis/{name} — exception n° 10 ; vide = rien ne part")
	mongodumpBin := flag.String("mongodump-bin", "", "mongodump (paquet mongodb-database-tools) ; vide = cherché sur le PATH")
	var sbFlags sandboxFlags
	flag.StringVar(&sbFlags.Mode, "sandbox", "auto", "Bac à sable bubblewrap du code des tickets (vérification, essai à blanc, relecture visuelle, sessions de Claude Code) et des conversions de fichiers (audit SEC-17, SEC-13) : auto (si bwrap fonctionne, sinon un avertissement), on (refuse de démarrer sans), off")
	flag.StringVar(&sbFlags.Bwrap, "bwrap", "bwrap", "Binaire bubblewrap (paquet bubblewrap)")
	flag.StringVar(&sbFlags.Hide, "sandbox-hide", "", "Chemins absolus masqués en plus dans le bac à sable (séparés par des virgules) — ~/.jarvis, ~/.ssh, ~/.claude… le sont déjà")
	flag.StringVar(&sbFlags.GoCache, "sandbox-gocache", "", "Cache Go dédié au code des tickets dans le bac à sable ; vide = ~/.cache/jarvis-sandbox/go-build")
	flag.Parse()

	if *vlmURL == "" || *vlmModel == "" {
		log.Fatal("jarvisapp: --vlm-url et --vlm-model sont requis")
	}
	if *llmURL == "" || *llmModel == "" {
		log.Fatal("jarvisapp: --llm-url et --llm-model sont requis")
	}
	mongoConn := mongoURI(*mongoURIFlag, os.Getenv)
	if mongoConn == "" {
		log.Fatal("jarvisapp: MONGO_URI (ou --mongo-uri) est requis (les jobs sont persistés dans MongoDB)")
	}
	// Arrêt propre (audit SEC-07, QUA-03) : contexte racine annulé sur
	// SIGTERM/SIGINT et avant le redémarrage d'un déploiement ; les boucles
	// de fond passent par lc.Go et sont attendues 10 s au plus.
	lc := newLifecycle(context.Background(), lifecycleConfig{Logf: log.Printf})
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	lc.HandleSignals(sigCh)
	// Base locale prioritaire, Atlas en réplique, sauvegarde du soir
	// (jalon 57). Choisie avant tout store : chacun reçoit l'URI retenue.
	atlasConn := mongoConn
	localConn := mongoLocalURI(*mongoLocalFlag, os.Getenv)
	home, _ := os.UserHomeDir()
	tightenJarvisDir(home, log.Printf) // SEC-11, avant le lien de secours
	sb, err := setupSandbox(lc.Context(), sbFlags, home)
	if err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
	log.Printf("jarvisapp: %s", sb.Message)
	if *dbFallbackMarker == "" {
		*dbFallbackMarker = filepath.Join(home, ".jarvis", "db-fallback.json")
	}
	marker := dbsync.FallbackMarker{Path: *dbFallbackMarker}
	dbCtx, cancelDB := context.WithTimeout(context.Background(), 90*time.Second)
	choice, err := resolveDatabase(dbCtx, dbConfig{AtlasURI: atlasConn, LocalURI: localConn, Sync: *dbSync, Marker: marker},
		patientPing(pingMongo, localConn, time.Minute, 2*time.Second), loadSyncState(localConn, *mongoDB))
	cancelDB()
	if err != nil {
		log.Fatalf("jarvisapp: base de données : %v", err)
	}
	mongoConn = choice.URI
	switch {
	case choice.Local && choice.Plan.StartReplication:
		log.Printf("jarvisapp: base : locale, Atlas en réplique")
	case choice.Local:
		log.Printf("jarvisapp: base : locale (réplication vers Atlas inactive)")
	case choice.Fallback:
		log.Printf("jarvisapp: ATTENTION — base locale injoignable (%v) : Atlas utilisé, réplication coupée ; la base locale sera resynchronisée depuis Atlas au prochain démarrage où elle répondra", choice.LocalErr)
	default:
		log.Printf("jarvisapp: base : Atlas (pas de base locale configurée)")
	}
	localOnly := splitNames(*dbLocalOnly)
	var backups, fullBackups *backup.Service
	if *backupOn {
		hour, minute, err := backup.ParseClock(*backupTime)
		if err != nil {
			log.Fatalf("jarvisapp: --backup-time : %v", err)
		}
		dir := *backupDir
		if dir == "" {
			dir = filepath.Join(home, ".jarvis", "backups")
		}
		var lightSkip []string
		if *backupFullDays > 0 {
			lightSkip = splitNames(*backupLight)
		}
		// La base en service est celle qu'on sauvegarde (Atlas pendant un repli).
		backups, err = newBackupService(mongoConn, *mongoDB, dir, lightSkip, *backupKeep, hour, minute, *mongodumpBin, *backupUpload, log.Printf)
		if err != nil {
			log.Printf("jarvisapp: ATTENTION — sauvegardes désactivées : %v", err)
			backups = nil
		} else if *backupFullDays > 0 {
			// Une heure plus tard : jamais deux mongodump de front.
			fullBackups, err = newBackupService(mongoConn, *mongoDB, filepath.Join(dir, "complet"), nil, *backupFullKeep, (hour+1)%24, minute, *mongodumpBin, "", log.Printf)
			if err != nil {
				log.Printf("jarvisapp: ATTENTION — sauvegardes complètes désactivées : %v", err)
				fullBackups = nil
			} else {
				fullBackups.EveryDays = *backupFullDays
			}
		}
	}
	if choice.Plan.SeedFromAtlas {
		var backupNow func(context.Context) (backup.Result, error)
		if backups != nil {
			backupNow = backups.RunOnce
		}
		if err := seedLocal(context.Background(), atlasConn, localConn, *mongoDB, localOnly, choice.Plan, backupNow, log.Printf); err != nil {
			log.Fatalf("jarvisapp: initialisation de la base locale depuis Atlas : %v (rien n'est supprimé d'Atlas ; relancer reprend la copie)", err)
		}
	}
	if choice.Plan.RemoveFallbackMarker {
		if err := marker.Remove(); err != nil {
			log.Printf("jarvisapp: marqueur de repli %s : %v", marker.Path, err)
		}
	}
	var replicator *dbsync.Replicator
	if choice.Plan.StartReplication {
		replicator, err = startReplication(localConn, atlasConn, *mongoDB, localOnly, log.Printf)
		if err != nil {
			log.Printf("jarvisapp: ATTENTION — réplication vers Atlas : %v", err)
		} else {
			r := replicator
			lc.Go("réplication", func(ctx context.Context) { r.Run(ctx) })
		}
	}
	if fullBackups != nil {
		lc.Go("sauvegarde complète", fullBackups.Run)
		log.Printf("jarvisapp: sauvegarde complète tous les %d jours dans %s (%d gardées)", *backupFullDays, fullBackups.Dir, fullBackups.Keep)
	}
	if backups != nil {
		lc.Go("sauvegarde", backups.Run)
		upload := "envoi non configuré"
		if backups.Uploader != nil {
			upload = "envoi configuré"
		}
		log.Printf("jarvisapp: sauvegarde quotidienne à %s dans %s (%d gardées, %s)", *backupTime, backups.Dir, backups.Keep, upload)
	}

	if *agentURL == "" {
		*agentURL = *llmURL
	}
	if *agentModel == "" {
		*agentModel = *llmModel
	}

	// Onglet Agents : le prompt en vigueur de chaque agent, modifiable
	// depuis l'interface et relu à chaque appel.
	agentsCtx, cancelAgents := context.WithTimeout(context.Background(), 10*time.Second)
	agentStore, err := agents.NewMongoStore(agentsCtx, mongoConn, *mongoDB, *agentsCollection)
	if err != nil {
		log.Fatalf("jarvisapp: agents : %v", err)
	}
	agentRegistry, err := agents.NewRegistry(agentsCtx, agentStore, agents.Defaults(agents.Models{
		Documents: strings.TrimSpace(*llmModel + " " + *llmVersion),
		Tickets:   *agentModel,
	}))
	cancelAgents()
	if err != nil {
		log.Fatalf("jarvisapp: agents : %v", err)
	}

	// Notes et tâches (jalon 32), dans Atlas comme les documents
	// (décision de l'utilisateur).
	notesCtx, cancelNotes := context.WithTimeout(context.Background(), 10*time.Second)
	notesStore, err := notes.NewMongoStore(notesCtx, mongoConn, *mongoDB, *notesCollection, *tasksCollection)
	cancelNotes()
	if err != nil {
		log.Fatalf("jarvisapp: notes : %v", err)
	}
	// Projets (ticket « Projets »), stockés comme les notes.
	projCtx, cancelProj := context.WithTimeout(context.Background(), 10*time.Second)
	projectStore, err := projects.NewMongoStore(projCtx, mongoConn, *mongoDB, *projectsCollection, *projectLinksCollection)
	if err == nil {
		if ierr := projectStore.EnsureIndexes(projCtx); ierr != nil {
			log.Printf("jarvisapp: projets : index : %v", ierr)
		}
	}
	cancelProj()
	if err != nil {
		log.Fatalf("jarvisapp: projets : %v", err)
	}
	// Marchés suivis (jalon 53), dans Atlas par environnement (décision de
	// l'utilisateur).
	tradingCtx, cancelTrading := context.WithTimeout(context.Background(), 10*time.Second)
	tradingStore, err := trading.NewMongoStore(tradingCtx, mongoConn, *mongoDB, *marketsCollection)
	cancelTrading()
	if err != nil {
		log.Fatalf("jarvisapp: marchés : %v", err)
	}
	// Emails (jalon 39), copiés dans Atlas (décision de l'utilisateur).
	mailCtx, cancelMail := context.WithTimeout(context.Background(), 10*time.Second)
	mailStore, err := mail.NewMongoStore(mailCtx, mongoConn, *mongoDB, *mailCollection, *mailFilesCollection)
	cancelMail()
	if err != nil {
		log.Fatalf("jarvisapp: emails : %v", err)
	}

	// Journal des modifications faites par les humains (jalon 46) :
	// append-only, cloisonné par environnement. Un échec d'écriture ne
	// défait jamais la modification qu'il décrit — il est seulement
	// journalisé.
	journalCtx, cancelJournal := context.WithTimeout(context.Background(), 10*time.Second)
	journal, err := changes.NewMongoJournal(journalCtx, mongoConn, *mongoDB, *changesCollection)
	cancelJournal()
	if err != nil {
		log.Fatalf("jarvisapp: journal des modifications : %v", err)
	}
	recorder := &changes.Recorder{Journal: journal, Logf: log.Printf}

	// Changeset (jalon 48) : les modifications d'un humain attendent son
	// commit, invisibles des autres. Le travail de fond, lui, écrit
	// toujours directement — il n'a pas de session.
	var changeset changes.ChangesetStore
	var stager *changes.Stager
	if *changesetCollection != "" {
		csCtx, cancelCS := context.WithTimeout(context.Background(), 10*time.Second)
		cs, err := changes.NewMongoChangesetStore(csCtx, mongoConn, *mongoDB, *changesetCollection)
		cancelCS()
		if err != nil {
			log.Fatalf("jarvisapp: changeset : %v", err)
		}
		changeset, stager = cs, &changes.Stager{Store: cs}
		if *changesetAutoCommit {
			log.Printf("jarvisapp: changeset activé, commit automatique (seuls les conflits attendent)")
		} else {
			log.Printf("jarvisapp: changeset activé (les modifications attendent un commit)")
		}
	} else {
		log.Printf("jarvisapp: changeset désactivé (écritures directes)")
	}

	registry := doctype.NewDefaultRegistry()

	llmClient := llm.HTTPClient{
		BaseURL:      *llmURL,
		Model:        *llmModel,
		ModelVersion: *llmVersion,
		HTTP:         &http.Client{Timeout: *llmTimeout},
		// Voir cmd/jarvis/process.go et CLAUDE.md (jalon 10 finding 4
		// / jalon 11) : Qwen3 peut sinon générer un nombre de tokens
		// très variable sur du contenu ambigu.
		DisableThinking: true,
	}

	runner := pipeline.Pipeline{
		TextExtractor: triage.PdftotextExtractor{Sandbox: sb.SB},
		Renderer:      parsing.PdftoppmRenderer{Sandbox: sb.SB},
		BBox:          bbox.PdftotextBBoxExtractor{Sandbox: sb.SB},
		VLM: vlm.HTTPClient{
			BaseURL:      *vlmURL,
			Model:        *vlmModel,
			ModelVersion: *vlmVersion,
			HTTP:         &http.Client{Timeout: *vlmTimeout},
		},
		DPI: *dpi,
		LLM: llmClient,
		// Classifier réutilise le même LLM d'extraction (aucun nouveau
		// modèle choisi) pour déterminer automatiquement le type de
		// document à l'upload — voir CLAUDE.md, "Upload : classification
		// automatique".
		Classifier:       classify.LLMClassifier{Client: llmClient, Prompt: agentRegistry.PromptFunc(agents.Classification)},
		ExtractionPrompt: agentRegistry.PromptFunc(agents.Extraction),
		Registry:         registry,
		// Jalon 21 puis correction (voir CLAUDE.md) : VLM et extraction LLM
		// ont chacun leur propre borne de parallélisme — le VLM (appels
		// multimodaux) sature vite en parallèle sur ce matériel, l'extraction
		// LLM (texte) reste sûre et bénéfique en parallèle.
		VLMConcurrency: *vlmConcurrency,
		LLMConcurrency: *llmConcurrency,
	}

	connectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	jobStore, err := webapp.NewMongoStore(connectCtx, mongoConn, *mongoDB, *mongoCollection)
	if err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}

	// Ticket "Ajouter commentaire sur document" : chaque document existant
	// reçoit un commentaire vide. Idempotent, donc sans risque à chaque
	// démarrage ; un échec n'empêche pas l'application de servir.
	if n, err := jobStore.MigrateComments(context.Background()); err != nil {
		log.Printf("jarvisapp: migration des commentaires : %v", err)
	} else if n > 0 {
		log.Printf("jarvisapp: %d document(s) ont reçu un commentaire vide", n)
	}

	// Cloisonnement par environnement : les documents, notes, tâches et
	// emails d'avant reçoivent l'environnement de cette installation.
	// Idempotent — après la transition, ne trouve plus rien. Puis on
	// compte ce qui reste sans environnement : toutes les requêtes
	// filtrant sur env_id, un enregistrement non estampillé ne
	// remonterait dans aucune liste, et il vaut mieux le dire que le
	// laisser disparaître en silence.
	migrateTenancy(context.Background(), tenancy.Local, map[string]envMigrator{
		"documents":    jobStore,
		"notes/tâches": notesStore,
		"emails":       mailStore,
	})

	// Dossiers de la bibliothèque : index (unicité d'un nom parmi ses
	// frères, doublons par empreinte) posés à chaque démarrage, idempotents ;
	// un échec se dit sans empêcher de servir.
	folderStore := webapp.NewMongoFolderStore(jobStore.Database(), *foldersCollection)
	if err := folderStore.EnsureIndexes(context.Background()); err != nil {
		log.Printf("jarvisapp: index des dossiers : %v", err)
	}
	if err := jobStore.EnsureIndexes(context.Background()); err != nil {
		log.Printf("jarvisapp: index des documents : %v", err)
	}

	jobs := webapp.NewJobManager(jobStore, runner)
	// Abonnés à la fin d'un traitement : OnFinish posé ici, avant tout
	// traitement (RecoverOrphaned en relance), les abonnés ajoutés ensuite.
	jobHooks := &jobFinishHooks{}
	jobs.OnFinish = jobHooks.Call
	jobs.Folders = folderStore
	jobs.Changes = recorder
	jobs.Staged, jobs.Stager = changeset, stager
	jobs.Renderer = parsing.PdftoppmRenderer{Sandbox: sb.SB}
	// Jalon 25 : conversion locale des fichiers non-PDF (LibreOffice ;
	// images : sips sur macOS, Go ailleurs). Sans LibreOffice, ces fichiers échouent avec un message
	// explicite — signalé dès le démarrage.
	jobs.Converter = &formats.LocalConverter{Sandbox: sb.SB}
	if _, err := exec.LookPath("soffice"); err != nil {
		log.Printf("jarvisapp: ATTENTION — soffice (LibreOffice) introuvable : Word, Excel, PowerPoint, CSV et texte ne pourront pas être convertis (Linux : sudo apt install libreoffice ; macOS : brew install --cask libreoffice)")
	}
	if projectinfo.BinaryCheck("sips", "heif-convert")(context.Background()).Health != projectinfo.Up {
		log.Printf("jarvisapp: ATTENTION — décodeur HEIC introuvable : les photos d'iPhone ne pourront pas être converties (sudo apt install libheif-examples)")
	}
	jobs.WorkDir = *workDir
	if *outDir != "" {
		jobHooks.Add(persistJobLocally(*outDir))
	}
	// Import en masse « stocker et indexer » : triage seul (texte natif),
	// jamais de modèle ; sa propre file et sa propre instance LibreOffice
	// (le convertisseur sérialise ses conversions — un document importé à la
	// main n'attend pas derrière des milliers de fichiers).
	jobs.Indexer = runner
	jobs.IndexConverter = &formats.LocalConverter{ProfileDir: filepath.Join(os.TempDir(), "jarvis-libreoffice-bulk"), Sandbox: sb.SB}
	jobs.IndexConcurrency = *indexConcurrency

	// Notifications : un flux d'événements par user, sondé par la page.
	// Construit avant toute reprise de travail, pour que les crochets soient
	// en place (un traitement relancé au démarrage n'a pas de demandeur et
	// ne notifie pas, voulu).
	var notifier *notify.Service
	if *notificationsOn {
		nCtx, cancelN := context.WithTimeout(context.Background(), 10*time.Second)
		nStore, err := notify.NewMongoStore(nCtx, mongoConn, *mongoDB, *notificationsCollection, *notificationSettingsCollection)
		if err != nil {
			cancelN()
			log.Fatalf("jarvisapp: notifications : %v", err)
		}
		if err := nStore.EnsureIndexes(nCtx); err != nil {
			log.Printf("jarvisapp: index des notifications : %v", err)
		}
		cancelN()
		notifier = &notify.Service{Store: nStore, Log: log.Printf, DefaultScope: tenancy.LocalScope()}
		jobs.OnProcessed = documentNotifier(notifier)
	} else {
		log.Printf("jarvisapp: notifications désactivées (--notifications=false)")
	}

	// Tout job encore "pending"/"running" ici appartenait forcément à un
	// process précédent (ce process vient de démarrer) — il ne peut par
	// construction jamais aboutir, cf. CLAUDE.md jalon 20 (incident réel
	// : un job restait bloqué "running" pour toujours après un
	// redémarrage pendant son traitement). Les indexations de l'import en
	// masse, elles, sont relancées (sans modèle : la Gate, posée plus loin,
	// ne les concerne pas).
	if n, err := jobs.RecoverOrphaned(context.Background()); err != nil {
		log.Printf("jarvisapp: récupération des jobs orphelins : %v", err)
	} else if n > 0 {
		log.Printf("jarvisapp: %d job(s) laissé(s) en cours par un précédent démarrage, marqué(s) en échec", n)
	}

	if *watchDir != "" {
		w := &watch.Watcher{
			Dir:      *watchDir,
			Interval: *watchInterval,
			OnFile: func(ctx context.Context, relDir, filename string, content []byte) error {
				// Portée explicite : un fichier déposé dans un dossier n'a
				// pas de session, mais il a un environnement — sans lui, il
				// n'appartiendrait à personne. Son sous-dossier devient son
				// dossier dans la bibliothèque.
				ctx = tenancy.WithScope(ctx, tenancy.System(tenancy.EnvID(*watchEnv)))
				res, err := jobs.SubmitFile(ctx, webapp.Submission{Filename: filename, Content: content, Folder: "/" + relDir})
				if err != nil {
					return err
				}
				if res.Duplicate {
					return fmt.Errorf("%w dans %s", watch.ErrDuplicate, res.Path)
				}
				return nil
			},
			Backlog: func(ctx context.Context) (int, error) {
				ctx = tenancy.WithScope(ctx, tenancy.System(tenancy.EnvID(*watchEnv)))
				// Les indexations d'un import en masse (file séparée, sans
				// modèle) n'arrêtent pas le dossier surveillé.
				return jobs.Count(ctx, webapp.ListQuery{Status: webapp.StatusPending, ExcludeIndexOnly: true})
			},
			MaxBacklog: *watchMaxBacklog,
			Logf:       log.Printf,
		}
		lc.Go("dossier surveillé", func(ctx context.Context) {
			if err := w.Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("jarvisapp: watcher arrêté: %v", err)
			}
		})
		log.Printf("jarvisapp: ingestion automatique depuis %s (toutes les %s)", *watchDir, *watchInterval)
	}

	dir := *moduleDir
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			log.Fatalf("jarvisapp: répertoire courant : %v", err)
		}
		dir = wd
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		log.Fatalf("jarvisapp: chemin absolu de %s : %v", dir, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		log.Fatalf("jarvisapp: pas de go.mod dans %s (--module-dir doit pointer sur la racine du module) : %v", dir, err)
	}

	// Tickets et agent d'analyse (jalons 26-27). L'agent partage la file
	// des documents : les modèles locaux ne sont jamais sollicités par
	// les deux en même temps (cf. jalon 21 bis).
	modelGate := gate.New(1)
	var modelProfiles map[string][]models.Server
	if *modelsFile != "" {
		mc, err := models.LoadConfig(*modelsFile)
		if err != nil {
			log.Fatalf("jarvisapp: %v", err)
		}
		modelProfiles = mc.Profiles
		switcher := &models.Switcher{Config: mc, Runner: models.ProcessRunner{Binary: mc.Binary, LogDir: mc.LogDir}, Log: log.Printf}
		modelGate.Switch = switcher.Use
		// Au démarrage, les modèles de documents (l'usage courant), à son
		// tour dans la file : jamais pendant un ticket.
		lc.Go("modèles de documents", func(ctx context.Context) {
			release, err := modelGate.AcquireFair(ctx, gate.Documents, tenancy.Local)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("jarvisapp: modèles de documents : %v", err)
				}
				return
			}
			release()
			log.Printf("jarvisapp: modèles de documents prêts")
		})
		log.Printf("jarvisapp: bascule des modèles activée (%s)", *modelsFile)
	}
	jobs.Gate = modelGate
	// Emails : relève périodique, tri par le LLM des documents dans la
	// file des modèles (profil documents).
	secretKey, err := secretbox.LoadOrCreateKey(defaultSecretKey())
	if err != nil {
		log.Fatalf("jarvisapp: clé de chiffrement locale : %v", err)
	}
	mailService := &mail.Service{
		Key:   secretKey,
		Store: mailStore,
		// Archivage et « payé » faits par l'assistant en mode validation :
		// mis en attente (SEC-12). nil sans changeset.
		Stager: stager,
		Syncer: &mail.Syncer{Store: mailStore, Connect: mail.ConnectIMAP, Days: *mailDays},
		// Brouillons de réponse : connexion à part de la relève (qui reste
		// en EXAMINE), APPEND dans le dossier \Drafts ; jamais d'envoi.
		ConnectDrafts: mail.ConnectDrafts,
		Triager:       &mail.Triager{LLM: llmClient, Model: *llmModel, Prompt: agentRegistry.PromptFunc(agents.MailTriage)},
		// Paiements : après le tri, même LLM et même file ; texte des PDF
		// joints par pdftotext (couche texte seulement, jamais le VLM).
		Payments: &mail.PaymentAnalyzer{
			LLM: llmClient, Model: *llmModel, Prompt: agentRegistry.PromptFunc(agents.MailPayment),
			PDFText: triage.PdftotextExtractor{Sandbox: sb.SB}, WorkDir: *workDir,
		},
		Acquire: func(ctx context.Context) (func(), error) {
			// Le tri des emails appartient à un environnement, comme les
			// documents : même file équitable.
			scope, _ := tenancy.FromContext(ctx)
			env := scope.Env
			if env == "" {
				env = tenancy.Local
			}
			return modelGate.AcquireFair(ctx, gate.Documents, env)
		},
		ConfigPath: *mailConfig,
		Interval:   *mailInterval,
		Log:        log.Printf,
	}
	if *mailConfig != "" {
		lc.Go("emails", mailService.Run)
		log.Printf("jarvisapp: emails : relève toutes les %s (configuration %s)", *mailInterval, *mailConfig)
	} else {
		log.Printf("jarvisapp: emails : relève désactivée (--mail-config vide)")
	}
	// Agendas ICS : téléchargés (GET https) et gardés en mémoire seulement.
	var calendarService *calendar.Service
	if *calendarConfig != "" {
		calendarService = &calendar.Service{ConfigPath: *calendarConfig, Key: secretKey, Interval: *calendarInterval, Log: log.Printf}
		lc.Go("agenda", calendarService.Run)
		log.Printf("jarvisapp: agenda : rafraîchi toutes les %s (configuration %s)", *calendarInterval, *calendarConfig)
	} else {
		log.Printf("jarvisapp: agenda : désactivé (--calendar-config vide)")
	}
	ticketsCtx, cancelTickets := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelTickets()
	ticketStore, err := tickets.NewMongoStore(ticketsCtx, mongoConn, *mongoDB, *ticketsCollection)
	if err != nil {
		log.Fatalf("jarvisapp: tickets : %v", err)
	}
	claudeMD, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	// Contexte donné aux agents des tickets : le début de CLAUDE.md et la
	// carte des paquets (où vit quoi). Le prompt système entier doit
	// laisser de la place à la conversation (--agent-context-chars).
	brief := agent.ProjectBrief(string(claudeMD), 2500)
	codeMap := agent.PackageMap(dir, 3000)
	// Limite d'usage de Claude : une seule pause, vue par les tickets,
	// l'assistant, la barre latérale et la page Assistant.
	claudeLimits := &usagelimit.Tracker{}
	ticketManager := &tickets.Manager{
		Limits: claudeLimits,
		Store:  ticketStore,
		Gate:   modelGate,
		Analyst: &agent.Analyzer{
			Model:           agent.HTTPModel{BaseURL: *agentURL, Model: *agentModel, HTTP: &http.Client{Timeout: *agentTimeout}, MaxTokens: *agentMaxTokens, Temperature: *agentTemperature},
			Tools:           agent.Tools{Root: dir},
			ProjectBrief:    brief,
			CodeMap:         codeMap,
			ContextChars:    *agentContext,
			ToolOutputChars: *agentToolOutput,
			DisableThinking: !*agentThinking,
			Instructions:    agentRegistry.PromptFunc(agents.Analysis),
		},
	}
	// Développement (jalon 28) : copie de travail git isolée par ticket,
	// vérification finale refaite par Jarvis.
	var wtRoot string
	var git workspace.Manager // copies de travail et opérations git des tickets
	if *agentDev {
		wtRoot = *worktreesDir
		if wtRoot == "" {
			home, _ := os.UserHomeDir()
			wtRoot = filepath.Join(home, ".jarvis", "worktrees")
		}
		checker := workspace.Checker{Timeout: 10 * time.Minute, Sandbox: sb.SB, GoCache: sb.GoCache}
		git = workspace.Manager{Repo: dir, Root: wtRoot}
		ticketManager.Workspace = git
		ticketManager.Verifier = checker
		ticketManager.Developer = &agent.Developer{
			Model:           agent.HTTPModel{BaseURL: *agentURL, Model: *agentModel, HTTP: &http.Client{Timeout: *agentTimeout}, MaxTokens: *agentMaxTokens, Temperature: *agentTemperature},
			Checker:         checker,
			ProjectBrief:    brief,
			CodeMap:         codeMap,
			ContextChars:    *agentContext,
			ToolOutputChars: *agentToolOutput,
			DisableThinking: !*agentThinking,
			Instructions:    agentRegistry.PromptFunc(agents.Development),
			Temperature:     *agentTemperature,
		}
		if *agentReview {
			// Même modèle, température 0 : un verdict stable.
			codeReviewer := &agent.Reviewer{
				Model:           agent.HTTPModel{BaseURL: *agentURL, Model: *agentModel, HTTP: &http.Client{Timeout: *agentTimeout}, MaxTokens: *agentMaxTokens},
				ProjectBrief:    brief,
				CodeMap:         codeMap,
				ContextChars:    *agentContext,
				ToolOutputChars: *agentToolOutput,
				DisableThinking: !*agentThinking,
				Instructions:    agentRegistry.PromptFunc(agents.Review),
			}
			reviewers := tickets.MultiReviewer{codeReviewer}
			if _, err := os.Stat(*chromePath); *visualReview && err == nil {
				self, _ := os.Executable()
				reviewers = append(reviewers, &visual.Reviewer{
					Build:        deploy.GoBuild,
					Launch:       launchIsolated(*mongoCollection, *ticketsCollection, sb),
					BeforeBinary: self,
					Capturer:     visual.Chrome{Path: *chromePath},
					Judge:        visual.VisionJudge{BaseURL: *agentURL, Model: *agentModel, HTTP: &http.Client{Timeout: *agentTimeout}},
				})
				log.Printf("jarvisapp: relecture visuelle activée (captures avant/après)")
			} else if *visualReview {
				log.Printf("jarvisapp: relecture visuelle désactivée : Chrome introuvable (%s)", *chromePath)
			}
			ticketManager.Reviewer = reviewers
			log.Printf("jarvisapp: relecture des diffs activée")
		}
		log.Printf("jarvisapp: développement des tickets activé (copies de travail : %s)", wtRoot)
	}
	// Déploiement (jalon 30) : au diff accepté, fusion vérifiée dans main,
	// essai à blanc, puis remplacement du processus par la nouvelle version.
	if *deployMarker == "" {
		*deployMarker = filepath.Join(home, ".jarvis", "deploy.json")
	}
	if *agentDev && *deployOn {
		binary, err := os.Executable()
		if err == nil {
			binary, err = filepath.EvalSymlinks(binary)
		}
		if err != nil {
			log.Fatalf("jarvisapp: chemin du binaire en service : %v", err)
		}
		ticketManager.Deployer = deploy.Deployer{
			Git:        git,
			Verifier:   ticketManager.Verifier,
			Binary:     binary,
			MarkerPath: *deployMarker,
			Smoke:      smokeTest(*mongoCollection, *ticketsCollection, sb),
			// Arrêt propre avant syscall.Exec (audit QUA-03).
			Restart: lc.Restarter(deploy.Exec),
		}
		ticketManager.Busy = busyReason(jobs, ticketManager)
		ticketManager.Pusher, ticketManager.AutoPush = git, *ticketAutoPush
		log.Printf("jarvisapp: déploiement des tickets activé (binaire %s)", binary)
	}
	log.Printf("jarvisapp: agent des tickets -> %s (%s)", *agentURL, *agentModel)
	// Claude Code (jalon 41) : mêmes étapes, même vérification par Jarvis,
	// mais le travail d'agent part à Claude plutôt qu'au modèle local.
	var secAudit *secaudit.Service
	if bin, err := findClaude(*claudeBin); err == nil {
		cli := claudecode.CLI{Binary: bin, Model: *claudeModel, Timeout: *claudeTimeout, Limits: claudeLimits, Sandbox: sb.SB, GoCache: sb.GoCache}
		snapRoot := *worktreesDir
		if snapRoot == "" {
			home, _ := os.UserHomeDir()
			snapRoot = filepath.Join(home, ".jarvis", "worktrees")
		}
		snapshots := workspace.Manager{Repo: dir, Root: snapRoot}
		set := &tickets.AgentSet{Analyst: claudecode.Analyst{Runner: cli, Snapshot: snapshots.Snapshot}}
		if ticketManager.Developer != nil {
			set.Developer = claudecode.Developer{Runner: cli}
			if ticketManager.Reviewer != nil {
				set.Reviewer = claudecode.Reviewer{Runner: cli}
			}
		}
		ticketManager.Claude = set
		ticketManager.DefaultAgent = tickets.AgentKind(*ticketAgent)
		log.Printf("jarvisapp: Claude Code pour les tickets -> %s", bin)
		secAudit = newSecurityAudit(securityAuditDeps{
			On: *securityAudit, Runner: cli, Repo: snapshots, Tickets: ticketManager, Limits: claudeLimits,
			Notifier: notifier, StatePath: *securityAuditState, Interval: *securityAuditInterval,
			MaxAge: *securityAuditMaxAge, MaxTickets: *securityAuditMaxTickets, Log: log.Printf,
		})
	} else {
		log.Printf("jarvisapp: Claude Code introuvable (%v) : tickets au modèle local seulement", err)
	}
	ticketManager.Autopilot = *ticketAutopilot
	ticketManager.AutoRetry = *ticketAutoRetry
	ticketManager.RetryDelay = *ticketRetryDelay
	switch {
	case *ticketAutoRetry > 0 && *ticketPickup > 0:
		log.Printf("jarvisapp: relance automatique des tickets en échec : %d fois au plus, délai %s puis doublé", *ticketAutoRetry, *ticketRetryDelay)
	case *ticketAutoRetry > 0:
		log.Printf("jarvisapp: relance automatique des tickets inactive : elle passe par la relève (--ticket-pickup=0)")
	}

	srv := &Server{ClaudeLimits: claudeLimits, Jobs: jobs, Registry: registry, ModuleDir: dir, Tickets: ticketManager, Agents: agentRegistry, Notes: &notes.Service{Store: notesStore, Changes: recorder, Staged: changeset, Stager: stager}, Mail: mailService, Journal: journal, Calendar: calendarService,
		Projects: &projects.Service{Store: projectStore, Changes: recorder, Staged: changeset, Stager: stager, DefaultScope: tenancy.LocalScope()}}
	if notifier != nil {
		srv.Notify = notifier
		// Avant le règlement d'un déploiement en attente (plus bas), pour
		// que sa confirmation soit annoncée.
		ticketManager.OnStatus = ticketNotifier(notifier)
	}
	if *camerasURL != "" {
		cams, err := cameras.New(*camerasURL)
		if err != nil {
			log.Fatalf("jarvisapp: %v", err)
		}
		srv.Cameras = cams
	}
	if *polymarketOn {
		srv.Market = &polymarket.CachedClient{Client: &polymarket.HTTPClient{
			GammaURL: *polymarketGamma, ClobURL: *polymarketClob, DataURL: *polymarketData,
			HTTP: &http.Client{Timeout: 20 * time.Second},
		}}
		srv.Trading = tradingStore
		log.Printf("jarvisapp: onglet Marchés actif (lecture seule de %s, %s et %s)", *polymarketGamma, *polymarketClob, *polymarketData)
		if *collectOn {
			feeds, err := news.ParseFeedList(*newsFeeds)
			if err != nil {
				log.Fatalf("jarvisapp: --news-feeds : %v", err)
			}
			collectCtx, cancelCollect := context.WithTimeout(context.Background(), 30*time.Second)
			collectStore, err := collect.NewMongoStore(collectCtx, mongoConn, *mongoDB, *marketDataPrefix)
			cancelCollect()
			if err != nil {
				log.Fatalf("jarvisapp: collecte : %v", err)
			}
			collector := &collect.Collector{
				Store: collectStore,
				// Sans cache : la collecte lit des plages, l'affichage des instantanés.
				Market:   &polymarket.HTTPClient{GammaURL: *polymarketGamma, ClobURL: *polymarketClob, DataURL: *polymarketData, HTTP: &http.Client{Timeout: 60 * time.Second}},
				Feeds:    &news.RSS{Feeds: feeds, HTTP: &http.Client{Timeout: 30 * time.Second}},
				Keywords: collect.LLMKeywords{LLM: llmClient, Model: *llmModel, Prompt: agentRegistry.PromptFunc(agents.MarketKeywords)},
				Acquire: func(ctx context.Context) (func(), error) {
					return modelGate.AcquireFair(ctx, gate.Documents, tenancy.EnvID(*watchEnv))
				},
				Tags: splitList(*collectTags), PerTag: *collectPerTag, Backfill: *collectBackfill,
				// Les marchés suivis de l'environnement de l'instance (celui du
				// dossier surveillé) deviennent des cibles : seul leur slug,
				// public, sert à la collecte.
				Watched: func(ctx context.Context) ([]trading.Watch, error) {
					return tradingStore.For(tenancy.System(tenancy.EnvID(*watchEnv))).ListWatches(ctx)
				},
				Log: log.Printf,
			}
			if *gdeltURL != "" {
				collector.GDELT = &news.GDELT{BaseURL: *gdeltURL, HTTP: &http.Client{Timeout: 60 * time.Second}}
			}
			srv.Collect, srv.Collector = collectStore, collector
			lc.Go("collecte", collector.Run)
			log.Printf("jarvisapp: collecte des marchés active (%d flux, GDELT %s, catégories %s)", len(feeds), *gdeltURL, *collectTags)
		}
	}
	// Assistant (jalon 55) : Claude, sans aucun outil intégré, avec les
	// seuls outils de Jarvis — servis sur une adresse locale à part, derrière
	// un jeton valable le temps d'une réponse. Ou, au choix de l'utilisateur,
	// un modèle local (ticket « Assistant avec d'autres modèles ») : les
	// outils sont appelés en mémoire, rien ne sort de la machine.
	var asstModels []assistant.ModelOption
	var claudeAsst string
	if *assistantOn {
		var claudeRunner assistant.Runner
		if bin, err := findClaude(*claudeBin); err != nil {
			log.Printf("jarvisapp: assistant : Claude Code introuvable (%v)", err)
		} else {
			// Le Hub MCP n'est ouvert que pour Claude.
			hub := mcp.NewHub()
			toolsURL, err := hub.Listen(lc.Context())
			if err != nil {
				log.Fatalf("jarvisapp: assistant : %v", err)
			}
			claudeRunner = claudecode.Assistant{Runner: claudecode.CLI{Binary: bin, Model: *claudeModel, Timeout: *assistantTimeout, Limits: claudeLimits, Sandbox: sb.SB}, Hub: hub, URL: toolsURL}
			claudeAsst = fmt.Sprintf("Claude Code %s, outils sur %s", bin, toolsURL)
		}
		asstModels = assistantModelOptions(assistantModelConfig{
			Claude: claudeRunner, Web: *assistantWeb, Local: *assistantLocal,
			LLMURL: *llmURL, LLMModel: *llmModel, AgentURL: *agentURL, AgentModel: *agentModel,
			AgentContextChars: *agentContext, AgentToolOutputChars: *agentToolOutput, AgentMaxTokens: *agentMaxTokens,
			AgentThinking: *agentThinking, Gate: modelGate, Profiles: modelProfiles,
			GateWait: *assistantLocalWait, HTTPTimeout: *assistantTimeout,
		})
	}
	switch {
	case !*assistantOn:
		log.Printf("jarvisapp: assistant désactivé (--assistant=false)")
	case len(asstModels) == 0:
		log.Printf("jarvisapp: assistant désactivé : aucun modèle (Claude Code introuvable, modèles locaux coupés)")
	default:
		asstCtx, cancelAsst := context.WithTimeout(context.Background(), 10*time.Second)
		convStore, err := assistant.NewMongoStore(asstCtx, mongoConn, *mongoDB, *assistantCollection)
		cancelAsst()
		if err != nil {
			log.Fatalf("jarvisapp: assistant : %v", err)
		}
		setCtx, cancelSet := context.WithTimeout(context.Background(), 10*time.Second)
		settingsStore, err := assistant.NewMongoSettingsStore(setCtx, mongoConn, *mongoDB, *assistantSettingsCollection)
		cancelSet()
		if err != nil {
			log.Fatalf("jarvisapp: assistant : réglages : %v", err)
		}
		prefCtx, cancelPref := context.WithTimeout(context.Background(), 10*time.Second)
		prefStore, err := assistant.NewMongoPreferenceStore(prefCtx, mongoConn, *mongoDB, *assistantPreferencesCollection)
		cancelPref()
		if err != nil {
			log.Fatalf("jarvisapp: assistant : préférences : %v", err)
		}
		srv.Assistant = &assistant.Service{
			Store:        convStore,
			Limits:       claudeLimits,
			Models:       asstModels,
			DefaultModel: *assistantDefaultModel,
			// Fichiers créés par l'assistant : leur propre instance
			// LibreOffice (un grand tableur ne fait pas attendre les imports).
			Tools: assistantToolbox(srv.Notes, mailService, jobs, calendarService, &filegen.Maker{
				Exporter: &formats.LocalConverter{ProfileDir: filepath.Join(os.TempDir(), "jarvis-libreoffice-files"), Sandbox: sb.SB},
			}),
			Instructions: agentRegistry.PromptFunc(agents.Assistant),
			Timeout:      *assistantTimeout,
			Log:          log.Printf,
			DefaultScope: tenancy.LocalScope(),
			// Réglage « me faire valider ses actions » : possible seulement si
			// les actions peuvent attendre dans un changeset.
			Settings:   settingsStore,
			Validation: changeset != nil,
			// Fichiers joints : relire un document, relancer la
			// conversation quand son traitement est fini.
			Documents: jobs,
			// Projets : consignes du projet et recherches limitées.
			Projects: srv.Projects,
			// Préférences : proposées par l'outil propose_preference,
			// ajoutées aux consignes une fois retenues par l'utilisateur.
			Preferences: prefStore,
		}
		srv.Assistant.Tools.Preferences = prefStore
		if notifier != nil {
			srv.Assistant.OnReply = assistantNotifier(notifier)
		}
		jobHooks.Add(srv.Assistant.DocumentFinished)
		labels := make([]string, 0, len(asstModels))
		for _, o := range asstModels {
			labels = append(labels, o.Label)
		}
		log.Printf("jarvisapp: assistant activé (modèles proposés : %s ; par défaut %s)", strings.Join(labels, ", "), *assistantDefaultModel)
		if claudeAsst != "" {
			log.Printf("jarvisapp: assistant : %s", claudeAsst)
			web := "non"
			if *assistantWeb {
				web = "oui"
			}
			log.Printf("jarvisapp: assistant : web sur autorisation par question : %s", web)
		}
	}
	if changeset != nil {
		// Un seul commit pour tous les genres d'entités : chaque paquet
		// fournit l'Applier de ce qu'il possède.
		srv.Changeset = changeset
		srv.Committer = &changes.Committer{Staged: changeset, Appliers: []changes.Applier{
			notes.Applier{Base: notesStore},
			webapp.Applier{Base: jobStore, Folders: folderStore},
			webapp.FolderApplier{Base: folderStore},
			projects.Applier{Base: projectStore},
			// Archivage et « payé » de l'assistant en mode validation
			// (SEC-12).
			mail.Applier{Base: mailStore},
		}}
		if *changesetAutoCommit {
			// Même Committer que le bouton : les conflits par champ restent
			// en attente, rien n'est appliqué par-dessus quelqu'un d'autre.
			stager.AutoCommit, stager.Logf = srv.Committer, log.Printf
			srv.AutoCommit = true
			log.Printf("jarvisapp: commit automatique des modifications activé")
		}
	}

	// Authentification (jalon 45). Sans fichier de configuration, rien ne
	// change : un seul environnement, aucun écran de connexion — c'est ce
	// qui permet de continuer à lancer l'application depuis le Dock sans
	// rien préparer.
	authCfg, hasAuth, err := accounts.LoadConfig(*authConfig)
	if err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
	// Adresse publique (ticket « Version iPhone ») : refusée sans
	// authentification, sinon tout appareil qui atteint le proxy entrerait.
	srv.Public, err = checkPublicURL(*publicURL, hasAuth)
	if err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
	// Hôtes acceptés (audit SEC-01, rebinding DNS) : tout autre reçoit 421.
	hosts, err := hostAllowList(hostConfig{
		AllowedHosts: *allowedHosts, Addr: *addr, Public: srv.Public,
		Hostname: os.Hostname, InterfaceAddrs: net.InterfaceAddrs, Logf: log.Printf,
	})
	if err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
	log.Printf("jarvisapp: hôtes acceptés : localhost, IP de la machine et de Tailscale, %s", strings.Join(hosts.Names(), ", "))
	if hasAuth {
		if loose, err := accounts.InsecurePermissions(*authConfig); err == nil && loose {
			log.Printf("jarvisapp: ATTENTION — %s est lisible par d'autres utilisateurs : chmod 600 (il contient le secret du client OAuth)", *authConfig)
		}
		accCtx, cancelAcc := context.WithTimeout(context.Background(), 10*time.Second)
		accStore, err := accounts.NewMongoStore(accCtx, mongoConn, *mongoDB, *accountsPrefix)
		cancelAcc()
		if err != nil {
			log.Fatalf("jarvisapp: comptes : %v", err)
		}
		mgr := &accounts.Manager{Store: accStore, OwnerEmail: authCfg.OwnerEmail}
		if err := mgr.Bootstrap(context.Background()); err != nil {
			log.Fatalf("jarvisapp: comptes : %v", err)
		}
		if n, err := mgr.PurgeExpired(context.Background()); err != nil {
			log.Printf("jarvisapp: purge des sessions expirées : %v", err)
		} else if n > 0 {
			log.Printf("jarvisapp: %d session(s) expirée(s) purgée(s)", n)
		}
		srv.Accounts = mgr
		if authCfg.ClientID != "" {
			srv.OAuth = googleauth.Google(authCfg.ClientID, authCfg.ClientSecret, "http://"+loopbackAddr(*addr)+"/auth/callback")
			log.Printf("jarvisapp: authentification Google active (%s)", authCfg)
			if srv.Public.Enabled() {
				srv.OAuthPublic = googleauth.Google(authCfg.ClientID, authCfg.ClientSecret, srv.Public.Callback())
			}
		} else {
			log.Printf("jarvisapp: authentification active sans Google (%s) : seul le lien de secours du propriétaire ouvre une session", authCfg)
		}
		if srv.Public.Enabled() {
			log.Printf("jarvisapp: accessible aussi par %s (ajoute %s aux URI de redirection du client OAuth Google)", srv.Public.Origin, srv.Public.Callback())
		}
		// Le lien de secours : se connecter par Google demande Internet, et
		// une panne du fournisseur ne doit pas interdire d'ouvrir une
		// application par ailleurs locale. Écrit ici seulement — donc
		// lisible par qui a accès à la machine.
		token, err := accounts.RandomToken()
		if err != nil {
			log.Fatalf("jarvisapp: jeton de secours : %v", err)
		}
		srv.LocalLogin = NewLocalLogin(token, time.Now(), localLoginTTL)
		log.Printf("jarvisapp: lien de secours du propriétaire (un seul usage, %s) : %s", localLoginTTL, localLoginURL(*addr, token))
	} else {
		log.Printf("jarvisapp: authentification désactivée (%s absent) : un seul environnement, aucun écran de connexion", *authConfig)
	}
	// Audit SEC-05 : posé avant le règlement d'un déploiement, la reprise
	// des orphelins et la relève (plus bas).
	waived := false
	if home, err := os.UserHomeDir(); err == nil && !hasAuth {
		waived = deployWaived(filepath.Join(home, ".jarvis"))
	}
	ticketManager.DeployHold = deployHold(hasAuth, waived)
	if waived {
		log.Printf("jarvisapp: %s", deployWaivedLine)
	}
	if line := autopilotStartupLine(*ticketAutopilot, *ticketAutoPush, ticketManager.DeployHold); line != "" {
		log.Printf("jarvisapp: %s", line)
	}
	// Consignes planifiées de l'assistant : construites après les comptes
	// (la portée d'un propriétaire en dépend), démarrées après le règlement
	// d'un déploiement en attente (plus bas).
	var scheduler *assistant.Scheduler
	switch {
	case srv.Assistant == nil:
		// assistant désactivé : rien à planifier (déjà dit plus haut)
	case !*assistantSchedules:
		log.Printf("jarvisapp: consignes planifiées désactivées (--assistant-schedules=false)")
	default:
		schedCtx, cancelSched := context.WithTimeout(context.Background(), 10*time.Second)
		schedStore, err := assistant.NewMongoScheduleStore(schedCtx, mongoConn, *mongoDB, *assistantSchedulesCollection)
		cancelSched()
		if err != nil {
			log.Fatalf("jarvisapp: consignes planifiées : %v", err)
		}
		scheduler = &assistant.Scheduler{
			Service: srv.Assistant, Store: schedStore, Directory: schedStore.Directory(),
			Location: time.Local, ScopeFor: scheduleScopeFor(srv.Accounts),
			Log: log.Printf, DefaultScope: tenancy.LocalScope(),
		}
		if notifier != nil {
			scheduler.OnRun = scheduleNotifier(notifier)
		}
		srv.Schedules = scheduler
	}
	if *agentDev {
		srv.Unpushed = git.Unpushed
	}
	// Jamais un pointeur nil dans l'interface : l'Admin le croirait actif.
	if replicator != nil {
		srv.DBSync = replicator
	}
	if backups != nil {
		srv.Backups = backups
	}
	if fullBackups != nil {
		srv.FullBackups = fullBackups
	}
	srv.Infra = srv.buildInfra(InfraConfig{
		Addr:   *addr,
		VLMURL: *vlmURL, VLMModel: *vlmModel,
		LLMURL: *llmURL, LLMModel: *llmModel,
		AgentURL: *agentURL, AgentModel: *agentModel,
		MongoDB: *mongoDB, JobsCollection: *mongoCollection, TicketsCol: *ticketsCollection,
		WatchDir: *watchDir, OutDir: *outDir, WorktreesDir: wtRoot,
		AgentDev: *agentDev,
		DBLocal:  choice.Local, DBFallback: choice.Fallback,
	})
	// Supervision : la session de disponibilité s'ouvre avant l'écoute.
	if *monitorOn {
		parts := startMonitoring(lc.Context(), monitorConfig{
			Enabled: true, Interval: *monitorInterval, AvailabilityFile: *availabilityFile,
			Home: home, ModuleDir: dir, WorkDir: *workDir, NvidiaSMI: *nvidiaSMI,
			Go: func(fn func(context.Context)) { lc.Go("supervision", fn) },
		}, log.Printf)
		srv.SysMon, srv.Availability, srv.DirSizes = parts.SysMon, parts.Availability, parts.DirSizes
		srv.Volumes, srv.WSL = parts.Volumes, parts.WSL
		srv.DBSizers = monitorSizers(monitorServerPlan(localConn, atlasConn, choice.Local, choice.Fallback), *mongoDB, log.Printf)
		srv.AtlasQuota = *atlasQuotaMB << 20
	}
	log.Printf("jarvisapp: analyse de %s...", dir)
	if err := srv.Refresh(); err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}

	staticContent, err := fs.Sub(staticFS, "static")
	if err != nil {
		log.Fatalf("jarvisapp: static assets: %v", err)
	}

	mux := srv.Routes()
	mountStatic(mux, staticContent)

	log.Printf("jarvisapp: listening on http://%s (doc types: %v)", *addr, registry.Names())
	log.Printf("jarvisapp: jobs -> mongodb %s/%s", *mongoDB, *mongoCollection)
	if *outDir != "" {
		log.Printf("jarvisapp: copie locale des résultats -> %s", *outDir)
	}
	// Écouter d'abord : un déploiement en attente ne se confirme qu'une fois
	// la nouvelle version capable de répondre. Puis seulement, les tickets
	// restés en cours (un déploiement réglé ici n'est plus orphelin).
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
	if msg, err := settleDeployment(context.Background(), *deployMarker, ticketManager, git); err != nil {
		log.Printf("jarvisapp: déploiement en attente : %v", err)
	} else if msg != "" {
		log.Printf("jarvisapp: %s", msg)
	}
	if n, err := ticketManager.RecoverOrphaned(context.Background()); err != nil {
		log.Printf("jarvisapp: tickets orphelins : %v", err)
	} else if n > 0 {
		log.Printf("jarvisapp: %d ticket(s) en cours au redémarrage (échec, revue ou déploiement repris : voir leur fil)", n)
	}
	if *auditTickets {
		// Avant la relève : elle ne doit pas prendre un brouillon en cours
		// de création.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		res, err := seedAuditTickets(ctx, ticketManager, filepath.Join(dir, *auditDoc))
		cancel()
		if len(res.Created) > 0 {
			log.Printf("jarvisapp: tickets de l'audit : %d créé(s) (%d non lancé(s), laissés à la relève), %d déjà présent(s)", len(res.Created), len(res.NotStarted), len(res.Skipped))
		}
		if err != nil {
			log.Printf("jarvisapp: tickets de l'audit : %v", err)
		}
	}
	if secAudit != nil {
		lc.Go("agent sécurité", secAudit.Run)
		log.Printf("jarvisapp: agent sécurité : réveil toutes les %s (audit si main a changé, complet toutes les %s)", *securityAuditInterval, *securityAuditMaxAge)
	} else if *securityAudit {
		log.Printf("jarvisapp: agent sécurité inactif (Claude Code introuvable)")
	}
	if scheduler != nil {
		// Le premier passage rattrape ce qui a été manqué pendant l'arrêt
		// (moins de 12 h), puis une fois par minute.
		lc.Go("consignes planifiées", scheduler.Run)
		log.Printf("jarvisapp: consignes planifiées actives (fuseau %s)", time.Local)
	}
	if *ticketPickup > 0 {
		interval := *ticketPickup
		lc.Go("relève des tickets", func(ctx context.Context) { ticketManager.RunPickUp(ctx, interval) })
		log.Printf("jarvisapp: relève des tickets toutes les %s", *ticketPickup)
	} else if ticketManager.Claude != nil || ticketManager.Developer != nil {
		// Sans relève des brouillons, les tickets en pause (limite d'usage
		// de Claude) et ceux que l'utilisateur a mis en file démarrent quand
		// même seuls.
		lc.Go("reprise des tickets", func(ctx context.Context) { ticketManager.RunResumes(ctx, 5*time.Minute) })
	}
	if !*tailnet {
		log.Printf("jarvisapp: ATTENTION, ouvert à tout le réseau local (--tailnet-only=false)")
	}
	handler := srv.frontHandler(mux, hosts, *tailnet)
	if err := lc.Serve(ln, handler); err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
	lc.Wait()
	log.Printf("jarvisapp: arrêt propre terminé")
}

// persistJobLocally branche une copie locale additionnelle (internal/store,
// la même que `jarvis process --out-dir`) sur la fin de traitement d'un
// job web — utile pour inspecter/déboguer sans requêter MongoDB, ou comme
// filet de secours local. MongoDB (jobStore) reste la source de vérité.
func persistJobLocally(outDir string) func(webapp.Job) {
	return func(job webapp.Job) {
		if job.Status != webapp.StatusDone || job.Result == nil {
			return
		}
		// Un dossier par environnement : deux environnements peuvent porter
		// un document de même empreinte sans écrire l'un sur l'autre
		// (jalon 50).
		if job.Env != "" {
			outDir = filepath.Join(outDir, string(job.Env))
		}
		hash := job.SourceHash
		doc, pages := store.BuildRecords(hash, job.Filename, job.DocType, time.Now().UTC(), *job.Result)
		if err := store.WriteRecords(outDir, doc, pages); err != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: write records for %s: %v\n", job.Filename, err)
			return
		}
		entry := store.RunLogEntry{
			Timestamp:  doc.ProcessedAt,
			SourceHash: hash,
			SourcePath: job.Filename,
			DocType:    job.DocType,
			PagesTotal: len(pages),
		}
		for _, p := range pages {
			if p.Extraction != nil && p.Extraction.NeedsReview {
				entry.PagesNeedingReview++
			}
			if (p.Parsing != nil && p.Parsing.Failed) || (p.Extraction != nil && p.Extraction.Failed) {
				entry.PagesFailed++
			}
		}
		if err := store.AppendRunLog(outDir, hash, entry); err != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: append run log for %s: %v\n", job.Filename, err)
		}
	}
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

// assistantToolbox : les outils de l'assistant. Un agenda absent (nil) ne
// doit pas devenir une interface non nil : read_calendar serait offert sans
// agenda.
func assistantToolbox(n *notes.Service, m *mail.Service, jobs *webapp.JobManager, cal *calendar.Service, files *filegen.Maker) *assistant.Toolbox {
	box := &assistant.Toolbox{Notes: n, Mail: m, Jobs: jobs}
	if cal != nil {
		box.Calendar = cal
	}
	// create_file range le fichier dans Documents : sans documents, pas
	// d'outil.
	if files != nil && jobs != nil {
		box.Files = files
	}
	return box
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

// findClaude : le CLI claude demandé, sinon sur le PATH, sinon là où
// son installateur le met (~/.local/bin) — lancé depuis le Dock, le PATH
// est minimal.
func findClaude(flagValue string) (string, error) {
	if flagValue != "" {
		return exec.LookPath(flagValue)
	}
	if bin, err := exec.LookPath("claude"); err == nil {
		return bin, nil
	}
	home, _ := os.UserHomeDir()
	return exec.LookPath(filepath.Join(home, ".local", "bin", "claude"))
}

// envMigrator : un store qui sait estampiller ses enregistrements d'avant
// le cloisonnement, et compter ceux qui ne le sont pas.
type envMigrator interface {
	MigrateToEnv(ctx context.Context, env tenancy.EnvID) (int64, error)
	CountUnstamped(ctx context.Context) (int64, error)
}

// migrateTenancy estampille puis vérifie. Un échec n'empêche pas
// l'application de servir (comme la migration des commentaires), mais il
// est dit clairement : sans environnement, les enregistrements concernés
// sont invisibles.
func migrateTenancy(ctx context.Context, env tenancy.EnvID, stores map[string]envMigrator) {
	for name, st := range stores {
		n, err := st.MigrateToEnv(ctx, env)
		if err != nil {
			log.Printf("jarvisapp: ATTENTION — %s : estampillage de l'environnement impossible : %v", name, err)
			continue
		}
		if n > 0 {
			log.Printf("jarvisapp: %s : %d enregistrement(s) rattaché(s) à l'environnement %q", name, n, env)
		}
		left, err := st.CountUnstamped(ctx)
		if err != nil {
			log.Printf("jarvisapp: %s : comptage des enregistrements sans environnement impossible : %v", name, err)
			continue
		}
		if left > 0 {
			log.Printf("jarvisapp: ATTENTION — %s : %d enregistrement(s) sans environnement, donc invisibles dans l'application", name, left)
		}
	}
}

// localLoginTTL : durée de validité du lien de secours écrit au démarrage.
// Assez pour ouvrir le journal et cliquer, pas assez pour qu'il traîne.
const localLoginTTL = 15 * time.Minute

// defaultAuthConfig : ~/.jarvis/oauth.json ("" si le dossier personnel est
// inconnu : authentification désactivée).
func defaultAuthConfig() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "oauth.json")
}

// loopbackAddr : l'adresse d'écoute sous une forme utilisable dans une URI
// de redirection. Google n'accepte http:// que sur l'adresse de boucle
// locale, et refuse "localhost" pour les clients récents : on écrit donc
// toujours 127.0.0.1.
func loopbackAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "localhost" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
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
