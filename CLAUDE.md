# Jarvis — pipeline local d'extraction de données PDF

## Contexte
Pipeline Go qui tourne entièrement en local (aucune donnée ne sort de la
machine, aucun appel à une API cloud) et qui extrait des données structurées
depuis des PDF. Sortie attendue : JSON validé contre un schéma, avec
provenance (page + bbox + extrait source) pour chaque valeur extraite.

- Documents : ouvert (factures, pièces d'identité, correspondance, documents
  techniques, etc.) — pas un jeu fermé de types, donc l'étage Extraction doit
  reposer sur un registre de schémas par type extensible, pas une poignée de
  structs figées.
- Langues : français + anglais.
- Scan vs natif : mélange des deux — les deux chemins (triage direct /
  passage par le VLM) seront réellement exercés.
- Volume : variable / imprévisible — pas de rythme fixe à optimiser.
- Matériel cible : MacBook Air M3 (2024). **Conflit avec la contrainte
  "vLLM" ci-dessous** — pas de GPU NVIDIA/CUDA sur Apple Silicon, vLLM ne
  peut pas tourner tel quel. Voir "Décisions en attente".

## Contraintes non négociables
- **RÈGLE FORTE — une seule branche git, `main`** (décision de
  l'utilisateur, 15/11/2026, renforcée le 02/01/2027). Jamais d'autre
  branche poussée sur GitHub, jamais de branche longue, ni pour une
  fonctionnalité, ni pour le test, ni pour la prod : test et prod tournent
  sur le même `main`. Seule tolérance : la branche locale et jetable
  `ticket/<id>` du cycle des tickets, jamais poussée, supprimée ensuite.
- **RÈGLE FORTE — toute nouvelle fonctionnalité est derrière une option
  d'activation, éteinte par défaut.** Le code part dans `main` et sur
  GitHub option éteinte ; l'option est allumée d'abord sur l'instance de
  test, où Claude essaie la fonctionnalité comme un utilisateur ; elle
  n'est allumée en prod **que si le test est bon**. Option éteinte, le
  comportement est exactement celui d'avant (à tester). Une correction de
  bug ou de sécurité n'a pas besoin d'option.
  **Comment** : la déclarer dans `internal/features` (`declared`), tester
  `s.Features.Enabled(…)` dans le code, l'allumer dans Admin >
  Fonctionnalités (sans redémarrage, réglage propre à chaque machine).
  Jamais d'option en ligne de commande allumée par défaut (norme
  `TestNewBoolFlags_AreOffByDefault`) ; jamais allumée en prod par un
  ticket lui-même. Stable en prod : retirer l'option et sa condition.
- Langage : Go. Stack web (si besoin, plus tard uniquement) : `net/http` +
  `chi` + `templ` + `HTMX`.
