# Jarvis — architecture et fonctionnalités

Vue d'ensemble de l'application au 29/12/2026 (commit `20e9750`). Le détail
de chaque décision et son historique sont dans `docs/jalons.md`, les règles
en vigueur dans `CLAUDE.md` ;
l'état de la sécurité et de la qualité dans `docs/audit-securite-qualite.md`.

Ce document est gardé par une norme
(`internal/projectinfo/docs_norm_test.go`) : **un nouveau paquet sous
`cmd/` ou `internal/` doit y être ajouté** (section « Paquets »), sinon
`go test` échoue.

## Vue d'ensemble

Jarvis a commencé comme un pipeline local d'extraction de données depuis
des PDF ; c'est aujourd'hui une application personnelle complète : une
bibliothèque de documents (tous formats) lus et analysés par des modèles
locaux, une boîte mail triée, des notes et tâches, un assistant (Claude ou
modèle local) qui cherche et agit dans ces données, un suivi de marchés
Polymarket avec collecte d'actualités, des caméras, et un cycle de tickets
où l'application **s'auto-développe** (Claude Code écrit le code, Jarvis le
vérifie, le déploie et redémarre).

```
 Entrées                         jarvisapp (un binaire, un port)                 Services
 ───────                         ───────────────────────────────                 ────────
 navigateur / iPhone ──HTTP──▶  routeur chi ─ webguard ─ session/portée         llama.cpp (local)
   (Tailscale Serve)             │                                                ├─ VLM olmOCR-2 (8080)
 Importer / API import ───────▶  JobManager ──▶ file des modèles (gate) ──────▶  ├─ LLM Qwen3-8B (8081)
 dossier surveillé ───────────▶   (formats → pipeline)                            └─ code Devstral (profil)
 IMAP (lecture) ──────────────▶  mail.Service (relève, tri, paiements) ───────▶  (bascule par models)
 flux RSS, GDELT, Polymarket ─▶  collect / polymarket / trading
 go2rtc (caméras) ────────────▶  cameras                                         Claude Code (CLI)
                                 assistant ── mcp (outils) ───────────────────▶  ├─ assistant
                                 tickets ── workspace / deploy / visual ──────▶  └─ tickets (analyse, dev, relecture)
                                 │
                                 ▼
                     MongoDB local (référence) ──réplication dbsync──▶ MongoDB Atlas
                         │  GridFS (fichiers)                                (réplique, repli)
                         └─ sauvegarde mongodump chaque soir ──▶ ~/.jarvis/backups (+ envoi rclone)
```

Principes, communs à tout le code :

- **Ports et fakes** : chaque service externe (modèle, base, IMAP, API,
  CLI) est une interface Go avec une implémentation réelle et une fausse
  pour les tests ; aucun test ne demande de GPU, de réseau ni de secret
  (ceux qui en demandent sont derrière un tag).
- **TDD strict** et **normes testées** : les règles d'architecture sont des
  fonctions `Test…` (portée obligatoire, contrôle d'origine, migrations,
  isolation des instances de contrôle, documentation).
- **Primitives** : bibliothèque standard autant que possible (IMAP, MIME,
  MCP, SVG, coloration écrits à la main) ; dépendances : `chi`, `templ`,
  driver MongoDB, `golang.org/x/tools`.
- **Une seule branche `main`** ; toute nouveauté est derrière une option
  éteinte, essayée sur la machine de test, puis allumée en prod :

```
 ticket / commit ─▶ main (option éteinte) ─┬─▶ machine de test : allumée, essayée par Claude
                                           └─▶ prod : éteinte ─── si le test est bon ──▶ allumée
```

## Contraintes et flux de données sortants

L'inférence des documents est toujours locale. Les sorties de données sont
des **exceptions décidées explicitement** par l'utilisateur (CLAUDE.md,
« Contraintes non négociables ») :

| # | Ce qui part | Vers | Option qui coupe |
|---|-------------|------|------------------|
| 1 | rien (inférence VLM/LLM) | llama.cpp local | — |
| 2 | documents importés, PDF compris | MongoDB Atlas (réplique) | `--db-sync=false` + base locale |
| 3 | notes et tâches | Atlas | idem |
| 4 | emails et pièces jointes ≤ 15 Mo ; brouillons déposés par IMAP | Atlas ; boîte de l'utilisateur | `--mail-config` absent |
| 5 | code versionné et texte des tickets ; instantané de main pour l'agent sécurité ; jeton OAuth seul (profil, contrôle du compte après une session enfermée) | API Anthropic (Claude Code) | `--ticket-default-agent local`, `--security-audit=false` |
| 6 | échange d'authentification | Google | `oauth.json` absent |
| 7 | slugs, jetons, recherches de marchés | API publiques Polymarket | `--polymarket=false` |
| 8 | mots-clés des marchés ; téléchargement de flux | GDELT, flux RSS | `--collect=false`, `--gdelt-url ""` |
| 9 | question, conversation, contenus lus par l'assistant ; web sur autorisation | API Anthropic | `--assistant=false`, modèle local |
| 10 | archive de toute la base | service cloud choisi | `--backup-upload-cmd` vide |
| 11 | pages vers les appareils du tailnet | Tailscale Serve | `--public-url` vide |
| 12 | rien (GET des agendas ICS configurés) | serveur de l'agenda (Google…) | `--calendar-config ""` |
| 13 | clé en lecture seule (GET des appareils, règles et journal) ; clé de blocage et identifiant de l'appareil bloqué | API Tailscale | `tailscale.json` absent, ou option « Onglet Réseau » éteinte |