- Aucune donnée ne sort de la machine ; les modèles sont servis localement.
  **Exceptions explicites, toutes deux décidées par l'utilisateur, pas des
  fuites accidentelles :**
  1. **Inférence** (VLM, LLM) : toujours locale, sans exception — voir
     "Setup local complet" dans `docs/jalons.md`.
  2. **Interface web (`cmd/jarvisapp`, ex-`cmd/jarvisweb` avant la fusion
     du jalon 13, exception ouverte au jalon 12) : les documents uploadés
     — PDF sources compris, pas seulement les résultats extraits — sont
     stockés dans MongoDB Atlas (cloud).** Décision explicite de
     l'utilisateur (élargit l'exception initiale, qui ne couvrait que les
     résultats), au nom de la simplicité de l'infrastructure ; l'utilisateur
     prévoit à terme plusieurs providers cloud européens + une copie locale
     à intervalle régulier (infrastructure non détaillée ici, à documenter
     quand elle sera précisée). **Précisé le 20/12/2026 (ticket « Import
     en masse ») : les documents du PC Windows — dossiers Google Drive,
     Nextcloud, OneDrive personnel, OneDrive professionnel,
     Téléchargements, iCloud (~17 000 documents, 15-20 Go) — sont copiés
     dans Atlas (GridFS), décision explicite de l'utilisateur, dossier
     professionnel compris.** Ils sont importés en mode « stocker et
     indexer » : aucune inférence à l'import ; le traitement IA (local)
     se lance à la demande. La CLI (`jarvis`/`jarvis process`) et
     `internal/store` (JSON sur disque) restent, eux, 100% locaux et
     inchangés — cette exception ne concerne que le flux web.
  3. **Notes et tâches (`internal/notes`, jalon 32) : stockées dans
     MongoDB Atlas, comme les documents.** Décision explicite de
     l'utilisateur (question posée : Atlas ou disque local), pour la même
     raison de simplicité et un accès futur depuis une app hébergée.
     **Les projets (`internal/projects`, ticket « Projets ») sont stockés
     de la même façon** (nom, description, consignes, éléments rattachés).
  4. **Emails (`internal/mail`, jalon 39) : copiés dans MongoDB Atlas**
     (corps en texte, pièces jointes jusqu'à 15 Mo), comme les documents.
     Décision explicite de l'utilisateur (question posée : lus à la
     demande ou copie dans Atlas). Le mot de passe de la boîte, lui,
     **n'est jamais enregistré en clair hors de l'hôte** : il est chiffré
     (AES-256-GCM, `internal/secretbox`) avec une clé qui ne quitte pas la
     machine (`~/.jarvis/secret.key`, 0600) — reformulé au jalon 50, la
     formulation d'avant (« ne quitte pas la machine », dans
     `~/.jarvis/mail.json`) cessait d'être vraie dès qu'une sauvegarde ou
     un second user existaient. Le tri reste fait par le modèle local.
     **Élargie (ticket « brouillons de réponse ») : Jarvis écrit des
     brouillons dans la boîte et n'envoie jamais rien.** Il les dépose par
     IMAP APPEND (flag `\Draft`) dans le dossier qui porte l'attribut
     `\Drafts`, sur une connexion à part ; la relève reste en EXAMINE.
     Jarvis n'a pas de SMTP (test de garde `TestNoSMTPAnywhere`). Le
     brouillon est aussi gardé dans Atlas, sur l'email. L'utilisateur relit
     et envoie depuis sa messagerie.
  5. **Tickets confiés à Claude Code (`internal/claudecode`, jalon 41) :
     le code du dépôt et le texte du ticket partent à l'API d'Anthropic.**
     Décision explicite de l'utilisateur ("vu que le modèle local n'est pas
     assez puissant ça serait mieux de passer par toi"), **ticket par
     ticket** (choix de l'agent). Seul le code versionné est visible :
     l'analyse lit un instantané git de main, le développement et la
     relecture la copie de travail du ticket (jamais `data/`, ni rien de
     non versionné), **et l'agent sécurité** (ticket « Agent sécurité ») le
     même instantané de main, toutes les heures si main a changé ; outils de fichiers bornés au dossier de travail
     (`Read(./**)`… — sans ce motif, Claude lit toute la machine, vérifié).
     Documents, emails, notes et identifiants ne lui sont jamais donnés.
     Après une session enfermée, Jarvis interroge le profil OAuth
     d'Anthropic (jeton seul) pour vérifier le compte du jeton renouvelé.
     Limite assumée : `go test` exécute du code écrit par Claude, sans bac à
     sable (comme pour l'agent local, cf. jalon 28).
  6. **Identité (`internal/googleauth`, jalon 45) : se connecter passe par
     Google.** Décision explicite de l'utilisateur. Ni document, ni
     contenu, ni donnée d'un environnement ne part — seulement l'échange
     d'authentification (et Google connaît déjà l'adresse du compte qui s'y
     connecte). Conséquence assumée : une application par ailleurs capable
     de tout faire hors ligne ne peut plus ouvrir de session si Google est
     injoignable, d'où le lien de secours du propriétaire écrit dans le
     journal de démarrage. Tant que `~/.jarvis/oauth.json` n'existe pas,
     l'authentification est désactivée et rien ne sort.
  7. **Marchés Polymarket (`internal/polymarket`, jalon 53) : Jarvis
     interroge l'API publique de Polymarket** (Gamma : marchés et
     recherche ; CLOB : carnets d'ordres ; **data-api : historique des
     prix**, depuis que le CLOB a retiré `/prices-history` — HTTP 410,
     constaté le 20/12/2026). Décision
     explicite de l'utilisateur (trading depuis le Luxembourg, pays non
     bloqué par Polymarket — liste officielle vérifiée le 01/11/2026).
     Au jalon 53 : lecture seule, sans compte ni clé ; une requête ne porte
     que le slug ou le jeton demandé, ou le texte d'une recherche (une
     requête d'historique : le jeton, la plage ou l'intervalle, et un
     curseur de pagination). Rien d'autre de Jarvis (documents, emails,
     notes) n'y part. `--polymarket=false` coupe toute requête, data-api
     comprise. La liste de suivi est stockée dans Atlas,
     par environnement (décision de l'utilisateur). Les jalons suivants
     (analyse par Claude avec recherche web, ordres réels) élargiront cette
     exception ; plan et décisions : `docs/plan-polymarket.md`.
  8. **Actualités des marchés (`internal/news`, `internal/collect`,
     jalon 54) : Jarvis interroge GDELT et télécharge des flux RSS**
     (Fed, BCE, BBC, Guardian, NYT, Politico, Le Monde, CoinDesk,
     Cointelegraph — liste dans `--news-feeds`). Décision explicite de
     l'utilisateur (sources : GDELT + flux d'agences ; catégories :
     politique/géopolitique, économie/banques centrales, crypto). Ce qui
     part : des mots-clés tirés des questions publiques des marchés (GDELT),
     rien du tout pour un flux (simple téléchargement). Prix, articles et
     cibles sont stockés dans Atlas, **globaux à l'instance** (données
     publiques, comme tickets et agents). `--collect=false` coupe la
     collecte, `--gdelt-url ""` GDELT seul.
  9. **Assistant (`internal/assistant`, jalon 55) : ce que l'assistant lit
     pour répondre part à l'API d'Anthropic** — la question, la
     conversation, et le contenu des documents, emails, notes et tâches
     qu'il consulte par ses outils (résultats de recherche, texte lu).
     Décision explicite de l'utilisateur (question posée : modèle local,
     modèle cloud, ou partage par sensibilité — réponse : « Let's start
     only with Claude »), qui élargit l'exception 5 : celle-ci ne donnait à
     Claude que du code. **Les événements de l'agenda qu'il lit
     (`read_calendar`, ticket « Agenda ») en font partie** (titre, heures,
     lieu, description). **Dans une conversation ouverte dans un projet,
     le nom, la description et les consignes du projet partent aussi**,
     avec les consignes de l'assistant (ticket « Projets »). **Les
     préférences retenues par l'utilisateur partent aussi, dans les
     consignes** (ticket « Assistant : retenir mes préférences ») : vers
     Anthropic avec Claude, nulle part avec un modèle local ; stockées dans
     la base comme les conversations ; l'assistant ne fait que les
     proposer, seule la validation de l'utilisateur les retient. Seul ce que l'assistant va chercher part, pas la
     base entière ; rien ne part tant qu'aucune question n'est posée **ni
     aucune consigne planifiée active** (jalon 58) — une consigne planifiée
     envoie, à son heure et sans geste de l'utilisateur, la même chose
     qu'une question. `--assistant=false` coupe tout,
     `--assistant-schedules=false` les seules consignes planifiées. Claude
     n'a aucun outil intégré (ni fichier, ni terminal, ni web) : seulement
     les outils de Jarvis. **Élargie (ticket « recherche et lecture
     web ») : sur autorisation par question** (case sous le champ,
     décochée à chaque question, `--assistant-web`), Claude reçoit aussi
     WebSearch et WebFetch de Claude Code ; les recherches et les pages
     demandées partent alors vers le web via Anthropic. Jamais pour une
     consigne planifiée ni une relance automatique ; jamais avec un modèle
     local. Risque assumé : un texte piégé pourrait faire mettre une donnée
     dans une URL ou une recherche — consigne ajoutée par le code
     (`WebNotice`), pas une garantie, d'où l'autorisation par question et
     chaque recherche et URL affichée dans le fil. Ses actions peuvent être **retenues pour
     validation** (réglage par user et par environnement, onglet
     Assistant) : elles attendent alors dans le changeset de l'utilisateur
     jusqu'à ce qu'il les valide. Il peut aussi préparer un brouillon de
     réponse à un email (`draft_email_reply`), déposé dans la boîte de
     l'utilisateur, **jamais envoyé** : un email piégé lu par l'assistant
     ne peut donc pas faire partir de message. Le destinataire n'est pas
     choisi par le modèle : c'est toujours l'expéditeur d'origine. Cette
     action est immédiate même en mode validation ; l'archivage et la
     marque « payé », eux, attendent la validation dans ce mode (audit
     SEC-12).
     Il peut aussi **créer un fichier** (`create_file` : tableur ou
     document rangé dans Documents) : la conversion est locale
     (LibreOffice) et le HTML intermédiaire ne référence aucune ressource
     distante — rien d'autre ne sort que ce que Claude a déjà écrit comme
     argument de l'outil.
     Il peut aussi **trier les documents** (ticket « Utilise Claude pour
     trier les documents ») : créer des dossiers, ranger, et **supprimer un
     doublon avéré, toujours après la validation de l'utilisateur** — même
     hors mode validation. Rien de plus ne sort : il lit ce qu'il lisait
     déjà (des extraits de 300 caractères en plus, par lots).
     **Sauf si l'utilisateur choisit un modèle
     local pour l'assistant** (réglage par user et par environnement,
     ticket « Assistant avec d'autres modèles ») : alors rien ne part, et
     l'inférence prend la file des modèles locaux.
  10. **Sauvegardes de la base (`internal/backup`, jalon 57) : une archive
     compressée de toute la base (documents, emails, notes, comptes…) peut
     partir chaque soir vers le service cloud choisi par l'utilisateur**,
     par la commande `--backup-upload-cmd` (rclone…), lancée sans shell.
     Décision explicite de l'utilisateur (ticket « MongoDB »). **Rien ne
     part tant que l'option est vide.** Jarvis ne chiffre pas l'archive :
     un remote rclone `crypt` (phrase de passe gardée hors du serveur) est
     recommandé. Depuis ce jalon, **la base de référence est la base
     MongoDB locale du serveur** (`MONGO_LOCAL_URI`) ; Atlas en est une
     réplique tenue à jour par Jarvis (`internal/dbsync`), et sert en repli
     si la base locale est injoignable au démarrage — les exceptions 2 à 4
     restent donc vraies (les mêmes données sont dans Atlas).
     Installation et restauration : `docs/base-locale.md`.
  11. **Accès depuis l'iPhone (`--public-url`, ticket « Version
     iPhone ») : les pages transitent de la machine vers les appareils du
     tailnet de l'utilisateur, par le proxy TLS local de Tailscale Serve.**
     L'application écoute toujours sur `127.0.0.1`. Le serveur de
     coordination de Tailscale ne voit que des métadonnées (appareils,
     clés). **Rien ne change tant que l'option est vide** ; elle est
     refusée sans authentification. Mise en place : `docs/iphone.md`.
  12. **Agendas (`internal/calendar`, ticket « Agenda ») : Jarvis télécharge
     les agendas ICS dont l'adresse a été configurée** (GET https seulement,
     toutes les 15 min — par exemple l'« adresse secrète au format iCal »
     d'un agenda Google). Décision explicite de l'utilisateur (ticket
     « Agenda : lire mon agenda (ICS) »). **Rien de Jarvis n'y part** : la
     requête elle-même, sans plus. Les adresses (elles suffisent à lire
     l'agenda) sont chiffrées dans `~/.jarvis/calendar.json` (0600,
     `internal/secretbox`) et jamais réaffichées ; les événements sont
     gardés **en mémoire seulement**, ni dans Atlas ni sur disque. Un agenda
     par instance, **visible du seul propriétaire** (barre latérale,
     réglages, tâches à échéance, outil de l'assistant).
     `--calendar-config ""` coupe tout.
  - *Note (pas une exception de plus)* : les **notifications**
    (`internal/notify`, ticket « Notifications ») sont stockées avec les
    autres données et ne contiennent que des dérivés de celles-ci (nom de
    fichier, titre, début de réponse). **Aucun service de push** : c'est la
    page de l'utilisateur qui sonde Jarvis toutes les 15 s, et la
    notification du navigateur est affichée localement.
  13. **Console Tailscale (`internal/netwatch`, onglet Réseau) : Jarvis lit
     l'API de Tailscale** (appareils, règles d'accès, réglages, journal des
     changements). Décision explicite de l'utilisateur. Rien ne part que
     la clé de Jarvis (`~/.jarvis/tailscale.json`, 0600), en **lecture
     seule** : une clé qui peut écrire est refusée, et hors du jeton seules
     des requêtes GET sont faites (norme). Fichier absent : aucun appel.
     Bloquer un appareil (demande de l'utilisateur) passe par une clé à part
     (`~/.jarvis/tailscale-blocage.json`, droit `devices:core` seul).
- **L'inférence locale est une ressource de machine, partagée et
  sérialisée entre environnements** (jalon 50). Les modèles ne servent
  qu'un travail à la fois sur ce matériel et un document de cinq pages
  scannées les occupe une vingtaine de minutes : la file (`internal/gate`)
  est équitable entre environnements, pas parallèle. Aucun découpage
  logiciel ne rendra l'inférence simultanée ici — la réponse au débit
  reste une machine dédiée, ou un point d'accès modèles par environnement
  (`--vlm-url`/`--llm-url` sont déjà des réglages).
- **Plusieurs environnements, plusieurs users** (jalons 42-51) : les
  données sont cloisonnées par environnement, un user n'entre que sur
  invitation, et ses modifications attendent son commit. « Tourne
  entièrement en local » reste vrai de l'exécution (l'application n'écoute
  toujours que sur `127.0.0.1` — décision de l'utilisateur), mais
  l'application n'est plus mono-utilisateur pour autant. Plan et décisions
  : `docs/plan-multi-environnement.md`.
- TDD strict : chaque paquet a ses tests avant son implémentation. Pas de
  code non testé.
- Construire à partir de primitives ; éviter les frameworks lourds et les
  dépendances qu'on ne pourrait pas remplacer en une journée.
- Reproductibilité : chaque résultat stocke le hash du document source, le
  nom et la version des modèles utilisés, et le prompt.
- Erreurs Go explicites, jamais de `panic` dans le chemin nominal.
- Chaque valeur extraite porte un score de confiance ; les valeurs sous le
  seuil sont marquées pour revue humaine, jamais acceptées silencieusement.
- Journaliser assez pour pouvoir rejouer un document et comprendre pourquoi
  un champ est sorti faux.

## Architecture (3 étages strictement séparés, testables isolément)

1. **Triage** — détecte si le PDF a déjà une couche texte exploitable
   (via pdftotext/pdfium). Score explicite, pas d'heuristique cachée dans une
   condition. Si oui, on saute l'OCR.
2. **Parsing** — pour les pages sans texte fiable : rendu page → PNG 200 DPI,
   puis appel à un modèle VLM de document servi localement (llama.cpp
   server, API compatible OpenAI) qui renvoie du Markdown/HTML fidèle au
   layout.
3. **Extraction** — LLM texte local (llama.cpp server), décodage contraint
   par JSON Schema (grammars/guided decoding). Le schéma est dérivé de
   structs Go, via un registre extensible par type de document.

Le code Go orchestre ; chaque modèle est un service HTTP exposé comme un
port Go (interface) avec une implémentation HTTP et une implémentation fake
pour les tests. **Aucun test ne doit nécessiter de GPU.**

## Non-goals
- ~~Pas d'interface web tant que la chaîne CLI ne donne pas de bons
  résultats.~~ Levé : la CLI donne de bons résultats (jalons 1-7), une
  interface web a été demandée et construite (`cmd/jarvisweb`, cf.
  "Application web unifiée" dans `docs/jalons.md`) sur le stack déjà prévu ici (net/http + chi +
  templ + HTMX).
- Pas de base vectorielle, pas de RAG — c'est un problème d'extraction, pas
  de recherche.
- Choix de modèle toujours argumenté (licence, empreinte VRAM, scores
  OmniDocBench/olmOCR-Bench), jamais décidé unilatéralement.
- Pas de logique d'extraction en dur par regex dans l'étage 3 sans le
  signaler explicitement comme décision assumée.

## Process de travail
- Découpage en jalons livrables, du plus petit au plus grand. Les tickets
  passent par le cycle automatique (analyse, développement, vérification,
  relecture, déploiement, push) ; un ticket à la fois, cf. « Décisions et
  règles en vigueur ».
- TDD strict : tests écrits avant l'implémentation pour chaque paquet
  (rouge → vert), commit + push à chaque jalon terminé.
- **Une seule branche, options éteintes, test avant prod** : voir la règle
  forte en tête des « Contraintes non négociables ».

## Décisions et règles en vigueur
Ce qui vaut aujourd'hui, tiré des jalons (origine entre parenthèses ; le
pourquoi et le détail sont dans `docs/jalons.md`, à chercher par grep).
En cas de contradiction avec l'historique, cette section fait foi.

**Tickets (cycle « l'application s'auto-écrit »)**
- Pilote automatique sans relecture humaine : plan validé, développement,
  vérification refaite par Jarvis, relecture, déploiement (essai à blanc,
  retour arrière) et push automatique de main, jamais forcé
  (`--ticket-auto-push` ; « Tickets sans relecture », 29/12/2026). Un
  travail refusé par la relecture n'est jamais mis en service : échec,
  relancé avec la raison.
- Un ticket à la fois : un ticket entamé tient la file jusqu'à être
  déployé, en échec ou annulé ; les autres passent « en file ». Rien ne
  reste non commité sur sa branche ; main est intégré au début de chaque
  développement (« Un ticket à la fois », 29/12/2026).
- Relances automatiques bornées des tickets en échec
  (`--ticket-auto-retry`, délai croissant) ; reprise automatique après la
  limite d'usage de Claude (statut `pause_claude`).
- Sans authentification, un diff attend « Mettre en service »
  (`DeployHold`, SEC-05, Audit 04). **Levé provisoirement** par
  `~/.jarvis/deploiement-sans-connexion` (31/12/2026) : ne pas inverser le
  défaut du code, ne pas recréer ce fichier s'il a été effacé ; l'effacer
  une fois `oauth.json` en place.
- Un ticket en Review montre fichiers (sensibles signalés), relecture,
  vérification et diff au-dessus de « Mettre en service » ; pas de diff
  visible, pas de bouton (Sécu validation-deploiement-sans-diff-visible).
  La liste des fichiers vient de `ChangedPaths`, pas du diff coupé ; un
  diff tronqué exige une confirmation, vérifiée aussi par le serveur.