Les instances de contrôle (essai à blanc d'un déploiement, relecture
visuelle) coupent toutes ces sorties et écrivent dans des collections
jetables. Elles n'ont ni secret d'environnement (liste blanche, aucun
`MONGO_*`), ni vraie base (un `mongod` jetable par instance, joint par un
socket Unix, `--check-mongod`), ni réseau dans le bac à sable (elles
écoutent sur `--listen-socket`, un relais local de l'hôte y mène) ; la
relecture visuelle ne tourne qu'après une relecture du code favorable
(« Sécu relecture-visuelle-env-hote-code-non-rel ») ; une relecture du code
impossible ne vaut jamais acceptation (revue humaine, jamais de déploiement
automatique — « Sécu relecture-multireviewer-echec-vaut-accep »).

## Binaires

| Binaire | Rôle |
|---------|------|
| `cmd/jarvis` | CLI 100 % locale : `jarvis triage`, `jarvis parse`, `jarvis process` (pipeline complet, JSON sur stdout, `--out-dir` pour la copie sur disque), `jarvis migrate` (migrations des enregistrements sur disque). |
| `cmd/jarvisapp` | L'application web unifiée (un seul binaire, un seul port, `127.0.0.1:8090` par défaut) : pages, traitements de fond, assistant, tickets, déploiement. Sous-paquet `cmd/jarvisapp/templates` : gabarits `templ`. |
| `cmd/jarvis-launcher` | Lanceur macOS (`Jarvis.app` dans le Dock) : lit `~/.jarvis/launcher.json`, écrit les profils de modèles, démarre `jarvisapp`, ouvre le navigateur, surveille le processus et rétablit l'ancien binaire si un déploiement le fait tomber. |

## Paquets

53 paquets internes, groupés par domaine.

**Pipeline d'extraction**

| Paquet | Rôle | Ports / implémentations |
|--------|------|-------------------------|
| `internal/triage` | Couche texte exploitable ? score explicite par page | `TextExtractor` : fake, `pdftotext` |
| `internal/parsing` | Rendu des pages en PNG (200 DPI) et appel au VLM, page par page | `Renderer` : fake, `pdftoppm` |
| `internal/vlm` | Client du modèle de vision (Markdown fidèle au layout) | `Client` : fake, HTTP OpenAI-compatible |
| `internal/llm` | Client du LLM d'extraction, décodage contraint par JSON Schema | `Client` : fake, HTTP |
| `internal/schema` | `Field[T]` (valeur, confiance, extrait source) et dérivation de JSON Schema par réflexion | — |
| `internal/doctype` | Registre extensible des types de documents (facture, devis, bon de commande, pièce d'identité, correspondance) | — |
| `internal/classify` | Classification automatique (énumération dynamique des types) | `Classifier` : LLM |
| `internal/extraction` | Extraction par page, champs à faible confiance, fusion des pages, bbox | — |
| `internal/bbox` | Position des extraits sur les pages natives | fake, `pdftotext -bbox` |
| `internal/pipeline` | Orchestration triage → parsing → classification → extraction ; `Run`, `RunAuto`, `RunWithType`, `Index` ; avancement | — |
| `internal/store` | Stockage sur disque de la CLI (JSON par page, journal de rejeu, migrations) | — |
| `internal/formats` | Détection de format et conversion en PDF (LibreOffice, `sips`, texte, CSV) + aperçus | `Converter` : local |
| `internal/features` | Options d'activation des nouvelles fonctionnalités : déclarées dans le code, toujours éteintes au départ, état par machine dans `~/.jarvis/features.json` (0600) | — |
| `internal/filegen` | Fichiers créés par l'assistant : tableur (OpenDocument plat aux cellules typées puis xlsx, csv aux formules neutralisées) et document (Markdown vers HTML sans attribut ni ressource distante, puis docx et pdf), limites | `Exporter` : `formats.LocalConverter` (LibreOffice), fake |
| `internal/email` | Lecture de fichiers `.eml` (MIME écrit à la main) | — |
| `internal/textview` | Décodage de texte (UTF-8/16, Windows-1252), CSV à séparateur deviné | — |

**Application et données**

| Paquet | Rôle | Ports / implémentations |
|--------|------|-------------------------|
| `internal/webapp` | Documents (jobs) : `JobManager`, file de traitement, indexation, dossiers, miniatures, doublons, overlay du changeset | `Store`, `FolderStore` : fake, Mongo + GridFS |
| `internal/notes` | Notes en boîtes Markdown, tâches (échéance, priorité, lignes `^`), saisie rapide | `Store` : fake, Mongo |
| `internal/notify` | Notifications de fin de long travail (assistant, document, ticket, résumé planifié), par user et par environnement, sondées par la page ; réglage par catégorie ; aucun accès réseau hors de la base | `Store` : fake, Mongo ; `Service` |
| `internal/secaudit` | Agent sécurité : audit horaire du code par Claude Code (si main a changé, complet une fois par jour), un ticket par faille, notification des failles critiques | `Auditor` : fake, Claude Code (`claudecode.SecurityAuditor`) ; `Service` ; état `~/.jarvis/security-audit.json` |
| `internal/projects` | Projets : dossiers, emails, notes et tâches rattachés, consignes de l'assistant ; rattachements par le changeset | `Store` : fake, Mongo ; `Overlay`, `Applier` |
| `internal/mail` | Relève, tri, réponses attendues, paiements, brouillons | `Store` : fake, Mongo |
| `internal/imap` | Client IMAP4rev1 minimal (EXAMINE, FETCH en PEEK, LIST, APPEND) | — |
| `internal/calendar` | Agendas ICS en lecture seule (RFC 5545, récurrences, fuseaux), adresses chiffrées, événements gardés en mémoire, visibles du seul propriétaire | `http.Client` (GET https) ; configuration `~/.jarvis/calendar.json` |
| `internal/changes` | Journal des modifications, changeset, commit et conflits par champ | journal et changeset : fake, Mongo (contrat partagé) |
| `internal/tenancy` | Portée (environnement, user, session, rôle) transportée par le contexte | — |
| `internal/logging` | Journal structuré (log/slog) : attributs job, ticket, env, user tirés du contexte, sortie texte ou JSON (QUA-09) | `tenancy` |
| `internal/accounts` | Users, environnements, appartenances, sessions | `Store` : fake, Mongo |
| `internal/googleauth` | Connexion Google (code + PKCE) | `Provider` : fake, Google |
| `internal/webguard` | Contrôle d'origine des requêtes modifiantes et de l'hôte demandé | — |
| `internal/publicurl` | Validation de l'adresse publique (Tailscale Serve) | — |
| `internal/secretbox` | Chiffrement AES-256-GCM des identifiants (clé locale) | — |
| `internal/privfs` | Droits privés des fichiers de `~/.jarvis` (journaux 0600, dossiers 0700) | — |
| `internal/httplimit` | Lecture bornée des réponses HTTP des services locaux (llama.cpp, go2rtc) : 64 Mo, erreur au-delà (SEC-14) | — |
| `internal/safecmd` | Lancement sûr des sous-processus : environnement sur liste blanche, groupe tué au délai et après la fin, sortie bornée (SEC-10) | — |
| `internal/sandbox` | Bac à sable bubblewrap (Linux, sans root) du code des tickets et des conversions : nouvel espace de PID, racine en lecture seule, `~/.jarvis` et autres secrets masqués, réseau coupé au choix ; `--sandbox=auto\|on\|off` (SEC-17, SEC-13) | — |
| `internal/sandbox/sandboxtest` | Faux bubblewrap pour les tests des autres paquets (note ses arguments, lance la commande) | — |
| `internal/appicon` | Icônes de l'application web installable, dessinées en Go | — |
| `internal/netwatch` | Surveillance du réseau Tailscale en lecture seule : constats, alertes sur ce qui change ; blocage d'un appareil par une clé à part | — |
| `internal/cameras` | Relais d'une liste fermée de flux go2rtc (image fixe, HLS) | — |

**Intelligence artificielle**

| Paquet | Rôle | Ports / implémentations |
|--------|------|-------------------------|
| `internal/agent` | Boucle d'agent local (outils de lecture/écriture confinés, analyse, développement, relecture) | `Model` : HTTP llama.cpp |
| `internal/agents` | Définitions des agents et prompts modifiables (onglet Agents), historique | `Store` : fake, Mongo (contrat partagé) |
| `internal/claudecode` | Claude Code en CLI : analyste, développeur, relecteur, assistant ; lecture du flux ; dossier de configuration jetable des sessions enfermées, jeton OAuth renouvelé recopié seulement s'il est du même compte (profil OAuth d'Anthropic) | `CLI` ; profil : HTTP, fake |
| `internal/assistant` | Conversations, outils de Jarvis, mode validation, consignes planifiées, pièces jointes | stores : fake, Mongo ; `Runner` |
| `internal/assistantlocal` | Assistant avec un modèle local (outils en mémoire, rien ne sort) | `Runner` |
| `internal/mcp` | Serveur MCP minimal (outils de l'assistant pour Claude), jeton par session | — |
| `internal/gate` | File des modèles : un travail à la fois, équitable entre environnements, deux priorités | — |
| `internal/models` | Bascule des profils de modèles (documents / code) sur la machine | `Runner` : processus |
| `internal/usagelimit` | Limite d'usage de Claude : erreur typée, heure de reprise, pause en cours | — |

**Auto-développement et outillage du code**

| Paquet | Rôle |
|--------|------|
| `internal/tickets` | Tickets : machine à états, file d'un ticket à la fois, pilote automatique, relance, pause, reprise, type de ticket |
| `internal/workspace` | Copies de travail git par ticket, diff, commit, intégration de main, push ; vérifications dans un environnement vidé ; git durci dans les copies (gitdir imposé, ni hooks ni fsmonitor, environnement minimal) |
| `internal/deploy` | Déploiement : vérification, compilation, essai à blanc, avance de main, remplacement du processus, marqueur |
| `internal/visual` | Relecture visuelle : captures avant/après (Chrome sans interface) jugées par un modèle de vision |
| `internal/codemap` | Analyse statique des types (onglet Classes) |
| `internal/testmap` | Découverte des tests (onglet Tests) |
| `internal/testrunner` | Exécution de `go test -json` et agrégation |
| `internal/highlight` | Coloration Go aux couleurs de VS Code |
| `internal/diagram` | Diagramme du modèle de données (SVG) |
| `internal/projectinfo` | Page Architecture : CLAUDE.md et docs/jalons.md, commits, sondes de l'infrastructure, Markdown échappé ; normes de la documentation ; lit aussi le plan de remédiation de l'audit |
| `internal/appmap` | Carte de l'application (onglet Carte, option) : paquets, routes, collections et flux sortants, lus statiquement dans le code (`go/parser`) et dans ce document ; rien n'est exécuté ni envoyé |

**Marchés et actualités**

| Paquet | Rôle | Ports / implémentations |
|--------|------|-------------------------|
| `internal/polymarket` | API publiques Gamma, CLOB, data-api (lecture seule) | `Client` : fake, HTTP, cache |
| `internal/trading` | Liste de suivi des marchés | `Store` : fake, Mongo |
| `internal/news` | Flux RSS/Atom, GDELT, recul des flux qui refusent | — |
| `internal/collect` | Collecte des prix à la minute et des articles rattachés | `Store` : fake, Mongo |

**Exploitation**

| Paquet | Rôle |
|--------|------|
| `internal/launcher` | Configuration et logique du lanceur (chemins, santé, processus) |
| `internal/watch` | Dossier surveillé récursif (sondage périodique, sans `fsnotify`) |
| `internal/backup` | Sauvegarde `mongodump` quotidienne, rotation, envoi |
| `internal/dbsync` | Choix de la base au démarrage, réplication local → Atlas, convergence |
| `internal/sysmon` | Supervision : charge (`/proc`, `nvidia-smi`), espace des volumes, tailles des bases MongoDB et des dossiers, disponibilité de Jarvis |

## Chaîne de traitement des documents

1. **Réception** : Importer (fichiers, dossier entier avec ses
   sous-dossiers), API d'import, dossier surveillé, pièce jointe d'email ou
   fichier déposé dans l'assistant → `JobManager.SubmitFile`. Contrôle des
   doublons par SHA-256 dans l'environnement.
2. **Stockage** : original dans GridFS, métadonnées dans la collection des
   jobs.
3. **Conversion** (`internal/formats`) : une version PDF par fichier (Word,
   présentations, tableurs, texte, CSV, HTML et emails via leur texte,
   images normalisées en A4) et un aperçu natif.
4. **Triage** : texte natif par page, score explicite.
5. **Parsing** : pages sans texte → PNG 200 DPI → VLM (olmOCR-2),
   séquentiel (le parallélisme échoue sur ce matériel, jalon 21 bis).
6. **Classification** : LLM contraint à un type connu ou `unknown`.
7. **Extraction** : un JSON par page, chaque champ avec confiance et
   extrait source ; sous le seuil (0,7) → revue humaine ; fusion des pages
   par meilleure confiance ; bbox des pages natives.
8. **Résultat** : statut, texte de recherche, texte par page, provenance
   (modèles, prompts, hash du source), miniature.

Modes : `RunAuto` (classification puis extraction), `RunWithType`
(changement de type demandé), `Index` (« stocker et indexer » : triage
seul, aucun modèle — import en masse ; le traitement IA se lance ensuite à
la demande, en priorité basse). L'avancement est enregistré page par page.
Tout passe par la **file des modèles** (`internal/gate`) : un travail à la
fois, tourniquet entre environnements, priorité basse pour l'IA à la
demande. Un redémarrage marque les traitements interrompus en échec (les
indexations sont reprises).

## Application web

Stack : `net/http` + `chi` + `templ` + HTMX (vendoré, aucun appel réseau
au chargement).

**Middlewares, dans l'ordre** : contrôle de l'hôte (`webguard.Hosts`,
421 à tout en-tête `Host` hors liste — rebinding DNS ; `--allowed-hosts`)
→ filtre « Tailscale ou machine locale »
(`--tailnet-only`, monté autour du routeur) → `Recoverer` (une panique
n'emporte pas le processus) → `webguard` (contrôle d'origine des requêtes
modifiantes) → `withScope` (session → portée, ou redirection vers
`/login` ; sans authentification, identité locale).

**Deux espaces** : l'application (thème clair, barre latérale) et l'Admin
sous `/admin` (thème sombre, réservé aux administrateurs).

Routes principales (toutes dans `cmd/jarvisapp`) :

- Publiques : `/login`, `/auth/google`, `/auth/callback`, `/auth/local`,
  `/logout` (POST), `/health`, `/manifest.webmanifest`, `/app-icon/…`,
  `/static/…` (htmx, `app.js` — tout le JavaScript des pages, aucune page
  n'a de script inline : CSP `script-src 'self'`, audit SEC-02 —,
  `notifications.js`).
- Tableau de bord : `/`, `/dashboard/stats` ; Importer : `/import`,
  `POST /jobs`, `/jobs/{id}` ; API : `POST /api/documents/import`.
- Documents : `/documents`, `/documents/{id}` (+ `pdf`, `original`,
  `view`, `image`, `thumbnail`, `panel`, `links`), actions `tags`,
  `comment`, `reprocess`, `ai`, `folder`, `DELETE` ; dossiers :
  `/folders…`, `/documents/move`, `/documents/ai`.
- Emails : `/emails`, `/emails/{id}` et ses actions (archiver, payé,
  retrier, tâche, note, brouillon, pièces jointes), `/emails/settings`,
  `/emails/sync` (ces deux-là réservés au propriétaire : la boîte est
  celle de l'instance).
- Notes : `/notes`, `/notes/{id}` ; Tâches : `/tasks`, `/tasks/{id}`.
- Assistant : `/assistant` (onglet Discussion ; `?new=<modèle>` pour une
  nouvelle discussion), `/assistant/settings` (onglet Paramètres et
  historique), `/assistant/{id}` (+ `thread`, `messages`, modifications à
  valider), réglages, `/assistant/schedules…`.
- Marchés : `/markets`, `/markets/{slug}` (+ suivre, note).
- Réseau (option, propriétaire) : `/network`, `/network/check`,
  `/network/block` (option à part, connexion exigée).
- Caméras : `/cameras`, `/cameras/{name}/…`.
- Tickets : `/tickets`, `/tickets/{id}` et ses actions (analyser,
  valider, développer, accepter, annuler, reprendre, ressusciter, pousser,
  changer le type : `/tickets/{id}/kind`) ; filtres `?status=` et `?kind=`.
- Changements : `/changes…` (atteint depuis la barre latérale et
  l'assistant, plus d'onglet) ; barre latérale : `/sidebar` ;
  environnement : `POST /env/switch`.
- Admin : `/admin/agents…`, `/admin/activity` (ex-`/activity`, redirigée),
  `/admin/environments…`, `/admin/features` (allumer ou éteindre une
  fonctionnalité : `POST /admin/features/{id}`),
  `/admin/architecture…`, `/admin/map` (carte, option « Carte de
  l'application » ; `?focus=<paquet>`, fragment `/admin/map/data`),
  `/admin/classes…`, `/admin/model`,
  `/admin/tests`, `POST /admin/tests/run`, `POST /admin/refresh`.

Version iPhone : application web installable (manifeste, icônes, barre
d'onglets en bas sous 700 px), par Tailscale Serve (`docs/iphone.md`).

## Stockage et collections

Base MongoDB `jarvis` (`--mongo-db`). Base de référence : MongoDB local
(`--mongo-local-uri`), Atlas en réplique et en repli. Collections (défauts
des flags) :

| Collection | Contenu | `_id` |
|------------|---------|-------|
| `jobs` (+ GridFS `jobs_files`) | documents, résultats, fichiers | identifiant du job (non préfixé, cf. audit QUA-01) |
| `folders` | dossiers de la bibliothèque | environnement/identifiant |
| `notes`, `tasks` | notes et tâches | identifiant |
| `emails`, `email_files` | emails, pièces jointes | compte + Message-ID |
| `tickets`, `agents` | tickets et prompts (globaux à l'instance) | identifiant |
| `changes`, `changeset` | journal et modifications en attente | identifiant |
| `accounts_*` | users, environnements, appartenances, sessions | identifiant / hash de jeton |
| `assistant_conversations`, `assistant_schedules`, `assistant_settings` | assistant | identifiant ; environnement/user |
| `market_watches` | liste de suivi | environnement/slug |
| `market_targets`, `market_prices`, `market_news` | collecte (globale) | jeton/jour pour les prix |
| `_jarvis_sync` (base locale seulement) | jeton de reprise de la réplication | — |

Chaque document d'environnement porte `env_id` ; les stores rendent
`For(portée)` et refusent toute méthode sans portée. La CLI garde son
stockage sur disque (`internal/store`), sans base.

## Multi-environnement, comptes et changesets

- **Environnement** : locataire logique ; un user n'y entre que sur
  invitation (rôle), le propriétaire déclaré par la configuration entre
  partout. Sélecteur dans la barre latérale.
- **Portée** (`internal/tenancy`) : posée par le middleware à chaque
  requête, transportée par le contexte, imposée par chaque store ; un objet
  d'un autre environnement répond 404.
- **Sessions** : cookie avec un jeton de 32 octets, SHA-256 en base,
  expiration glissante ; lien de secours du propriétaire au démarrage.
- **Journal** (`internal/changes`) : chaque modification humaine au grain
  du champ (avant/après), onglet Activité.
- **Changeset** : les modifications humaines des notes, tâches, documents
  et dossiers sont d'abord privées à leur auteur, puis commitées (commit
  automatique par défaut, `--changeset-auto-commit`). Conflit détecté par
  champ (la valeur d'avant doit être encore celle de la base) ; un conflit
  n'écrase jamais rien. Les écritures de la machine et les actions
  (déposer, relancer) passent directement.
- **Versions** : écritures conditionnelles des notes et tâches (conflit
  réaffiché avec la saisie intacte).

## Traitements de fond

| Boucle | Intervalle | Option |
|--------|------------|--------|
| File des documents et file d'indexation | continue | `--index-concurrency` |
| Dossier surveillé | 5 s | `--watch-dir`, `--watch-interval`, `--watch-max-backlog` |
| Relève des emails | 5 min | `--mail-interval`, `--mail-days` |
| Tri des emails puis analyse des paiements | après chaque relève, dans la file des modèles | — |
| Collecte : prix, flux, GDELT | prix à la minute, flux 2 min, GDELT 15 min | `--collect` |
| Lecture des agendas ICS | 15 min | `--calendar-config`, `--calendar-interval` |
| Consignes planifiées de l'assistant | chaque minute | `--assistant-schedules` |
| Relève des tickets (reprises, file, relances, brouillons) | 5 min | `--ticket-pickup` |
| Agent sécurité (audit si main a changé, complet toutes les 24 h) | 1 h | `--security-audit`, `--security-audit-interval`, `--security-audit-max-age`, `--security-audit-max-tickets`, `--security-audit-state` |
| Réplication local → Atlas | continue (change stream) | `--db-sync` |
| Sauvegarde | chaque soir à 22:00 | `--backup`, `--backup-time` |

## Tickets et auto-développement

États : brouillon → analyse → plan à valider → plan validé → développement
→ diff à valider → déploiement → déployé ; aussi échec, annulé, en file,
pause Claude.

- **Agents** : Claude Code (défaut) ou modèle local, choix par ticket.
  L'analyse lit un instantané git de main ; le développement et la
  relecture la copie de travail du ticket (branche `ticket/<id>`).
- **Tickets de l'audit** : au démarrage, Jarvis crée et lance un ticket
  par ligne du plan de remédiation de `docs/audit-securite-qualite.md`
  (titre « Audit NN — … [constats] »), une seule fois par ligne, même si le
  ticket a été annulé ; `--audit-tickets=false` coupe la création.
- **Un ticket à la fois** : un ticket entamé tient la file jusqu'à être
  déployé, en échec ou annulé ; les autres attendent « en file ».
- **Vérification par Jarvis** (le modèle ne se juge pas) : `templ
  generate`, `gofmt`, `go vet`, `go build`, `go test`, dans un
  environnement vidé ; contrôle TDD (un diff Go sans test est renvoyé) ;
  relecture du code puis relecture visuelle des pages touchées.
- **Pilote automatique** (défaut) : plan validé et diff déployé sans
  l'utilisateur si tout passe ; sinon échec, puis relance automatique
  (budget de 2 relances sans progrès, délai croissant).
- **Déploiement** : intégration de main, vérification complète, nouveau
  binaire, essai à blanc sur un port libre, avance rapide de main, ancien
  binaire gardé en `.prev`, remplacement du processus (`syscall.Exec`).
  Si la nouvelle version tombe, le lanceur rétablit l'ancienne et main est
  ramené par un commit de retour arrière. Push automatique vers GitHub,
  jamais forcé.
- **Limite d'usage de Claude** : pause, reprise à l'heure annoncée.
- La page d'un ticket ne montre que la demande, l'état et le résumé une
  fois déployé.

## Assistant

- Conversations privées (environnement + user) ; une question à la fois
  par conversation.
- Cerveau : Claude Code (outils de Jarvis servis par MCP, aucun outil
  intégré) ou un modèle local (`internal/assistantlocal`, rien ne sort),
  au choix par user (modèle par défaut) ou par discussion : le modèle
  choisi à l'ouverture (`Conversation.Model`) est gardé, le web suit ce
  modèle ; une discussion locale dont le modèle disparaît ne retombe que
  sur un autre modèle local.
- Deux onglets : **Discussion** (la dernière conversation ordinaire, à
  continuer sur place ; « Nouvelle discussion · Claude / · modèle local »)
  et **Paramètres et historique** (modèle par défaut, mode des actions,
  préférences, historique, consignes planifiées, favori « Envoyer à
  Jarvis »).
- Outils : chercher et lire documents, emails, notes, tâches, dossiers ;
  créer et modifier tâches et notes ; taguer, commenter, ranger un
  document ; archiver un email, marquer payé, préparer un brouillon de
  réponse (jamais envoyé, destinataire = expéditeur d'origine) ; **créer
  un fichier** (`create_file` : tableur xlsx/csv, document docx/pdf depuis
  du Markdown, converti localement, rangé dans Documents avec le tag
  `assistant`, lien de téléchargement sous la réponse) ; **trier les
  documents** (`list_documents` par lots, `create_folder` immédiat,
  `find_duplicate_documents`, `delete_duplicate_document` : un doublon
  avéré seulement, contrôle déterministe, toujours soumis à la validation
  de l'utilisateur ; bouton « 🧹 Trier avec l'assistant » de Documents).
  Aucun autre outil de suppression, ni de ticket, d'envoi ou de paiement.
- Les actions passent par la portée, le journal et le changeset de
  l'utilisateur ; **mode validation** au choix (elles attendent sous la
  réponse) ; archivage, payé, brouillon et fichier créé restent directs.
- Web (WebSearch, WebFetch) sur autorisation, question par question.
- Consignes planifiées (résumé du matin…) ; fichiers déposés dans la
  conversation (importés dans Documents, relance quand le traitement
  finit).

## Emails

- IMAP en lecture seule (EXAMINE, BODY.PEEK) ; mot de passe d'application
  chiffré ; première relève sur 30 jours puis incrémentale.
- **Tri** par le LLM local : catégorie, résumé, tâche suggérée, demande de
  l'expéditeur, réponse attendue ou non (garde-fou : expéditeurs
  automatiques jamais « à répondre »). Vue par défaut : les emails à
  répondre.
- **Paiements** : bénéficiaire, montant, échéance, IBAN/BIC, référence,
  lien — contrôlés contre le texte lu (IBAN mod 97, lien `https` affiché en
  texte, jamais cliquable) ; filtre « À payer », marque « payé ».
- Pièces jointes envoyées dans Documents ; tâches et notes liées.
- **Brouillons** : déposés par IMAP APPEND dans le dossier `\Drafts`, sur
  une connexion à part ; Jarvis n'a pas de SMTP.

## Marchés et collecte

- **Polymarket** en lecture seule : recherche, fiche (prix, courbe,
  carnets d'ordres, règles de résolution en texte), liste de suivi par
  environnement, alertes « marchés qui bougent ».
- **Collecte** : cibles (suivis + marchés les plus actifs par catégorie),
  prix à la minute (data-api, un document par jeton et par jour), articles
  des flux RSS et de GDELT rattachés par mots-clés (proposés par le LLM
  local), traits d'annonces sur la courbe. Recul exponentiel pour un flux
  qui refuse (429/403), User-Agent honnête.
- Plan des jalons suivants : `docs/plan-polymarket.md`.

## Déploiement, base locale et sauvegardes

- **Marqueurs** : `~/.jarvis/deploy.json` (déploiement en cours, confirmé
  par la nouvelle version), `~/.jarvis/db-fallback.json` (repli sur Atlas).
- **Binaires** : `bin/jarvisapp`, `.prev` (version précédente), `.failed`
  (version tombée).
- **Base** : choix au démarrage (locale si elle répond, sinon Atlas) ; au
  retour de la base locale, sauvegarde puis copie Atlas → local.
  Réplication idempotente avec reprise au jeton ; convergence complète si
  l'historique est perdu. Installation : `docs/base-locale.md`.
- **Sauvegardes** : `mongodump --archive --gzip`, 14 gardées, rattrapées au
  démarrage, envoi par `--backup-upload-cmd` sans shell.

### Instance de test

Un portable dédié du tailnet fait tourner le même `main`, avec sa base
(`jarvis_test`), ses modèles et des documents fictifs ; ni Atlas, ni boîte
mail, ni GitHub, ni tickets. `scripts/test_deploy.sh` l'y met à jour. Le
schéma d'Admin > Architecture montre si elle répond, sa version, et les
fonctionnalités allumées sur l'instance affichée. Détail :
`docs/instance-de-test.md`.

## Configuration

Fichiers sous `~/.jarvis` :

| Fichier | Rôle |
|---------|------|
| `launcher.json` | réglages du lanceur (chemins des modèles, URI, options) |
| `models.json` | profils de modèles écrits par le lanceur |
| `oauth.json` | client Google ; absent = authentification désactivée |
| `secret.key` | clé de chiffrement des identifiants |
| `mail.json` | boîte mail (mot de passe chiffré) |
| `deploy.json`, `db-fallback.json` | marqueurs |
| `features.json` | nouveautés allumées sur cette machine |
| `test-instance.json` | machine de test montrée sur la page Architecture (écrit par `scripts/test_deploy.sh`) |
| `availability.json` | journal des sessions de Jarvis (démarrage, dernier signe de vie), pour la disponibilité ; local, jamais répliqué (0600) |
| `logs/`, `backups/`, `worktrees/`, `signing/` | journaux, sauvegardes, copies de travail des tickets, identité de signature |

Flags principaux de `jarvisapp` (liste complète : `jarvisapp -h`) :

| Domaine | Flags |
|---------|-------|
| Écoute et accès | `--addr`, `--tailnet-only`, `--public-url`, `--auth-config`, `--accounts-prefix` |
| Modèles | `--vlm-url`, `--vlm-model`, `--llm-url`, `--llm-model`, `--models-file`, `--dpi`, `--vlm-timeout`, `--llm-timeout`, `--vlm-concurrency`, `--llm-concurrency` |
| Base | `--mongo-uri`, `--mongo-local-uri`, `--mongo-db`, `--db-sync`, `--*-collection` |
| Documents | `--work-dir`, `--out-dir`, `--watch-dir`, `--watch-env`, `--index-concurrency` |
| Emails | `--mail-config`, `--mail-interval`, `--mail-days` |
| Assistant | `--assistant`, `--assistant-default-model`, `--assistant-local`, `--assistant-web`, `--assistant-schedules`, `--assistant-timeout` |
| Tickets | `--ticket-default-agent`, `--ticket-autopilot`, `--ticket-pickup`, `--ticket-auto-retry`, `--ticket-auto-push`, `--agent-dev`, `--agent-review`, `--visual-review`, `--deploy`, `--claude-bin`, `--claude-timeout` |
| Marchés | `--polymarket`, `--collect`, `--news-feeds`, `--gdelt-url`, `--collect-tags` |
| Sauvegarde | `--backup`, `--backup-time`, `--backup-keep`, `--backup-upload-cmd` |
| Réseau Tailscale | option « Onglet Réseau » (Admin > Fonctionnalités), `--network-interval`, `--network-state`, `--tailscale-bin`, `--tailscale-api`, `--tailscale-block-key` |
| Caméras | `--cameras-url` |
| Supervision | `--monitor`, `--monitor-interval`, `--availability-file`, `--atlas-quota-mb`, `--nvidia-smi` |

Les flags sont déclarés par domaine dans `cmd/jarvisapp/flags.go`
(structures `appFlags`, figées par `testdata/flags.golden`) ; le câblage
vit dans des `wire_*.go` testés, et `main.go` ne fait que les enchaîner
dans l'ordre de démarrage (audit QUA-02).

## Tests et normes

- `go test ./...` : unitaire, sans GPU, réseau ni secret.
- Tags : `integration` (MongoDB Atlas/local, `pdftotext`, LibreOffice ;
  `MONGO_URI`, `MONGO_LOCAL_URI`), `claude` (vrai CLI, payant),
  `polymarket` et `news` (vraies API publiques).
- Normes :
  - migrations des enregistrements sur disque (empreinte des structs) ;
  - contrôle d'origine sur chaque route modifiante, authentification sur
    chaque route non publique (`chi.Walk`) ;
  - aucune méthode de store sans portée (réflexion), contrats Fake/Mongo et
    contrats d'isolation ;
  - isolement des instances de contrôle (collections et options coupées) ;
  - outils de l'assistant classés (retenus ou directs), aucun destinataire
    choisi par le modèle, aucun SMTP ;
  - documentation : paquets décrits ici, forme de l'audit
    (`internal/projectinfo/docs_norm_test.go`) ;
  - liste de recette (`docs/recette.md`) : forme des points, dates,
    commandes `go test -tags` non périmées, thèmes du constat QUA-05
    (`internal/projectinfo/recette_norm_test.go`) ;
  - longueur des fichiers de câblage : `main.go` ≤ 400 lignes,
    `internal/webapp/jobs.go` ≤ 500 (`filesize_norm_test.go`), et flags
    identiques à la référence (`cmd/jarvisapp/flags_test.go`).
- Onglet Admin › Tests : lancer les tests depuis l'interface.

## Fonctionnalités par écran

**Application**

- **Tableau de bord** : statistiques, raccourcis.
- **Importer** : glisser-déposer de fichiers ou d'un dossier entier, dossier
  de destination, mode « stocker et indexer » ; suivi en direct.
- **Documents** : arbre de dossiers, recherche (contenu compris), filtres
  par type, statut et date, grille de miniatures ; fiche avec aperçu à
  gauche et onglets Données, Texte OCR, Analyse LLM, Infos ; tags,
  commentaire, changement de type, traitement IA, rangement, suppression ;
  notes et tâches liées. Option `glisser-deposer` : dossiers et documents
  se rangent à la souris, lâchés sur un dossier de l'arbre, la Racine, une
  tuile ou le fil d'Ariane, comme dans l'Explorateur Windows.
- **Emails** : à répondre par défaut, catégories, à payer, recherche ;
  fiche avec tri, paiement, tâche, note, brouillon, pièces jointes.
- **Notes** : notes en boîtes Markdown, épinglées, tags, lignes `^` qui
  deviennent des tâches, documents liés.
- **Tâches** : saisie rapide (« demain », « 15/10 », « ! »), groupes en
  retard / aujourd'hui / à venir.
- **Assistant** : onglet Discussion (dernière conversation, nouvelle
  discussion avec Claude ou un modèle local) et onglet Paramètres et
  historique ; actions visibles, modifications à valider, web sur
  autorisation, fichiers joints, consignes planifiées, choix du modèle.
- **Marchés** : recherche, suivi, fiche, état de la collecte.
- **Caméras** : image fixe et direct à la demande.
- **Tickets** : création, file, état, résumé une fois déployé.
- **Changements** (sans onglet, ouvert depuis la barre latérale ou une
  réponse de l'assistant) : modifications en attente, commit, abandon,
  conflits.
- **Mise en page** : sections dans un rail à gauche (repliable, tiroir sur
  téléphone), en-tête fin avec ☰, recherche Ctrl+K et barre latérale.
- **Barre latérale** : tâches de la semaine, emails à traiter, à payer,
  en cours, erreurs, changements en attente, résumés du jour, pause de
  Claude, environnement.

**Admin**

- **Agents** : prompts de chaque agent, historique, rétablissement.
- **Activité** : journal des modifications (réservé au propriétaire avec
  l'authentification).
- **Environnements** : créer, inviter, retirer.
- **Architecture** : infrastructure sondée en direct, choix techniques,
  jalons, commits et diffs.
- **Carte** (option « Carte de l'application », éteinte par défaut) :
  synthèse, écrans et routes avec les paquets qu'ils utilisent, paquets
  par domaine (rôle, interfaces, dépendances dans les deux sens, fiche
  d'un paquet), données (collections déclarées, nombre de documents et
  taille, types de documents et leurs champs), options d'activation et
  flux sortants. Lu dans le code et ce document, sans modèle ni envoi ;
  recalculé quand le dépôt change.
- **Supervision** : charge de la machine (processeur, mémoire, disque,
  réseau, GPU) avec courbes sur l'heure passée, disponibilité de Jarvis
  (24 h, 7 j, 30 j, interruptions), bases MongoDB (taille de chaque base,
  collections les plus lourdes, espace restant — quota déclaré pour
  Atlas), espace des volumes (disque Windows sous WSL) et taille des
  dossiers de Jarvis.
- **Classes**, **Modèle** : navigateur de types et diagramme du modèle de
  données.
- **Tests** : exécution des tests par paquet ou unitairement.

## Limites connues

- Sécurité et qualité : voir `docs/audit-securite-qualite.md` (constats et
  plan de remédiation).
- Pas de bbox pour les pages scannées.
- Inférence locale sérialisée : un document scanné de cinq pages occupe
  les modèles une vingtaine de minutes.
- Une seule boîte mail par instance.
- Plusieurs fonctions ne sont validées qu'avec des fakes (cf. audit
  QUA-05, `docs/recette.md` et la fin des jalons dans `docs/jalons.md`).