- Un diff qui touche `go.mod`/`go.sum`/`go.work` n'est jamais déployé
  seul : il attend un clic (SEC-04, Audit 06). Aucune dépendance nouvelle
  sans validation humaine. De même pour `.claude/`, `.mcp.json` et
  `CLAUDE.local.md` (réglages de Claude Code) ; les sessions Claude ne
  chargent que `--setting-sources user`, jamais `project`.
- Le déploiement compile un export neuf du commit contrôlé, jamais la
  copie où les tests ont tourné ; main avance jusqu'à ce commit exact
  (« Sécu deploy-toctou », 01/01/2027).
- Aucun lien symbolique versionné n'est jamais déployé, même après un
  clic : refus à la fin du développement et dans `Deploy` ; `Export`
  refuse le commit (`ls-tree`, puis l'arbre exporté) (« Sécu
  deploy-export-lien-symbolique-hors-commi », 01/01/2027).
- Jamais de cgo : vérification et compilation de production avec
  `CGO_ENABLED=0`, sans `CGO_*`/`CC`/`CXX` de l'hôte ; `GoBuild` refuse un
  arbre avec `import "C"` ou un source non Go (`.c`, `.h`, `.s`,
  `.syso`…), la fin du développement et `Deploy` refusent un tel diff
  (`tickets.ErrCgoRefused`), même validé (« Sécu
  deploy-cgo-include-hors-commit », 01/01/2027).
- Tickets et agents globaux à l'instance, réservés au propriétaire
  (jalon 50).

**Code**
- TDD strict ; une règle d'architecture s'écrit comme un test (« norme =
  un test », jalon 9), avec un message qui dit quoi faire.
- Un flag va dans la structure de son domaine de `cmd/jarvisapp/flags.go` ;
  `testdata/flags.golden` se régénère délibérément
  (`HOME=/home/jarvis-test go run ./cmd/jarvisapp -h`, sans la première
  ligne). Un câblage va dans un `wire_*.go` testé, pas dans `run` ;
  `main.go` ≤ 400 lignes, `jobs.go` ≤ 500 (Audit 17).
- Tout JavaScript va dans `cmd/jarvisapp/static/app.js`, jamais inline ;
  htmx sans `eval` (CSP complète, Audit 16).
- `templ.Raw` seulement avec une preuve d'échappement (test avec un
  `<script>`) et une entrée dans `allowedTemplRaw` ; aucune action en
  `GET` (Audit 12). Le texte d'un tiers ou d'un modèle est toujours
  échappé.
- Les sous-processus passent par `internal/safecmd` (environnement en
  liste blanche, groupe tué au délai, Audit 08) ; le code non fiable et les
  conversions par `internal/sandbox` (Audit 15) ; Claude n'y a jamais
  l'écriture sur ses réglages ni ses binaires (dossier de configuration
  jetable par session, norme
  `TestSandboxPolicy_NothingClaudeExecutesIsWritable`).
- Un jeton OAuth ne revient d'une session sur l'hôte que s'il désigne le
  même compte et la même organisation ; tout doute est un refus (« Sécu
  sandbox-claude-jeton-oauth-substitue-hot », 01/01/2027).
- Les écritures de la machine sont ciblées (`$set` d'un champ), jamais un
  `Update` qui réécrirait ce qu'un humain a posé entre-temps (jalons 23,
  39).
- Chaque store : `FakeStore` et `MongoStore` sous le même contrat, contrat
  d'isolation par environnement, norme « aucune méthode sans portée »
  (jalons 43-44).
- Les modifications humaines de données passent par le journal et le
  changeset ; une action (déposer un fichier, relancer, créer un dossier)
  reste immédiate (jalons 46-49).
- Les instances de contrôle (essai à blanc du déploiement, relecture
  visuelle) coupent chaque nouvelle fonction de fond et écrivent dans des
  collections `*_check` (test de garde pour chacune) ; base jetable, sans
  réseau ni secret d'environnement (jamais `MONGO_*`) ; la relecture
  visuelle ne tourne qu'après une relecture du code favorable.
- Un morceau inachevé se gère par une option d'activation, pas par une
  branche (une seule branche : `main`).
- Journal : `log/slog` avec la portée dans le contexte
  (`logging.WithJob`/`WithTicket`) ; un paquet migré entre dans
  `slogMigrated` (norme), jamais de `fmt.Fprintf(os.Stderr` ni de
  `log.Printf` (Audit 19).

**Documents**
- Un nouveau paquet de `cmd/` ou `internal/` est décrit dans
  `docs/architecture-et-fonctionnalites.md` (norme).
- Audit : ne jamais renuméroter le plan de remédiation ; un constat
  corrigé est marqué « (corrigé) », sa section reste.
- `docs/recette.md` : dater un point quand on le vérifie, ne jamais
  renuméroter, ajouter à la fin.
- Détail d'un ticket dans `docs/jalons.md`, entrée courte ici (norme
  `internal/projectinfo/claudemd_norm_test.go`).

**Infrastructure**
- Base MongoDB locale de référence, Atlas en réplique et en repli au
  démarrage (jalon 57). `jobs` et `jobs_files.*` restent en local
  seulement (`--db-local-only`) : **ne jamais les passer à `Mirror`
  depuis Atlas, il supprimerait la bibliothèque** (30/12/2026).
- Instance de test : portable dédié du tailnet, même `main`, base et modèles
  à lui, données fictives, sans Atlas, mail, GitHub ni tickets ; mise à jour
  par `scripts/test_deploy.sh` (`docs/instance-de-test.md`).
- Serveur actuel : Linux (WSL2) sous systemd. LibreOffice et
  `heif-convert` installés hors apt (`~/.local/opt/libreoffice`, lanceurs
  dans `~/go/bin`), pas mis à jour par apt (30/12/2026).

**Où trouver le reste**
- `docs/architecture-et-fonctionnalites.md` : paquets, flux sortants,
  écrans.
- `docs/jalons.md` : historique complet des jalons et tickets, setup des
  modèles, options de l'application.
- `docs/recette.md` : ce qui reste à vérifier en conditions réelles.
- `docs/audit-securite-qualite.md`, `docs/plan-multi-environnement.md`,
  `docs/plan-polymarket.md`, `docs/base-locale.md`, `docs/iphone.md`.

## État des jalons
Historique complet (jalons 1 à 58 et tickets) : `docs/jalons.md`. Ici, une
entrée de quelques lignes par ticket récent ; le détail va dans
`docs/jalons.md` (norme `claudemd_norm_test.go` : 12 lignes par entrée, 700
lignes en tout). Reste à valider en conditions réelles : `docs/recette.md`.

- **Glisser-déposer dans Documents (ticket « Drag and drop folder ») : fait (02/01/2027).**
  - Dossiers (arbre, tuiles) et documents se lâchent sur un dossier de
    l'arbre, la Racine, une tuile ou le fil d'Ariane ; `MoveFolder` /
    `MoveDocuments` inchangés (refus affichés, journal), `then=stay`.
  - Option `features.FolderDragDrop`, éteinte : page et réponses d'avant.

- **Onglet Carte de l'Admin (ticket « Understand everything ») : fait (02/01/2027).**
  - `internal/appmap` : analyse statique (`go/parser`) des paquets, routes
    et collections, plus la doc d'architecture ; ni modèle, ni envoi. Le
    module GitHub n'est pas intégré (dépendance, JavaScript, flux sortant).
  - Option `features.AppMap`, éteinte : ni onglet, ni route, rien n'est lu.
  - Reste : des explications rédigées par Claude seraient un nouveau flux
    sortant, à décider par l'utilisateur (ticket à part).

- **Onglet Réseau (surveillance de Tailscale) : fait (02/01/2027).**
  - La surveillance ne fait que **lire** (`readOnlyCommands`, norme) ;
    lecture partielle = erreur, jamais « tout va bien ».
  - Option `features.Network` : éteinte, rien n'est lu ; allumée, la
    première lecture suit en quelques secondes, sans redémarrage.
  - Console par l'API (`console.go`, exception n° 13), lue toutes les 15
    min ; muette, la dernière lecture sert 3 h, puis un constat le dit.
  - Option `features.NetworkBlock` : chaque connexion signalée (retour après
    2 min d'absence, lecture chaque minute), bouton « Bloquer » (`block.go`).
    Jarvis ne sait que **fermer** : rétablir se fait dans la console. Exige
    la connexion Google.
  - Reste : point de sortie.

- **Ticket « Audit 18 — CLAUDE.md court, historique dans `docs/jalons.md` [QUA-06] » : fait.**
  - Historique déplacé tel quel dans `docs/jalons.md` ; CLAUDE.md garde
    contexte, contraintes, exceptions et règles en vigueur ; la page
    Architecture et son empreinte lisent les deux fichiers ; norme de
    taille.
- **Ticket « Audit 19 — `log/slog` avec job, ticket et environnement [QUA-09] » : fait.**
  - `internal/logging` : handler `slog` qui ajoute `env`/`user` (portée)
    et `job`/`ticket` (`WithJob`/`WithTicket`) ; `--log-format text|json`.
  - `main.go`, `internal/webapp`, `internal/tickets` migrés ; les autres
    passent par `slog.SetDefault`, sans attributs de portée.
- **Ticket « Audit 20 — Contrats `agents`/`changes`, mutations, couverture [QUA-10, QUA-04, QUA-08] » : fait.**
  - Contrats fake/Mongo pour `agents` (prompts) et `changes` (journal,
    changeset) ; `FakeJournal` sans environnement ne rend plus rien.
  - Tests « pas vus rouges » des jalons 30, 31, 32, 34, 55 mutés : vus
    rouges, sauf les `MongoStore` d'`agents`/`notes` (sans `MONGO_URI`,
    REC-22) ; tableau dans `docs/jalons.md`.
  - `make cover-integration` (REC-22) ; tests `accounts`, `trading`.
- **Ticket « Sécu mail-config-non-proprietaire — réglages de la boîte mail [haute] » : fait.**
  - `/emails/settings` et `/emails/sync` réservés au propriétaire
    (handlers + `requiresOwner`) ; le mot de passe enregistré n'est
    réemployé que si l'adresse et l'hôte normalisés sont inchangés.
- **Ticket « Sécu validation-deploiement-sans-diff-visible [moyenne] » : fait.**
  - La fiche d'un ticket « Diff à valider » montre fichiers touchés
    (sensibles en tête), relecture, rapport et diff avant « Mettre en
    service » ; sans diff visible, pas de bouton (`tickets.SensitiveFiles`).
- **Ticket « Type de ticket » : fait.**
  - `tickets.Kind` (liste fermée) : choisi à la création, changé à toute
    étape (`Store.SetKind`, jamais `Update`) ; anciens tickets déduits du
    titre (« Audit », « Sécu ») ; filtre `?kind=` combiné à `?status=`.
- **Ticket « Sécu sec04-detection-go-mod-prefixes-git [moyenne] » : fait.**
  - SEC-04 décide sur `workspace.ChangedPaths` (`--name-only -z`) +
    `tickets.ModulePaths`, plus sur les en-têtes du diff ; `Diff` force
    les préfixes `a/`/`b/`, sans couleur.
- **Ticket « Sécu sandbox-claude-dirs-ecriture-persistance [haute] » : fait.**
  - Session enfermée : binaires de Claude, réglages et extensions
    (`settings*.json`, `plugins/`, `hooks/`…) en lecture seule
    (`Policy.Protect`), `~/.claude.json` par une copie jetable
    (`Policy.Replace`) ; `--settings {"disableAllHooks":true}` partout.
- **Ticket « Sécu sandbox-evasion-gitdir-worktree — git ne lit plus le `.git` d'une copie [haute] » : fait.**
  - Dans une copie, gitdir imposé par Jarvis (`GIT_DIR`, trouvé côté dépôt
    principal), `.git` contrôlé (`ErrTampered` sinon), ni fsmonitor ni
    hooks ni configuration globale, environnement `safecmd.Env` ;
    `<copie>/.git` en lecture seule dans le bac à sable.
  - Dépôt `.git` imbriqué refusé, jamais de descente dans un sous-module.
- **Ticket « Sécu fichiers-sensibles-masques-par-diff-tronque [moyenne] » : fait.**
  - `Ticket.ChangedFiles` (liste complète, `ChangedPaths`) fait foi pour la
    page et la reprise ; diff gardé dans l'ordre sensibles, ordinaires,
    générés, puis coupé ; fichiers hors diff signalés.
  - `AcceptReviewed` refuse un diff vide (`ErrNoDiff`) et un diff tronqué
    sans confirmation (`?clipped=1`, `ErrClippedDiffNotConfirmed`).
- **Ticket « Sécu deploy-toctou-copie-modifiee-apres-controle [haute] » : fait.**
  - Copie propre exigée et commit noté après `SyncWithBase` ; vérification
    dans un export jetable de ce commit, compilation dans un export neuf
    (`workspace.Manager.Export`), `GoBuild` sans secret avec
    `GOTOOLCHAIN=local`, `-mod=readonly`, `GOPROXY=off`.
  - `Promote(id, commit)` : main avance jusqu'à ce commit exact, sinon
    retour arrière.
- **Ticket « Sécu sandbox-claude-config-liste-noire-incomp [haute] » : fait.**
  - Liste blanche : chaque session enfermée a un `CLAUDE_CONFIG_DIR`
    jetable (copie des identifiants et de l'état) ; `~/.claude`,
    `$CLAUDE_CONFIG_DIR` et `~/.claude.json` de l'hôte masqués.
  - Après la session, seul le jeton OAuth renouvelé (`claudeAiOauth`)
    revient, validé et si l'hôte n'a pas changé ; REC-25.
- **Ticket « Sécu sandbox-claude-project-settings-copie [haute] » : fait.**
  - `--setting-sources user` (test de garde) ; session refusée sur un
    dossier avec `.claude` non vide, `.mcp.json` ou `CLAUDE.local.md` ;
    `<copie>/.claude` vide et en lecture seule (vérification, développement).
  - Ces chemins sont sensibles et retenus pour un clic, comme SEC-04
    (`ErrAgentConfigNeedsApproval`) ; les agents lisent CLAUDE.md eux-mêmes.
- **Ticket « Sécu relecture-auto-diff-tronque-fichiers-sen [haute] » : fait.**
  - Diff de relecture par `tickets.ReviewDiff` (sensibles en tête, jamais
    retirés, coupé) ; fichiers touchés et sensibles en tête du prompt.
  - Diff relu tronqué ou sensible non vu en entier
    (`ReviewResult.Incomplete`) : jamais déployé seul, attend un clic.
- **Ticket « Sécu deploy-export-lien-symbolique-hors-commi [haute] » : fait.**
  - Aucun lien symbolique versionné n'est vérifié, compilé ni déployé :
    `Export` refuse un commit qui en contient (`ls-tree` mode 120000,
    puis `Lstat` de l'arbre exporté, `workspace.ErrSymlink`).
  - Fin du développement : diff renvoyé à l'agent ; `Deploy` refuse
    (`tickets.ErrSymlinkRefused`), même validé ; liens sensibles en revue.
- **Ticket « Sécu sandbox-claude-jeton-oauth-substitue-hot [haute] » : fait.**
  - Le jeton renouvelé d'une session n'est recopié que si son profil OAuth
    (`api.anthropic.com/api/oauth/profile`) donne le compte et
    l'organisation de l'hôte (`oauthAccount` de l'état de l'hôte, sinon
    profil du jeton d'origine) ; refus par défaut, hôte sans
    `claudeAiOauth` compris ; REC-26.
- **Ticket « Sécu deploy-cgo-include-hors-commit [haute] » : fait.**
  - `CGO_ENABLED=0` en vérification et en production, réglages C de l'hôte
    retirés ; `GoBuild` refuse `import "C"` et tout source non Go.
  - Fin du développement : diff renvoyé à l'agent ; `Deploy` refuse
    (`tickets.ErrCgoRefused`), même validé.
- **Ticket « Sécu relecture-templ-fraicheur-dossier-ignore — un _templ.go n'est « généré » que si templ l'a recréé [haute] » : fait.**
  - `FreshTempl` supprime les candidats avant `templ generate` ; frais =
    recréé et identique octet pour octet ; remise en état garantie.
  - `IsTemplGeneratedPath` et `templCandidate` refusent `.x`, `_x`,
    `vendor`, `node_modules`, `testdata`.
- **Ticket « Sécu relecture-visuelle-env-hote-code-non-rel — instances de contrôle sans secret, sans vraie base, sans réseau [haute] » : fait.**
  - `MultiReviewer` s'arrête au premier refus ou échec : le binaire d'un
    ticket n'est lancé qu'après une relecture du code favorable.
  - Instances de contrôle : environnement `safecmd.Env` sans `MONGO_*`,
    `mongod` jetable par socket Unix (`--check-mongod`), `--unshare-net`,
    écoute `--listen-socket` relayée par un proxy local de l'hôte.
- **Ticket « Sécu relecture-multireviewer-echec-vaut-accep — une relecture du code en échec ne vaut jamais acceptation [haute] » : fait.**
  - `MultiReviewer` : l'échec du premier relecteur (code) remonte en
    erreur, donc `Manager.review` donne « Relecture impossible »
    (`Approved=false`) : revue humaine, et en pilote automatique échec,
    jamais déployé ; une relecture complémentaire (visuelle) en échec reste
    sans poids ; un `MultiReviewer` vide n'accepte rien.
  - Tests : `TestMultiReviewer_StopsAfterFailure`,
    `TestManager_FailedCodeReviewNeverAutoDeploys`.
- **Ticket « Fonctionnalités et instance de test » (02/01/2027) : fait.**
  - `internal/features` et Admin > Fonctionnalités : nouveautés éteintes par
    défaut, réglage par machine, sans redémarrage ; norme sur les options.
  - Machine de test (`docs/instance-de-test.md`, `scripts/test_deploy.sh`).
  - Schéma d'Architecture : machine de test (joignable, version),
    fonctionnalités allumées, systemd au lieu du lanceur sous Linux, base
    locale quand `MONGO_URI` désigne la machine.

## Décisions tranchées
- Granularité des résultats : **un JSON par page**, plus la vue fusionnée
  du document (`Merged`, jalon 11).
- Stratégie d'échec d'étage : **échec immédiat**, pas de retry — le
  document/la page est marqué en échec et passe en revue humaine.
- Stockage (phase 1) : **fichiers JSON sur disque**, un par page, + logs
  — implémenté au jalon 6 (`internal/store`, flag `--out-dir`).

- **Moteur de serving des modèles : llama.cpp server** (binaire natif,
  accélération Metal, API compatible OpenAI, JSON Schema via grammars).
  Remplace vLLM partout dans ce document et dans le code — vLLM ne tourne
  pas sur Apple Silicon (pas de CUDA). Les ports Go (interfaces VLM/LLM)
  restent inchangés : seule l'implémentation HTTP cible change de backend.
- **Stockage phase 2 : MongoDB Atlas — portée élargie au jalon 12.**
  Décision initiale (jalon 3) : seuls les résultats extraits validés
  pourraient être synchronisés vers Atlas, jamais les PDF sources.
  **Révisée explicitement par l'utilisateur au jalon 12** : les documents
  uploadés via `cmd/jarvisweb` (PDF sources compris) sont désormais aussi
  stockés dans Atlas — voir "Contraintes non négociables" en tête de
  document pour la formulation à jour. Toute inférence (VLM, LLM) continue
  de tourner en local via llama.cpp, sans exception. La CLI et
  `internal/store` (JSON sur disque, `jarvis process --out-dir`) restent
  100% locaux, non concernés par cette bascule.

## Décisions en attente
- Stratégie bbox pour les pages **scannées** (VLM) — voir jalon 7
  (`docs/jalons.md`). Résolu pour le texte natif ; pas pour les pages VLM.
- Schéma de sortie exact des futurs types de documents au-delà de
  Facture (pièce d'identité, correspondance, document technique...) —
  le mécanisme (registre + dérivation) est en place, chaque nouveau type
  s'ajoute au besoin.
- Infrastructure MongoDB multi-provider + copie locale périodique
  (mentionnée par l'utilisateur au jalon 12) — **en partie résolue au
  jalon 57** : base locale de référence, Atlas en réplique, sauvegarde
  quotidienne locale et envoi vers un service cloud par une commande
  configurée. Reste : le choix du ou des services cloud (à configurer par
  l'utilisateur, `--backup-upload-cmd`).
