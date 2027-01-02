# Audit sécurité et qualité de Jarvis

Audit du code de Jarvis (ticket « Audit sécurité et qualité », 29/12/2026).
Document de travail : chaque constat est rédigé pour devenir un ticket.
**Aucune correction n'est appliquée par ce ticket** — elles méritent
chacune leur TDD et leur relecture.

Ce document est gardé par une norme
(`internal/projectinfo/docs_norm_test.go`) : chaque constat a une gravité,
un emplacement qui existe, un constat et une recommandation, et figure dans
la synthèse. Les numéros de ligne cités sont ceux du commit audité ; ils
dériveront, seul le fichier est vérifié par le test. Quand un constat est
corrigé, le marquer « (corrigé) » dans son titre et sa synthèse, dans le
même ticket que la correction, sans retirer sa section : la norme compte
les constats et les tickets d'audit les lisent.

Par prudence (le dépôt est poussé sur GitHub), les faiblesses sont décrites
sans recette d'exploitation, et ce document ne contient ni secret, ni
adresse, ni URI.

## Résumé

Jarvis est un code sain sur l'essentiel : ports et fakes partout, contrats
Fake/Mongo partagés, normes réflexives (portée obligatoire, contrôle
d'origine sur toutes les routes modifiantes, isolation des instances de
contrôle), échappement systématique des contenus de tiers, secrets de la
boîte mail chiffrés. La suite de tests passe (après correction d'un test
intermittent, cf. QUA-11), `gofmt` et `go vet` sont propres.

Le risque principal tient à une **combinaison** : authentification
désactivée par défaut, pilote automatique des tickets actif par défaut, et
un agent (Claude Code) qui exécute du code écrit par un modèle avec tout
l'environnement de l'application. Un attaquant qui obtient d'une manière ou
d'une autre une requête « de même origine » vers Jarvis peut lire les
données et faire écrire puis déployer du code.

Les trois priorités :

1. **Contrôler l'en-tête `Host`** (SEC-01) et poser les en-têtes
   anti-encadrement (SEC-02) — ferme les deux façons connues de faire
   passer une page web hostile pour Jarvis lui-même.
2. **Vider l'environnement du CLI de Claude** et retirer `go mod tidy` de
   ses outils (SEC-03, SEC-04).
3. **Pas de déploiement automatique sans authentification** (SEC-05).

## Périmètre et méthode

- **Commit audité** : `20e9750` (branche `main`, 29/12/2026).
- **Périmètre** : tout `cmd/` et `internal/` (3 binaires, 52 paquets
  internes), `scripts/`, `Makefile`, `go.mod`. Les fichiers générés
  (`*_templ.go`) ne sont pas relus, leurs sources `.templ` le sont.
- **Méthode** :
  - lecture ciblée des points d'entrée (routeur, middlewares, authentification,
    sous-processus, clients HTTP, écriture de fichiers sensibles, outils des
    agents) ;
  - inventaires par recherche dans le code (annexes) : `exec.Command`,
    `templ.Raw`, permissions des fichiers, clients HTTP et bornes de taille,
    routes `GET` ;
  - outils : `gofmt -l .`, `go vet ./...`, `go build ./...`,
    `go test -cover ./...` (sans `-tags=integration`, sans secret) ;
  - chaque constat a été vérifié dans le code avant d'être écrit ; en cas de
    doute, il est marqué « à confirmer ».
- **Non exécuté** :
  - `govulncheck` et `staticcheck` : absents de la machine, et ce ticket
    n'ajoute pas de dépendance (cf. SEC-15, QUA-07) ;
  - tests d'intégration (Atlas, base locale, `mongodump`), tests `claude`,
    `polymarket`, `news` : secrets et réseau non fournis à l'audit ;
  - aucun essai d'exploitation réel (navigateur, rebinding, encadrement) :
    les constats SEC-01 et SEC-02 sont déduits du code.

## Synthèse des constats

Effort : S (moins d'une demi-journée), M (une à deux journées), L (plus).
Priorité : 1 (immédiat), 2 (court terme), 3 (fond).

| ID | Titre | Gravité | Effort | Priorité |
|----|-------|---------|--------|----------|
| SEC-01 | Aucun contrôle de l'en-tête Host (rebinding DNS) (corrigé) | haute | S | 1 |
| SEC-02 | Pages encadrables (clickjacking), en-têtes de sécurité absents (corrigé) | moyenne | S | 1 |
| SEC-03 | Le CLI de Claude hérite de tout l'environnement de l'application (corrigé) | haute | S | 1 |
| SEC-04 | `go mod tidy` autorisé à l'agent de développement Claude (corrigé) | moyenne | S | 2 |
| SEC-05 | Pilote automatique actif sans authentification (corrigé) | haute | S | 1 |
| SEC-06 | Authentification désactivée par défaut, sans avertissement visible | moyenne | S | 2 |
| SEC-07 | Serveur HTTP sans délais ni arrêt propre (corrigé) | faible | S | 2 |
| SEC-08 | Requête sans `Sec-Fetch-Site` ni `Origin` acceptée | info | S | 3 |
| SEC-09 | Usages de `templ.Raw` non verrouillés par une norme (corrigé) | info | S | 2 |
| SEC-10 | Sous-processus : environnement hérité, groupe de processus non tué (corrigé) | faible | M | 2 |
| SEC-11 | Journaux lisibles par tous, lien de secours écrit dedans (corrigé) | moyenne | S | 1 |
| SEC-12 | Actions directes de l'assistant hors mode validation (corrigé) | moyenne | S | 2 |
| SEC-13 | Fichiers non fiables convertis sans bac à sable (corrigé) | moyenne | L | 3 |
| SEC-14 | Réponses HTTP lues sans borne de taille (corrigé) | faible | S | 2 |
| SEC-15 | Vulnérabilités des dépendances jamais vérifiées (corrigé) | faible | S | 2 |
| SEC-16 | Routes GET à effet de bord (corrigé) | info | S | 3 |
| SEC-17 | Code écrit par un modèle exécuté sans bac à sable (corrigé) | haute | L | 3 |
| QUA-01 | Tests d'intégration Mongo en échec (`_id` des jobs) (corrigé) | moyenne | M | 2 |
| QUA-02 | Fichiers trop longs (`main.go`, `jobs.go`) (corrigé) | faible | M | 3 |
| QUA-03 | Goroutines de fond sans arrêt coordonné (corrigé) | faible | M | 2 |
| QUA-04 | Tests écrits en même temps que leur code (corrigé) | faible | M | 3 |
| QUA-05 | Validations réelles manquantes (corrigé) | moyenne | M | 2 |
| QUA-06 | CLAUDE.md surdimensionné (corrigé) | faible | M | 3 |
| QUA-07 | Pas d'analyse statique au-delà de `go vet` (corrigé) | faible | S | 2 |
| QUA-08 | Couverture faible de quelques paquets (corrigé) | faible | M | 3 |
| QUA-09 | Journalisation non structurée (corrigé) | faible | L | 3 |
| QUA-10 | Stores sans contrat Fake/Mongo partagé (corrigé) | faible | M | 3 |
| QUA-11 | Test intermittent dans `internal/notes` (corrigé) | info | S | 1 |

## Sécurité

### SEC-01 — Aucun contrôle de l'en-tête Host (rebinding DNS) (corrigé)
**Gravité** : haute
**Emplacement** : `cmd/jarvisapp/server.go:185`, `internal/webguard/webguard.go:96`, `cmd/jarvisapp/tailnet.go`, `cmd/jarvisapp/main.go:1031`
**Constat** : aucun middleware ne vérifie que l'hôte demandé (`r.Host`) est
bien celui de Jarvis. Le contrôle d'origine (`webguard`) compare l'origine à
`r.Host` lui-même, et le filtre « Tailscale seulement » (`tailnet.go`) ne
regarde que l'adresse de l'appelant — or un navigateur de la machine se
connecte bien depuis 127.0.0.1. Une page web dont le nom de domaine se
met à résoudre vers la machine (technique dite de « rebinding DNS ») devient
alors, pour le navigateur, de même origine que Jarvis : `Sec-Fetch-Site`
vaut `same-origin` et toutes les protections laissent passer. Sans
authentification (défaut, cf. SEC-06), elle peut lire documents et emails et
créer un ticket, que la relève et le pilote automatique feraient développer
et déployer (SEC-05). Avec l'authentification, le cookie de session est lié
au nom d'hôte et n'est pas envoyé : le risque tombe fortement.
**Recommandation** : middleware `webguard.Host`, monté **avant** tous les
autres, avec une liste blanche : `127.0.0.1:<port>`, `localhost:<port>`,
`[::1]:<port>`, l'hôte de `--public-url`, et le nom/adresse Tailscale de la
machine (nouvelle option `--allowed-hosts`, ou dérivé de `--addr`) ; tout
autre hôte → 421. Norme `chi.Walk` comme au jalon 42 (chaque route, `GET`
compris, refuse un hôte inconnu), y compris les fichiers statiques et les
caméras. Le serveur MCP de l'assistant (`internal/mcp/mcp.go`) est déjà
protégé par un jeton par session : le noter dans le test. Effort S.
**Correction** : `webguard.Hosts`, monté avant tous les autres contrôles
(filtre Tailscale compris) par `frontHandler` (`cmd/jarvisapp/front.go`),
répond 421 à tout hôte hors liste — adresses IP de bouclage, de la machine
et des plages Tailscale (une IP littérale n'est pas rebindable), `localhost`,
hôte de `--public-url`, nom de la machine et `--allowed-hosts` (aussi
`allowed_hosts` dans le lanceur) ; le port est ignoré. Norme
`TestEveryRoute_RejectsUnknownHost` (chaque route, toutes méthodes,
statiques et caméras comprises), qui note la protection du serveur MCP.

### SEC-02 — Pages encadrables (clickjacking), en-têtes de sécurité absents (corrigé)
**Gravité** : moyenne
**Emplacement** : `cmd/jarvisapp/server.go:185`, `cmd/jarvisapp/files.go:221`, `cmd/jarvisapp/templates/upload.templ:80`
**Constat** : seules les pages d'aperçu posent une CSP et `nosniff`. Les
autres pages n'ont ni `X-Frame-Options`, ni `frame-ancestors`, ni
`Referrer-Policy`. Une page tierce peut encadrer Jarvis et faire cliquer
l'utilisateur sur un bouton (commiter un changeset, relancer, supprimer…).
Le contrôle d'origine ne l'empêche pas : un clic dans le cadre est une
requête de même origine.
**Recommandation** : middleware global posant
`Content-Security-Policy: frame-ancestors 'self'` (les aperçus sont
encadrés par Jarvis lui-même), `X-Frame-Options: SAMEORIGIN`,
`X-Content-Type-Options: nosniff`, `Referrer-Policy: same-origin` ; test
qui vérifie ces en-têtes sur chaque route `GET` (`chi.Walk`). Plus tard :
CSP complète (`script-src 'self'`), qui demande de sortir le script inline
d'`upload.templ` et le zoom inline du diagramme dans des fichiers
statiques. Effort S (puis M pour la CSP complète).
**Correction** : `webguard.SecurityHeaders`, monté par `frontHandler`
(`cmd/jarvisapp/front.go`) autour de tout (contrôle d'hôte, fichiers
statiques et caméras compris), pose `Content-Security-Policy:
frame-ancestors 'self'`, `X-Frame-Options: SAMEORIGIN`,
`X-Content-Type-Options: nosniff` et `Referrer-Policy: same-origin` sur
chaque réponse ; les CSP propres aux aperçus (`sandboxCSP`,
`previewUnavailable`) reprennent `frame-ancestors 'self'`, et le proxy des
caméras retire les en-têtes de go2rtc. Norme
`TestEveryGETRoute_SetsSecurityHeaders` (`chi.Walk`) ; les aperçus restent
encadrables par Jarvis (`TestPreviews_StillFramableBySelf`).
**Correction (point 16, CSP complète)** : `SecurityHeaders` pose
`webguard.PageCSP` (`default-src 'self'`, `script-src 'self'` sans
`'unsafe-inline'` ni `'unsafe-eval'`, `base-uri 'self'`, `frame-ancestors
'self'`) ; tous les scripts et gestionnaires `on…=` inline sont sortis dans
`cmd/jarvisapp/static/app.js` (délégation sur `document`, attributs
`data-action`/`data-confirm`/`data-autosubmit`/`data-fallback`…,
`htmx.onLoad`), `allowEval` et `allowScriptTags` d'htmx sont coupés, et le
`templ.Raw` d'`upload.templ` a disparu. Normes
`TestTemplates_NoInlineScriptOrHandler` (gabarits) et
`TestRenderedPages_NoInlineScriptOrHandler` (toutes les pages rendues).
Restent admis : les styles inline (`style-src 'unsafe-inline'`). Le PDF
servi à la visionneuse du navigateur ne porte que `frame-ancestors 'self'`.

### SEC-03 — Le CLI de Claude hérite de tout l'environnement de l'application (corrigé)
**Gravité** : haute
**Emplacement** : `internal/claudecode/cli.go:150`, `internal/claudecode/agents.go:23`
**Constat** : `CLI.Run` lance `claude` sans `cmd.Env` : le processus hérite
de tout l'environnement de `jarvisapp`, dont les URI MongoDB (avec leurs
identifiants). L'agent de développement a le droit de lancer `go test`,
donc d'exécuter du code qu'il vient d'écrire ; ce code peut lire
l'environnement et les fichiers de `~/.jarvis` (clé de chiffrement,
configuration OAuth, configuration du lanceur) et les envoyer sur le
réseau. Le texte d'un ticket (ou d'un contenu qu'il cite) peut orienter ce
que le modèle écrit. À comparer avec `internal/workspace/checker.go` et
`internal/backup/dumper.go`, qui vident l'environnement.
**Recommandation** : `cmd.Env` sur liste blanche (`PATH`, `HOME`, `LANG`,
`TMPDIR`, `USER`, les variables propres à l'authentification du CLI, comme
`ANTHROPIC_*`/`CLAUDE_*`), plus `GOFLAGS=-mod=readonly` et `GOPROXY=off`
pour les sessions de développement. Test : un faux binaire `claude` qui
écrit son environnement, et une assertion qu'aucune variable `MONGO_*` n'y
figure. Effort S. Le fond du problème (fichiers de `~/.jarvis` lisibles)
relève de SEC-17.
**Correction** : `CLI.Run` lance `claude` avec `sessionEnv`
(`internal/claudecode/env.go`), un environnement sur liste blanche (`PATH`,
`HOME`, `USER`, `LANG`/`LC_*`, `TMPDIR`, `XDG_*`, proxys et certificats,
`ANTHROPIC_*`/`CLAUDE_*`) ; une session de développement reçoit en plus les
chemins Go et `GOPROXY=off`, `GOFLAGS=-mod=readonly`, `GOTOOLCHAIN=local`.
Test : un faux `claude` écrit son environnement, sans aucune variable
`MONGO_*` (`TestCLI_Run_ChildEnvironmentHasNoSecrets`). Les fichiers de
`~/.jarvis` restent lisibles : SEC-17.

### SEC-04 — `go mod tidy` autorisé à l'agent de développement Claude (corrigé)
**Gravité** : moyenne
**Emplacement** : `internal/claudecode/agents.go:23`, `internal/deploy/deployer.go`
**Constat** : l'agent Claude peut lancer `go mod tidy`, qui télécharge des
modules et peut modifier `go.mod`/`go.sum`. L'agent local, lui, n'a pas le
droit de toucher ces fichiers (cf. jalon 28). Une dépendance nouvelle peut
donc entrer dans `main` par le pilote automatique, sans regard humain —
contraire à « éviter les dépendances qu'on ne pourrait pas remplacer en une
journée ».
**Recommandation** : retirer `Bash(go mod tidy:*)` de la liste ; refuser
dans `deploy.Deployer` (ou dans la vérification finale des tickets) un diff
qui modifie `go.mod`/`go.sum`, sauf validation humaine explicite. Test :
un diff touchant `go.mod` n'est pas déployé automatiquement. Effort S.
**Correction** : `Bash(go mod tidy:*)` retiré des outils du développeur
Claude, qui reçoit la consigne de ne toucher ni `go.mod` ni `go.sum` ; un
diff qui modifie un fichier de module (`tickets.ModuleFiles` : `go.mod`,
`go.sum`, `go.work`, `go.work.sum`, à tout niveau) n'est jamais déployé
automatiquement — il attend « Diff à valider », même en pilote automatique,
et un redémarrage ne le passe pas en échec — et `deploy.Deployer` le refuse
sans validation humaine explicite (`tickets.WithModuleChangesApproved`,
posée par le seul clic de l'utilisateur ; erreur
`ErrModuleChangeNeedsApproval`, ticket ramené en revue, jamais en échec
relancé). Tests : `TestDeploy_ModuleChangeRefusedWithoutApproval`,
`TestManager_AutopilotHoldsModuleChangesForValidation`.
**Complément (01/01/2027, ticket « Sécu sec04-detection-go-mod-prefixes-git »)** :
la détection lisait les en-têtes `diff --git a/… b/…` du diff, produit
avec la configuration git de l'utilisateur et du dépôt ; `diff.noprefix`,
`diff.mnemonicPrefix` (`c/`/`i/`), `diff.srcPrefix`/`dstPrefix` ou un
chemin entre guillemets la rendaient aveugle, sans erreur. Elle ne lit plus
le texte du diff : `develop()` et `deploy.Deployer` passent par
`workspace.Manager.ChangedPaths` (`git diff --cached --name-only -z
--no-renames`, `core.quotePath=false`) filtrée par `tickets.ModulePaths` ;
une erreur de liste fait refuser. `Diff` force en outre les préfixes
`a/`/`b/`, sans couleur ni diff externe, pour le diff gardé sur le ticket.
Tests : `TestManager_DiffAndChangedPathsIgnoreGitPrefixConfig`,
`TestManager_AutopilotHoldsModuleChangesWithoutGitPrefixes`,
`TestDeploy_ModuleChangeRefusedWithoutGitPrefixes`,
`TestDeploy_ChangedPathsErrorRefuses`,
`TestManager_ChangedPathsErrorStopsBeforeDeployment`.
**Complément (01/01/2027, ticket « Sécu deploy-toctou-copie-modifiee-apres-controle »)** :
les tests du ticket pouvaient réécrire `go.mod` dans la copie entre ce
contrôle et la compilation ; le déploiement compile désormais un export
neuf du commit contrôlé (`GOTOOLCHAIN=local`, `-mod=readonly`,
`GOPROXY=off`) et main avance jusqu'à ce commit exact — détail dans
`docs/jalons.md`.

### SEC-05 — Pilote automatique actif sans authentification (corrigé)
**Gravité** : haute
**Emplacement** : `cmd/jarvisapp/main.go:149`, `cmd/jarvisapp/main.go:151`, `internal/tickets/manager.go`
**Constat** : `--ticket-autopilot` et `--ticket-pickup` sont actifs par
défaut, y compris quand l'authentification est désactivée. Toute requête
qui parvient à créer un ticket (SEC-01, SEC-02, un processus local) mène à
du code écrit, vérifié, déployé dans `main` puis poussé sur GitHub
(`--ticket-auto-push`), sans qu'un humain voie le ticket. Le contrôle
d'origine du jalon 42 ferme le cas le plus simple, pas les deux autres.
**Recommandation** : sans authentification, désactiver le déploiement et le
push automatiques (le diff attend une validation), ou n'appliquer le pilote
qu'aux tickets créés par une session authentifiée ; le dire au démarrage
et sur la page Tickets. Test : sans `oauth.json`, un ticket arrivé au diff
n'est pas déployé. Effort S.
**Correction** : sans `oauth.json`, `cmd/jarvisapp` pose
`tickets.Manager.DeployHold` (`deployHold`, `cmd/jarvisapp/deploy_hold.go`) :
le pilote automatique valide encore le plan et développe, mais un diff
vérifié et relu attend « Mettre en service » (statut « Diff à valider »,
notifié), un déploiement raté revient en revue, un redémarrage ne le passe
pas en échec, et main n'est plus poussé automatiquement (bouton sur la
fiche). Le démarrage le journalise (« ATTENTION — … ») et la page Tickets
l'affiche. Tests : `TestManager_AutopilotWithDeployHoldWaitsForValidation`,
`TestManager_NoAutoPushWithDeployHold`,
`TestTicketsPage_SaysDeploymentWaitsWithoutAuth`.
**Retenue levée provisoirement (31/12/2026)**, à la demande de
l'utilisateur : le fichier `~/.jarvis/deploiement-sans-connexion` rétablit
la mise en service et l'envoi automatiques sans authentification. **Le
risque décrit ici est donc rouvert sur cette installation** jusqu'à la mise
en place d'`oauth.json`. L'effacer et redémarrer rétablit la retenue.
**Complément (01/01/2027, ticket « Sécu
validation-deploiement-sans-diff-visible »)** : la fiche d'un ticket
« Diff à valider » montre désormais, au-dessus de « Mettre en service »,
les fichiers touchés (sensibles signalés), la relecture, le rapport de
vérification et le diff ; sans diff visible, le bouton n'est pas proposé.
La validation demandée ici n'est donc plus un clic à l'aveugle.

### SEC-06 — Authentification désactivée par défaut, sans avertissement visible
**Gravité** : moyenne
**Emplacement** : `cmd/jarvisapp/auth.go`, `cmd/jarvisapp/main.go:908`
**Constat** : sans `~/.jarvis/oauth.json`, l'application n'a aucun écran de
connexion : tout processus de la machine, et tout appareil du tailnet, a
les droits du propriétaire. C'est un choix documenté (CLAUDE.md, jalon 45),
mais rien dans l'interface ne le rappelle.
**Recommandation** : bandeau discret « Authentification désactivée » dans
la barre latérale et l'Admin, avec un lien vers la marche à suivre ; page
de documentation de la mise en place d'`oauth.json`. Effort S.

### SEC-07 — Serveur HTTP sans délais ni arrêt propre (corrigé)
**Gravité** : faible
**Emplacement** : `cmd/jarvisapp/main.go:1031`
**Constat** : `http.Serve(ln, handler)` utilise un serveur sans
`ReadHeaderTimeout`, `ReadTimeout` ni `IdleTimeout` : un client lent peut
garder des connexions ouvertes indéfiniment. Pas de `Shutdown` sur
SIGTERM (cf. QUA-03).
**Recommandation** : `http.Server{ReadHeaderTimeout: 10 * time.Second,
IdleTimeout: 2 * time.Minute}` (pas de `WriteTimeout` global : les
téléchargements de fichiers et l'import en masse sont longs), `Shutdown`
borné sur signal. Effort S.
**Correction** : l'application est servie par `lifecycle.Serve`
(`cmd/jarvisapp/lifecycle.go`), un `http.Server` à `ReadHeaderTimeout` de
10 s et `IdleTimeout` de 2 min, sans `ReadTimeout` ni `WriteTimeout`
(téléchargements et import en masse longs) ; sur SIGTERM/SIGINT,
`Shutdown` borné à 10 s, puis `Close`. Normes :
`TestMain_ServesThroughLifecycle`, `TestLifecycle_SlowClientHeaderIsCut`.

### SEC-08 — Requête sans `Sec-Fetch-Site` ni `Origin` acceptée
**Gravité** : info
**Emplacement** : `internal/webguard/webguard.go`
**Constat** : choix assumé du jalon 42 — une requête sans aucun de ces
en-têtes n'est pas un navigateur moderne, elle passe. Risque résiduel : un
processus local (ou un appareil du tailnet sans authentification) peut
modifier l'état.
**Recommandation** : garder ce choix, mais il ne protège que contre les
navigateurs ; l'authentification reste la seule protection contre un
processus local. Le rappeler dans la documentation (fait ici). Effort S.

### SEC-09 — Usages de `templ.Raw` non verrouillés par une norme (corrigé)
**Gravité** : info
**Emplacement** : `cmd/jarvisapp/templates/architecture.go:93`, `cmd/jarvisapp/templates/code.go:51`, `cmd/jarvisapp/templates/diff.go:58`, `cmd/jarvisapp/templates/notes.templ:129`, `cmd/jarvisapp/templates/architecture.templ:170`, `cmd/jarvisapp/templates/upload.templ:80`
**Constat** : sept usages, tous vérifiés sûrs (annexe B) : Markdown rendu
par `projectinfo.RenderMarkdown` (qui échappe tout), code coloré et diff
(échappés jeton par jeton), SVG produit par Jarvis, script constant. Mais
rien n'empêche un nouvel usage de passer du texte de tiers tel quel.
**Recommandation** : norme qui liste les fichiers autorisés à appeler
`templ.Raw` et échoue sur tout nouvel usage (« prouve l'échappement et
ajoute-le à la liste »). Effort S.
**Correction** : norme `TestTemplRaw_OnlyInAllowedFiles`
(`cmd/jarvisapp/templates/raw_norm_test.go`) : `templ.Raw` n'est permis que
dans les six fichiers listés, avec leur nombre d'usages et leur preuve
d'échappement ; tout nouvel usage, ou un import de templ sous un alias, fait
échouer le test.

### SEC-10 — Sous-processus : environnement hérité, groupe de processus non tué (corrigé)
**Gravité** : faible
**Emplacement** : `internal/claudecode/cli.go:150`, `internal/formats/local.go:134`, `internal/testrunner/runner.go:72`, `internal/models/process.go:32`
**Constat** : 21 lancements de sous-processus (annexe A), tous sans shell
(pas d'injection de commande). Mais la plupart héritent de l'environnement
complet (LibreOffice, `pdftotext`, `go test` de l'onglet Tests, le CLI de
Claude) et seuls `workspace.Checker`, l'essai à blanc, la relecture
visuelle, `llama-server` et l'envoi de sauvegarde tuent le **groupe** de
processus. Un `go test` lancé par Claude peut survivre au délai de la
session.
**Recommandation** : un petit paquet commun (« commande sûre ») :
environnement sur liste blanche, `Setpgid`, arrêt du groupe au délai,
sortie bornée ; l'adopter d'abord dans `claudecode` puis dans `formats` et
`testrunner`. Test : un enfant qui dort est tué avec son parent. Effort M.
**Correction** : paquet `internal/safecmd` (environnement sur liste
blanche, `Setpgid`, groupe tué au délai et après la fin par `Reap`, sortie
bornée par `TailBuffer`), adopté par `claudecode` (groupe tué au délai et
après la session, stderr borné dont la fin est montrée), `formats`
(soffice, sips, heif-convert), `testrunner` (`MONGO_URI` et
`MONGO_LOCAL_URI` seulement pour les tests d'intégration), `triage`,
`bbox` et `parsing` ; `llama-server` garde son groupe détaché, avec un
environnement filtré. Hors périmètre : git (`workspace`, `projectinfo`),
`go build` du déploiement, Chrome de la relecture visuelle, le lanceur,
`osascript`/`open`.

### SEC-11 — Journaux lisibles par tous, lien de secours écrit dedans (corrigé)
**Gravité** : moyenne
**Emplacement** : `internal/launcher/process.go:151`, `cmd/jarvisapp/main.go:928`, `internal/launcher/config.go:121`, `internal/deploy/marker.go:61`
**Constat** : les journaux de `~/.jarvis/logs` sont créés en 0644 dans un
dossier 0755, et le lien de secours du propriétaire (connexion à usage
unique, 15 min) y est écrit : un autre compte de la machine peut le lire et
ouvrir une session de propriétaire. Les dossiers de `~/.jarvis` sont créés
en 0755 (les fichiers sensibles eux-mêmes sont bien en 0600 :
configuration du lanceur, marqueurs, clé, sauvegardes en 0700). Autres
secrets au repos : l'URI Atlas en clair dans `launcher.json` (0600) ; la
clé de `secretbox` sur le même disque que ce qu'elle chiffre (protège
d'une copie de `mail.json` seule, pas d'un accès au compte) ; archives de
sauvegarde non chiffrées par Jarvis (envoi via un remote rclone `crypt`
recommandé, cf. exception 10).
**Recommandation** : journaux en 0600, `~/.jarvis` et ses sous-dossiers en
0700 (corriger aussi les dossiers existants au démarrage) ; test sur les
permissions. À terme : URI et clé dans le trousseau du système (Keychain,
Secret Service). Effort S.
**Correction** : `internal/privfs` — journaux ouverts par `privfs.OpenLog`
en 0600 (droits d'un journal existant corrigés à l'ouverture : lanceur,
jarvisapp, serveurs de modèles), dossiers créés en 0700
(`launcher.SaveConfig`, `deploy.WriteMarker`, `models.SaveConfig` — dont
`models.json`, passé de 0644 à 0600 —, `workspace`) ; au démarrage, le
lanceur et jarvisapp appellent `privfs.Tighten(~/.jarvis)` : `~/.jarvis` et
ses sous-dossiers directs en 0700, ses fichiers et ceux de `logs/` en 0600,
rien n'est élargi, liens jamais suivis. Tests : `internal/privfs`,
`TestStartProcess_LogIsPrivate`, `TestTightenJarvisDir_FixesAtStartup`.
Restent ouverts : URI et clé dans le trousseau du système ; sous systemd,
la sortie de jarvisapp (lien de secours compris) va dans journald, dont
l'accès dépend de la configuration du système.

### SEC-12 — Actions directes de l'assistant hors mode validation (corrigé)
**Gravité** : moyenne
**Emplacement** : `internal/assistant/tools.go:616`, `internal/assistant/settings.go:58`
**Constat** : un email ou un document lu par l'assistant peut contenir des
consignes (injection de prompt). Les outils sont bornés (ni suppression,
ni ticket, ni envoi), mais `archive_email`, `mark_email_paid` et
`draft_email_reply` s'appliquent tout de suite, même en mode
« me les faire valider ». Un email piégé peut donc faire archiver d'autres
emails ou marquer une facture payée, sans validation. Avec le web
autorisé, une donnée lue peut aussi finir dans une recherche (risque
assumé, cf. exception 9).
**Recommandation** : en mode validation, faire passer archivage et
« payé » par le changeset (ou les retirer des outils offerts dans ce
mode) ; garder le brouillon direct (il n'envoie rien). Test : en mode
validation, `archive_email` rend `pending_validation`. Effort S.
**Correction** : en mode validation, `mail.Service.Archive`/`MarkPaid`
mettent en attente une opération `email` (`archived`/`paid`, `Hold`) que
`mail.Applier` applique au commit — conflit si l'email a disparu ou si le
champ a changé entre-temps ; `archive_email` et `mark_email_paid` ne sont
plus directs et rendent `pending_validation` (un email déjà archivé ou
déjà payé est refusé) ; l'interface et le mode « tout de suite » écrivent
toujours directement ; `draft_email_reply` reste immédiat (il n'envoie
rien). Tests : `TestValidation_ArchiveEtPayeRetenus`,
`TestArchive_HeldByAssistant_StagesInsteadOfWriting`,
`internal/mail/hold_test.go`.

### SEC-13 — Fichiers non fiables convertis sans bac à sable (corrigé)
**Gravité** : moyenne
**Emplacement** : `internal/formats/local.go:128`, `internal/triage/extractor.go:50`, `internal/parsing/pdftoppm_renderer.go:41`
**Constat** : documents importés, fichiers du dossier surveillé et pièces
jointes d'emails passent par LibreOffice, `sips`, `pdftotext` et
`pdftoppm`, avec les droits de l'utilisateur. LibreOffice tourne avec un
profil dédié et sans interface, et e-mails/pages web sont convertis via
leur texte (pas de ressource distante) ; mais les macros ne sont pas
explicitement désactivées dans le profil (à confirmer), et une faille de
l'un de ces analyseurs donnerait l'accès au compte.
**Recommandation** : vérifier et forcer le niveau de sécurité des macros
du profil LibreOffice ; à terme, faire tourner les conversions sous un
utilisateur dédié ou dans un conteneur, sans réseau. Effort L.
**Correction** : avant chaque lancement de LibreOffice, Jarvis force dans
son profil (`registrymodifications.xcu`) `MacroSecurityLevel` à 3 (très
élevé, aucun dossier de confiance) et `DisableMacrosExecution` à vrai,
autres réglages gardés (`internal/formats/macro.go`, vérifié après une vraie
conversion). LibreOffice, `sips`, `heif-convert`, `pdftotext` (triage, bbox,
PDF joints aux emails) et `pdftoppm` tournent dans le bac à sable
bubblewrap d'`internal/sandbox` : **sans réseau**, nouvel espace de PID,
racine en lecture seule, `~/.jarvis`, `~/.ssh`, `~/.claude`, `/mnt`… masqués,
seuls le dossier de travail de la conversion et le profil en écriture, le
dossier du fichier en lecture. `--sandbox=auto` (défaut) l'active si bwrap
fonctionne, sinon garde l'ancien comportement et le dit au démarrage
(« ATTENTION ») ; `--sandbox=on` refuse de démarrer sans. Limites : macOS
(pas de bubblewrap) et un serveur sans le paquet `bubblewrap` restent
protégés par le seul verrou des macros ; même utilisateur (le noyau reste la
frontière) ; la CLI `jarvis` n'est pas enfermée.

### SEC-14 — Réponses HTTP lues sans borne de taille (corrigé)
**Gravité** : faible
**Emplacement** : `internal/vlm/http_client.go:83`, `internal/llm/http_client.go:79`, `internal/agent/model.go:102`, `internal/visual/judge.go:112`, `internal/cameras/cameras.go:74`
**Constat** : les clients des sources externes sont bornés (Polymarket,
flux, GDELT, Google, MCP, essai à blanc). Ceux des services locaux
(llama.cpp, go2rtc) lisent la réponse entière, et utilisent
`http.DefaultClient` (délai porté par le contexte seulement). Ce sont des
services de la machine : risque faible, mais une réponse folle remplirait
la mémoire.
**Recommandation** : `io.LimitReader` (64 Mo) partout, et un test par
client avec une réponse trop grande. Effort S.
**Correction** : `internal/httplimit.ReadAll` lit au plus 64 Mo
(`MaxResponse`) et rend une erreur `ErrTooLarge` au-delà, jamais une
réponse tronquée ; utilisé par `vlm.HTTPClient`, `llm.HTTPClient`,
`agent.HTTPModel`, `visual.VisionJudge` (dont l'erreur de lecture n'est
plus ignorée) et `cameras.Client.List` (lecture bornée puis
`json.Unmarshal`) ; borne réglable (`MaxResponseBytes`, 0 = 64 Mo).
`http.DefaultClient` est gardé volontairement : les générations de
llama.cpp durent jusqu'à 10 min, le délai reste porté par le contexte de
chaque appel ; le relais vidéo des caméras (flux) n'est pas concerné.
Tests : `internal/httplimit/httplimit_test.go`, et un test
`…_ResponseTooLarge` par client.

### SEC-15 — Vulnérabilités des dépendances jamais vérifiées (corrigé)
**Gravité** : faible
**Emplacement** : `go.mod`, `Makefile`, `internal/workspace/checker.go`
**Constat** : `govulncheck` n'est ni installé ni lancé ; les dépendances
directes sont peu nombreuses (chi, templ, driver MongoDB, `x/tools`) mais
aucun contrôle ne signale une version vulnérable.
**Recommandation** : cible `make vuln` (`go run
golang.org/x/vuln/cmd/govulncheck@latest ./...`, hors `go.mod`) lancée
périodiquement ; l'ajouter à la vérification d'un ticket qui touche
`go.mod` (cf. SEC-04). Effort S.
**Correction** : cible `make vuln` (`go run
golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...`, `latest`
par défaut, hors `go.mod`, réseau requis) ; un diff qui modifie `go.mod`
(retenu pour validation, SEC-04) le rappelle dans le fil du ticket, avec sa
branche, avec ou sans pilote automatique. Elle n'est pas lancée
automatiquement dans la copie d'un ticket : la vérification y tourne sans
réseau (`GOPROXY=off`, SEC-03/SEC-10). Norme :
`internal/projectinfo/makefile_norm_test.go` (cible présente, outil hors
`go.mod`).

### SEC-16 — Routes GET à effet de bord (corrigé)
**Gravité** : info
**Emplacement** : `cmd/jarvisapp/auth.go:151`, `cmd/jarvisapp/server.go`
**Constat** : inventaire des routes `GET` (annexe E) : aucune n'a d'action
métier. Deux écritures légitimes : `/auth/local` (consomme le jeton de
secours, ouvre une session — c'est un lien) et `/auth/callback` (fin du
flux OAuth, protégé par `state` + PKCE) ; la miniature d'un document est
calculée et mémorisée au premier affichage (sans risque). `/logout` est
bien en `POST`.
**Recommandation** : norme `chi.Walk` qui liste les `GET` autorisés à
écrire et échoue si une route d'action (`/…/delete`, `/…/commit`…) est
déclarée en `GET`. Effort S.
**Correction** : norme `TestGETRoutes_DeclareNoAction`
(`cmd/jarvisapp/get_norm_test.go`, `chi.Walk`) : une route GET dont le chemin
contient un verbe d'action échoue ; les GET qui écrivent (`/auth/local`,
`/auth/callback`, miniature) et la page `/import` sont listés et justifiés, et
ces listes sont vérifiées contre le routeur.

### SEC-17 — Code écrit par un modèle exécuté sans bac à sable (corrigé)
**Gravité** : haute
**Emplacement** : `internal/workspace/checker.go:84`, `internal/claudecode/agents.go`, `internal/deploy/smoke.go:102`
**Constat** : limite assumée (jalons 28 et 41) : la vérification
(`go test`) et l'essai à blanc exécutent le code d'un ticket avec le
compte de l'utilisateur, avant toute revue humaine (et, avec le pilote
automatique, sans revue du tout). L'environnement est vidé pour la
vérification de Jarvis, mais pas pour les commandes lancées par Claude
(SEC-03), et les fichiers de `~/.jarvis` restent lisibles dans tous les
cas.
**Recommandation** : exécuter vérification, tests et essai à blanc sous un
utilisateur dédié ou dans un conteneur sans accès à `~/.jarvis` et sans
réseau sortant (la machine dédiée prévue s'y prête). En attendant : SEC-03,
SEC-04 et SEC-05. Effort L.
**Correction** : bac à sable bubblewrap (`internal/sandbox`, sans root,
Linux). Toujours : nouvel espace de PID avec un `/proc` neuf
(`/proc/<jarvisapp>/environ`, qui contient `MONGO_URI`, n'est plus
lisible), racine en lecture seule, `/tmp` neuf, `~/.jarvis`, `~/.ssh`,
`~/.gnupg`, `~/.aws`, `~/.config/gh`, `~/.git-credentials`, historiques,
`/mnt` (disques Windows sous WSL) et `/run/user` masqués (`--sandbox-hide`
pour en ajouter). La **vérification** de Jarvis (`templ`, `gofmt`, `go vet`,
`go build`, `go test`, aussi celle du déploiement et de l'agent local)
tourne **sans réseau**, seuls la copie de travail, un dossier temporaire par
commande et un **cache Go dédié** (`~/.cache/jarvis-sandbox/go-build`) en
écriture, et son rapport commence par l'état du bac à sable. L'**essai à
blanc**, la **relecture visuelle** et les **sessions de Claude Code** des
tickets (analyse, développement, relecture, agent sécurité) y tournent avec
le réseau partagé (MongoDB, le port local de capture, l'API d'Anthropic) ;
pour Claude, `~/.claude` et `~/.claude.json` restent accessibles
(authentification) et seule la copie de travail est inscriptible, en
développement. `--sandbox=auto` (défaut) l'active si bwrap fonctionne, sinon
avertit au démarrage et dans chaque rapport ; `--sandbox=on` l'exige ; les
instances de contrôle tournent avec `--sandbox=off` (elles sont déjà
dedans). Limites assumées : l'essai à blanc reçoit toujours `MONGO_URI` et
le réseau (il écrit dans les collections `*_deploycheck`) ; les sessions de
Claude ont le réseau ; l'assistant (sans outil intégré) n'est pas enfermé ;
même utilisateur, le noyau reste la frontière — un utilisateur ou une
machine dédiés restent la vraie réponse. Sans bubblewrap (macOS, paquet
absent), rien ne change. Recette : REC-20.
**Complément (02/01/2027, ticket « Sécu
relecture-visuelle-env-hote-code-non-rel »)** : la limite de l'essai à
blanc est levée, et la relecture visuelle (qui la partageait) aussi : les
instances de contrôle reçoivent un environnement en liste blanche (aucun
`MONGO_*`), une base `mongod` jetable par socket Unix, et tournent sans
réseau (`--unshare-net`, écoute `--listen-socket` relayée par l'hôte) ; la
relecture visuelle ne tourne qu'après une relecture du code favorable.
**Complément (02/01/2027, ticket « Sécu
relecture-multireviewer-echec-vaut-accep »)** : une relecture du code en
échec (boucle de l'agent, délai de llama.cpp, verdict illisible…) était
comptée comme acceptée par `MultiReviewer` (`Approved=true`, erreur
avalée) ; en pilote automatique, le diff partait en service sans avoir été
validé. Correctif : l'échec du relecteur du code remonte en erreur, donc
« Relecture impossible », non accepté : revue humaine, ou échec en pilote
automatique, jamais de déploiement ; un `MultiReviewer` vide n'accepte
rien. Seule une relecture visuelle impossible reste sans poids.
**Complément (01/01/2027, ticket « Sécu
sandbox-claude-dirs-ecriture-persistance »)** : la politique des sessions
de Claude remontait en écriture `~/.claude`, `~/.claude.json`,
`~/.local/share/claude` (les binaires, cible de `~/.local/bin/claude`),
`~/.local/state/claude` et `~/.cache/claude`. Un `go test` lancé par le
développeur sur du code piégé pouvait donc poser un hook dans
`~/.claude/settings.json`, remplacer le binaire ou ajouter un serveur MCP
dans `~/.claude.json` — exécutés ensuite hors du bac à sable par
l'assistant, les tickets suivants et le Claude Code interactif de
l'utilisateur, ce qui contournait durablement le masquage de `~/.jarvis`.
Correctif : `sandbox.Policy` gagne `Protect` (remontés en lecture après
`Writable`) et `Replace` (une copie montée à la place d'un fichier) ;
`~/.local/share/claude` n'est plus qu'en lecture ; dans `~/.claude` (et
`$CLAUDE_CONFIG_DIR`), `settings.json`, `settings.local.json`,
`CLAUDE.md`, `plugins/`, `commands/`, `agents/`, `skills/`, `hooks/` et
`output-styles/` sont en lecture seule (créés vides s'ils manquent, sans
rien réécrire) ; `~/.claude.json` est remplacé par une copie jetable,
effacée après la session ; `DISABLE_AUTOUPDATER=1` dans le bac à sable ;
toutes les sessions, assistant compris, reçoivent `--settings
{"disableAllHooks":true}`. Norme : `TestSandboxPolicy_NothingClaudeExecutesIsWritable`.
Non fait, volontairement : vérifier l'empreinte du binaire (elle change à
chaque mise à jour ; il n'est plus modifiable depuis le bac à sable) et un
`CLAUDE_CONFIG_DIR` jetable par session (le renouvellement du jeton OAuth
se perdrait et casserait la session interactive). Limites : un piège posé
avant ce correctif n'est pas détecté ; le repli `~/.claude/.config.json`
n'est pas protégé. Recette : REC-23.
**Complément (01/01/2027, ticket « Sécu
sandbox-claude-config-liste-noire-incomp »)** : la protection ci-dessus
était une liste noire incomplète. Restaient en écriture, sous `~/.claude`
et `$CLAUDE_CONFIG_DIR`, `rules/*.md` (consignes personnelles),
`projects/*/memory/` (mémoire automatique) et `projects/*/*.jsonl`
(transcriptions), les scripts lancés par un réglage protégé (ligne d'état
`statusline-command.sh`) et le repli `.config.json` — lus ou exécutés hors
du bac à sable, jusque dans la session interactive de l'utilisateur.
Correctif, par liste blanche : chaque session enfermée reçoit un
`CLAUDE_CONFIG_DIR` jetable (copie des identifiants et du fichier d'état,
supprimé après la session) ; `~/.claude`, `$CLAUDE_CONFIG_DIR` et
`~/.claude.json` de l'hôte sont masqués. Après la session, seul
`claudeAiOauth` revient dans `.credentials.json` de l'hôte : JSON borné et
validé, échéance qui ne recule pas, hôte inchangé depuis le départ (sinon
gardé tel quel), écriture atomique 0600. Le « non fait » sur le
`CLAUDE_CONFIG_DIR` jetable et la limite du repli `.config.json` sont donc
traités. Norme étendue : `TestSandboxPolicy_NothingClaudeExecutesIsWritable`.
Limites : ~~un jeton bien formé mais faux écrit par le code d'un ticket
peut être recopié (au pire une déconnexion)~~ — sous-estimé, voir le
complément ci-dessous ; la session ne lit plus les réglages de
l'utilisateur ; un piège posé avant ce correctif n'est pas détecté.
Recette : REC-25.

**Complément (01/01/2027, ticket « Sécu
sandbox-claude-jeton-oauth-substitue-hot »)** : la limite ci-dessus n'était
pas « au pire une déconnexion ». Le dossier jetable est en écriture dans le
bac à sable ; le code d'un ticket pouvait y écrire un `accessToken` /
`refreshToken` valide **d'un autre compte Anthropic** (celui d'un
attaquant qui contrôle le texte d'un ticket ou du dépôt), avec une échéance
lointaine. La validation ne regardait que la forme : le jeton était
recopié sur l'hôte, et toutes les sessions Claude Code de la machine
passaient ensuite par ce compte — la session interactive de l'utilisateur,
les agents des tickets, l'assistant (exception 9 : documents, emails,
notes) ; avec une organisation Team/Enterprise, ses réglages gérés côté
serveur (hooks, permissions, `ANTHROPIC_BASE_URL`) se seraient appliqués
hors du bac à sable. Correctif : avant la recopie, Jarvis compare, hors du
bac à sable, le compte et l'organisation du nouveau jeton (profil OAuth
d'Anthropic, `GET https://api.anthropic.com/api/oauth/profile`, jeton seul,
redirections non suivies) à ceux de l'hôte (`oauthAccount` du fichier
d'état de l'hôte, masqué dans le bac à sable, sinon profil du jeton
d'origine). Refus par défaut : identité introuvable, appel en échec,
réponse mal formée, écart, ou hôte sans `claudeAiOauth` — l'hôte garde son
fichier, avertissement au journal. Limite restante : si Anthropic change le
format du profil, plus aucun jeton renouvelé n'est recopié (déconnexion
possible de l'hôte, réparée par `/login`, journalisée) ; REC-26.

## Qualité

### QUA-01 — Tests d'intégration Mongo en échec (`_id` des jobs) (corrigé)
**Gravité** : moyenne
**Emplacement** : `internal/webapp/mongo_store.go`, `internal/webapp/mongo_store_test.go`, `internal/webapp/isolation_test.go`
**Constat** : trois tests d'intégration échouent sur Atlas depuis le
cloisonnement (CLAUDE.md, jalon 56) : le contrat d'isolation (`_id` d'un
job = son identifiant, non préfixé par l'environnement, alors que les
dossiers et les marchés le sont), la lecture d'un contenu « ancien » et la
migration des commentaires (documents insérés sans `env_id`). Une suite
rouge en permanence cache les vraies régressions.
**Recommandation** : décider entre un `_id` composé (comme les dossiers,
avec migration) et un contrat revu (identifiants uniques globalement, ce
qui est déjà le cas en pratique) ; corriger les deux tests anciens pour
qu'ils insèrent un `env_id`. Effort M.
**Correction** : contrat revu, sans `_id` composé (aucune migration) — un
identifiant de job est unique dans toute l'instance (`randomID`, 128 bits) ;
`Create` rend `webapp.ErrJobExists` sur un identifiant déjà pris, sans rien
modifier (la `FakeStore` aussi, qui écrasait ; `MongoStore` vérifie
l'existence avant d'écrire l'original, sans quoi il l'aurait remplacé), et
le contrat d'isolation l'exige ; les deux tests anciens insèrent un
`env_id`, forme d'un document ancien après `MigrateToEnv`.

### QUA-02 — Fichiers trop longs (`main.go`, `jobs.go`) (corrigé)
**Gravité** : faible
**Emplacement** : `cmd/jarvisapp/main.go`, `internal/webapp/jobs.go`, `cmd/jarvisapp/server.go`
**Constat** : `main.go` fait près de 1 200 lignes (une centaine de flags et
tout le câblage, non testé unitairement), `jobs.go` 1 300 lignes (file,
indexation, IA à la demande, miniatures, dossiers).
**Recommandation** : extraire le câblage en fonctions `wireX(cfg) (…,
error)` testées (comme `withCheckIsolation`), regrouper les flags par
domaine dans des structures ; découper `jobs.go` en `queue.go`,
`index.go`, `ai.go`. Sans changement de comportement. Effort M.
**Correction** : les flags sont regroupés par domaine dans `flags.go`
(`registerFlags`, contrôles `check`/`resolve`), figés par un fichier de
référence (`testdata/flags.golden`, tiré de l'ancien binaire : noms, défauts
et aides identiques, ce dont dépend `deploy.OverrideFlags`) ; le câblage est
extrait dans des `wire_*.go` testés (base, stores, pipeline, jobs, modèles,
emails, tickets, marchés, assistant, changeset, authentification,
démarrage), `main.go` passe de ~1 200 à ~260 lignes dans le même ordre de
démarrage ; `jobs.go` est découpé par simple déplacement en `queue.go`,
`index.go`, `ai.go`, `thumbnail.go`, `recover.go`. Les normes de
`lifecycle_norm_test.go` et `sandbox_norm_test.go` lisent `main.go`,
`flags.go` et les `wire_*.go` ; une norme de longueur
(`filesize_norm_test.go` : 400 lignes pour `main.go`, 500 pour `jobs.go`)
empêche la dérive. Reste : `server.go` n'est pas découpé ; l'ouverture des
stores MongoDB et la branche avec authentification n'ont pas de test
unitaire (base réelle nécessaire).

### QUA-03 — Goroutines de fond sans arrêt coordonné (corrigé)
**Gravité** : faible
**Emplacement** : `cmd/jarvisapp/main.go:789`, `cmd/jarvisapp/main.go:1031`
**Constat** : les boucles de fond (relève des emails, collecte, consignes
planifiées, relève des tickets, réplication, sauvegarde, dossier surveillé)
tournent sur `context.Background()`. Le processus s'arrête par signal ou
par `syscall.Exec` (déploiement) sans laisser les écritures en cours se
terminer ; la reprise au démarrage compense, mais l'arrêt n'est pas
propre (une réplication ou une sauvegarde peut être coupée au milieu).
**Recommandation** : un contexte racine annulé sur SIGTERM/SIGINT et avant
`syscall.Exec`, `http.Server.Shutdown`, attente bornée (10 s) des boucles
par un `sync.WaitGroup`. Effort M.
**Correction** : un contexte racine (`lifecycle`) est annulé sur
SIGTERM/SIGINT et avant `syscall.Exec` (`Deployer.Restart =
lc.Restarter(deploy.Exec)`) ; les boucles de fond sont lancées par `lc.Go`
et attendues 10 s au plus, celles encore en cours nommées dans le journal ;
un second signal force la sortie ; `mail.Service.Run` attend désormais sa
boucle de tri. Un `Exec` en échec après l'arrêt fait sortir le processus :
le lanceur rétablit l'ancienne version (retour arrière du jalon 30).
Norme : `TestMain_NoGoroutineOnContextBackground`.

### QUA-04 — Tests écrits en même temps que leur code (corrigé)
**Gravité** : faible
**Emplacement** : `CLAUDE.md`, `internal/agents/mongo_store_test.go`, `internal/assistant/contract_test.go`
**Constat** : CLAUDE.md signale honnêtement des tests « écrits en même
temps que leur code, pas vus rouges d'abord » (jalons 30, 31, 32, 34, 55,
plusieurs `MongoStore`). Un test jamais vu rouge peut ne rien tester.
**Recommandation** : sur ces tests, un essai de mutation manuel (casser
la ligne testée, constater l'échec), noté dans CLAUDE.md. Effort M.
**Correction** : une mutation par test signalé, jouée puis rétablie
(détail dans `docs/jalons.md`, ticket « Audit 20 ») — vus rouges : jalon
30 (`TestManager_StartDeploymentFromAccepted`, garde « pas de
déployeur » retirée), jalon 34 (`TestSidebar_ToggleTask`, basculement
non appelé ; `TestSidebar_FragmentAndLayout`, `hx-get="/sidebar"` retiré
du gabarit), jalon 55 (`assistant.TestFakeStore_Contract`, `Finish` qui
laisse `Running` ; `TestToolbox_TaskLifecycle`, lien à l'email ignoré ;
`TestService_StartAnswersAndKeepsSteps`, `Finish` non appelé), jalon 31
par le nouveau contrat `agents` sur la fake (historique perdu). Non
jouées faute de `MONGO_URI` dans l'environnement de développement : les
mutations des `MongoStore` d'`agents` (jalon 31) et de `notes` (jalon
32), renvoyées à REC-22 (`docs/recette.md`). Aucune n'est restée verte.

### QUA-05 — Validations réelles manquantes (corrigé)
**Gravité** : moyenne
**Emplacement** : `CLAUDE.md`, `docs/iphone.md`, `docs/base-locale.md`, `docs/recette.md`
**Constat** : plusieurs fonctions ne sont validées que par des fakes :
contrats Mongo de certains stores sur Atlas, flux Google réel, quota
Atlas, message réel de limite d'usage, assistant avec les modèles
locaux, glisser-déposer et `webkitdirectory`, brouillons sur le vrai
Gmail, réplication et sauvegarde réelles, iPhone par Tailscale Serve.
**Recommandation** : une liste de recette (`docs/recette.md`) avec, pour
chaque point, la commande ou le geste, le résultat attendu et la date de
la dernière vérification. Effort M.
**Correction** : `docs/recette.md` liste 19 points (geste ou commande,
résultat attendu, date de dernière vérification — `jamais` tant qu'aucune
n'a été faite, l'environnement de développement n'ayant ni secrets ni
appareils), gardée par la norme `internal/projectinfo/recette_norm_test.go`
(forme des points, dates valides et pas dans le futur, commandes
`go test -tags` qui visent des paquets ayant ce tag, chaque thème de ce
constat couvert) ; les vérifications elles-mêmes restent à faire sur la
machine.

### QUA-06 — CLAUDE.md surdimensionné (corrigé)
**Gravité** : faible
**Emplacement** : `CLAUDE.md`, `internal/agent/brief.go`
**Constat** : plus de 4 000 lignes, dont l'essentiel est l'historique des
jalons. Il sert de contexte aux agents : tronqué pour l'agent local, lu en
entier (coût) par Claude, et difficile à tenir juste (des passages
contredisent des décisions plus récentes, par exemple les deux validations
humaines remplacées par le pilote automatique).
**Recommandation** : déplacer l'historique dans `docs/jalons.md` ; garder
dans CLAUDE.md le contexte, les contraintes, les exceptions, les décisions
en vigueur et un renvoi vers `docs/architecture-et-fonctionnalites.md`.
Effort M.
**Correction** : l'historique des jalons est déplacé tel quel dans
`docs/jalons.md` ; `CLAUDE.md` garde contexte, contraintes, exceptions, une
section « Décisions et règles en vigueur » et un état des jalons court, avec
un renvoi vers `docs/architecture-et-fonctionnalites.md`. La page
Architecture et son empreinte lisent les deux fichiers
(`projectinfo.ReadProjectDoc`). Les tickets d'audit écrivent leur détail
dans `docs/jalons.md`. La norme `internal/projectinfo/claudemd_norm_test.go`
borne `CLAUDE.md` à 700 lignes et chaque entrée de jalon à 12 lignes.

### QUA-07 — Pas d'analyse statique au-delà de `go vet` (corrigé)
**Gravité** : faible
**Emplacement** : `Makefile`, `internal/workspace/checker.go`
**Constat** : `gofmt` et `go vet` sont propres et vérifiés à chaque ticket.
`staticcheck` n'est pas installé : code mort, erreurs ignorées et
simplifications ne sont pas détectés.
**Recommandation** : cible `make lint` (`staticcheck` lancé par `go run`,
hors `go.mod`), d'abord en information, puis dans la vérification des
tickets une fois la base nettoyée. Effort S.
**Correction** : cible `make lint` (`go run
honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...`, hors
`go.mod`, réseau requis), informative : elle n'entre pas dans
`workspace.Checker` tant que la base n'est pas nettoyée (sans réseau,
`go run …@latest` y échouerait de toute façon). Même norme
(`internal/projectinfo/makefile_norm_test.go`).

### QUA-08 — Couverture faible de quelques paquets (corrigé)
**Gravité** : faible
**Emplacement** : `internal/formats/local.go`, `internal/trading/mongo_store.go`, `cmd/jarvis-launcher/main.go`
**Constat** : couverture unitaire (annexe F) : `formats` 14,6 % (la
conversion réelle est sous `integration`), `trading` 44,8 %, `accounts`
55,9 %, `dbsync` 56,0 % (Mongo réel sous `integration`),
`cmd/jarvis-launcher` 0 % (orchestration, logique dans
`internal/launcher`). Le reste est entre 61 % et 100 %.
**Recommandation** : mesurer la couverture **avec** `-tags=integration` sur
la machine qui a les secrets ; ajouter des tests unitaires là où la
logique n'est pas liée à un outil externe (`accounts`, `trading`).
Effort M.
**Correction** : cible `make cover-integration` (`go test
-tags=integration -coverprofile=… ./...` puis `go tool cover -func`),
gardée par la norme `TestMakefile_HasCoverIntegrationTarget`, et point de
recette REC-22 pour la mesure sur la machine qui a les secrets. Tests
unitaires ajoutés, chacun vu rouge par une mutation : `accounts`
(environnement préféré, environnements d'un user, purge des sessions,
hash de jeton, `Config.String`/`Normalize`, filtre d'adresse littéral)
55,9 % → 59,3 % (le reste est le `MongoStore`, sous `integration`) ;
`trading` (seuil d'alerte, tri, refus sans portée du `MongoStore`, clés
portées par l'environnement) 44,8 % → 62,9 %. Mesure partielle avec
`-tags=integration` le 2027-01-01, sans `MONGO_URI` : `formats` 81,8 %
(LibreOffice présent), `dbsync` 51,2 % (Mongo sauté). `cmd/jarvis-launcher`
reste à 0 %, choix assumé : orchestration seule, logique testée dans
`internal/launcher`.

### QUA-09 — Journalisation non structurée (corrigé)
**Gravité** : faible
**Emplacement** : `cmd/jarvisapp/main.go`, `internal/webapp/jobs.go`
**Constat** : `log.Printf` partout, sans identifiant de job, de ticket ni
d'environnement systématique ; rejouer un document (exigence de
CLAUDE.md) suppose de chercher à la main dans un journal texte.
**Recommandation** : `log/slog` (bibliothèque standard), avec des
attributs `job`, `ticket`, `env`, `user` posés depuis la portée ; sortie
JSON en option. Migration progressive, paquet par paquet. Effort L.
**Correction** : paquet `internal/logging` (handler `slog` qui ajoute
`env` et `user` depuis la portée `tenancy`, `job` et `ticket` depuis
`logging.WithJob`/`WithTicket`), option `--log-format text|json`,
`slog.SetDefault` au démarrage (les `log.Printf` restants passent par le
même handler) ; `main.go`, `internal/webapp` et `internal/tickets`
migrés, verrouillés par la norme
`internal/projectinfo/slog_norm_test.go`, dont la liste s'allonge paquet
par paquet.

### QUA-10 — Stores sans contrat Fake/Mongo partagé (corrigé)
**Gravité** : faible
**Emplacement** : `internal/agents/mongo_store.go`, `internal/changes/mongo_journal.go`
**Constat** : la plupart des stores passent un même contrat pour leur fake
et leur implémentation Mongo (bonne pratique du projet, cf. jalon 23). Les
prompts des agents et le journal des modifications ont un test Mongo à
part, sans contrat partagé avec le fake : les deux peuvent diverger.
**Recommandation** : extraire un contrat commun pour `agents` et
`changes` (journal et changeset), exécuté sur le fake et, sous
`integration`, sur Mongo. Effort M.
**Correction** : contrats `storeContract` (`internal/agents`),
`journalContract` et `changesetContract` (`internal/changes`), joués sur
les fakes et, sous `integration`, sur Mongo (`TestMongoStore_Contract`,
`TestMongoJournal_Contract`, `TestMongoChangesetStore_Contract`, qui
remplacent les anciens tests Mongo à part). Divergence trouvée et
corrigée : `FakeJournal.List` sans environnement rendait tout le journal,
`MongoJournal` rien — la fake suit désormais le cloisonnement. Écarts
laissés hors contrat, assumés : l'ordre à instant égal (la fake garde
l'ordre d'arrivée, Mongo n'a pas de départage) et un identifiant
d'opération en double (Mongo refuse, la fake accepte ; `Stager` tire des
identifiants aléatoires). Contrats Mongo non joués ici faute de
`MONGO_URI` : REC-22.

### QUA-11 — Test intermittent dans `internal/notes` (corrigé)
**Gravité** : info
**Emplacement** : `internal/notes/service_caret_test.go:99`
**Constat** : `TestService_SaveNoteText_CreatesCaretTasks` comparait la
deuxième tâche par sa position, alors que deux tâches créées avec la même
horloge figée n'ont pas d'ordre garanti : le test échouait une fois sur
quelques-unes (vu pendant cet audit), ce qui aurait fait échouer au hasard
la vérification de n'importe quel ticket.
**Recommandation** : corrigé par ce ticket (la tâche est cherchée par son
titre ; 200 exécutions vertes). Règle à retenir : ne jamais comparer par
position des éléments triés sur une date égale. Effort S.

## Plan de remédiation

Chaque ligne est un titre de ticket prêt à créer, avec ses critères
d'acceptation. Jarvis crée et lance au démarrage un ticket par ligne (clé
« Audit NN » dans le titre, une seule fois) : ne jamais renuméroter ces
lignes, en ajouter seulement à la fin.

**Vague 1 — immédiat**

1. *Refuser les hôtes inconnus (rebinding DNS)* — SEC-01. Critères : tout
   `Host` hors liste → 421, sur toutes les routes y compris statiques ;
   norme `chi.Walk` ; l'iPhone par `--public-url` et Tailscale fonctionne.
2. *En-têtes anti-encadrement et de sécurité* — SEC-02. Critères :
   `frame-ancestors 'self'`, `X-Frame-Options`, `nosniff`,
   `Referrer-Policy` sur toutes les pages ; les aperçus restent affichés.
3. *Environnement minimal pour Claude Code* — SEC-03. Critères : aucune
   variable `MONGO_*` dans l'environnement du CLI (test avec un faux
   binaire) ; `GOPROXY=off` pour le développement ; l'authentification du
   CLI fonctionne toujours.
4. *Pas de déploiement automatique sans authentification* — SEC-05.
   Critères : sans `oauth.json`, un diff prêt attend une validation ; le
   démarrage et la page Tickets le disent.
5. *Journaux et dossiers de `~/.jarvis` privés* — SEC-11. Critères :
   journaux 0600, dossiers 0700, corrigés au démarrage ; test.

**Vague 2 — court terme**

6. *Retirer `go mod tidy` et bloquer les changements de `go.mod`* — SEC-04.
7. *Serveur HTTP avec délais et arrêt propre* — SEC-07 et QUA-03.
8. *Commande sûre pour les sous-processus* — SEC-10.
9. *Archivage et « payé » soumis au mode validation* — SEC-12.
10. *Bornes de taille sur les clients des services locaux* — SEC-14.
11. *`make vuln` et `make lint`* — SEC-15 et QUA-07.
12. *Normes `templ.Raw` et `GET` sans action* — SEC-09 et SEC-16.
13. *Réparer les tests d'intégration Mongo des jobs* — QUA-01.
14. *Liste de recette* — QUA-05.

**Vague 3 — fond**

15. *Bac à sable pour le code des tickets et les conversions* — SEC-17 et
    SEC-13.
16. *CSP complète* (scripts inline sortis) — suite de SEC-02.
17. *Découper `main.go` et `jobs.go`* — QUA-02.
18. *CLAUDE.md court, historique dans `docs/jalons.md`* — QUA-06.
19. *`log/slog` avec job, ticket et environnement* — QUA-09.
20. *Contrats partagés pour `agents` et `changes`, mutation des tests non
    vus rouges, couverture avec intégration* — QUA-10, QUA-04, QUA-08.

## Annexes

### A. Sous-processus (`exec.Command`, hors tests)

Aucun n'utilise de shell ; les arguments venant d'un utilisateur sont des
chemins de fichiers temporaires créés par Jarvis ou des identifiants
validés.

| Fichier | Binaire | Environnement | Délai | Groupe tué |
|---------|---------|---------------|-------|------------|
| `internal/claudecode/cli.go` | claude | liste blanche (SEC-03) | oui (1 h) | oui, au délai et après la session |
| `internal/workspace/checker.go` | go, gofmt, templ | vidé | oui | oui |
| `internal/workspace/workspace.go` | git | contrôlé (pas d'invite) | contexte | non |
| `internal/deploy/deployer.go` | go build | hérité | contexte | non |
| `internal/deploy/smoke.go` | nouveau binaire | contrôlé | oui | oui |
| `cmd/jarvisapp/visual.go` | binaire du ticket | contrôlé | oui | oui |
| `internal/visual/reviewer.go` | Chrome sans interface | hérité, profil temporaire | oui | non |
| `internal/formats/local.go` | soffice, sips, heif-convert | liste blanche, profil dédié | oui (3 min) | oui |
| `internal/triage/extractor.go` | pdftotext | liste blanche | contexte | oui |
| `internal/bbox/pdftotext_extractor.go` | pdftotext -bbox | liste blanche | contexte | oui |
| `internal/parsing/pdftoppm_renderer.go` | pdftoppm | liste blanche | contexte | oui |
| `internal/testrunner/runner.go` | go test -json | liste blanche (`MONGO_URI` pour l'intégration seulement) | contexte | oui |
| `internal/projectinfo/git.go` | git (hash hexadécimal seulement) | hérité | contexte | non |
| `internal/models/process.go` | llama-server, lsof | liste blanche | santé bornée | oui (détaché) |
| `internal/launcher/process.go` | llama-server, jarvisapp | contrôlé | non (longue durée) | non |
| `internal/backup/dumper.go` | mongodump (URI par fichier 0600) | vidé | contexte | non |
| `internal/backup/uploader.go` | commande configurée, sans shell | contrôlé | oui | oui |
| `cmd/jarvis-launcher/main.go` | osascript, open | hérité | non | non |

### B. `templ.Raw`

| Emplacement | Contenu | Preuve d'échappement |
|-------------|---------|----------------------|
| `cmd/jarvisapp/templates/architecture.go:93` | Markdown (CLAUDE.md, notes) | `projectinfo.RenderMarkdown` échappe tout (tests `markdown_test.go`) |
| `cmd/jarvisapp/templates/notes.templ:129` | texte d'une note | même fonction, après `notes.RenderCaretLines` (qui ne produit que du Markdown) |
| `cmd/jarvisapp/templates/code.go:51` | code Go coloré | jetons échappés un à un (`internal/highlight`) |
| `cmd/jarvisapp/templates/diff.go:58` | diff d'un commit ou d'un ticket | lignes échappées, testé avec un `<script>` (jalon 28) |
| `cmd/jarvisapp/templates/architecture.templ:170` | SVG de l'infrastructure | produit par Jarvis, textes échappés |
| `cmd/jarvisapp/templates/upload.templ:80` | script de l'import de dossier | constante du code — retiré au point 16 (CSP complète) : le script est dans `static/app.js` |

### C. Fichiers sensibles et permissions

| Fichier | Contenu | Permissions |
|---------|---------|-------------|
| `~/.jarvis/secret.key` | clé AES-256 | 0600 |
| `~/.jarvis/mail.json` | boîte, mot de passe chiffré | 0600 |
| `~/.jarvis/oauth.json` | client OAuth Google | 0600 (attendu) |
| `~/.jarvis/launcher.json` | réglages, URI Atlas en clair | 0600, dossier 0700 |
| `~/.jarvis/models.json`, `deploy.json`, `db-fallback.json` | profils, marqueurs | 0600 |
| `~/.jarvis/backups/` | archives de la base, non chiffrées | dossier 0700 |
| `~/.jarvis/logs/*.log` | journaux, **lien de secours** | 0600, dossier 0700 (SEC-11, corrigé) |

### D. Sorties réseau

| Paquet | Destination | Délai | Taille bornée |
|--------|-------------|-------|---------------|
| `internal/polymarket` | API Gamma, CLOB, data-api | 20 s | oui (16 Mo) |
| `internal/news` | flux RSS, GDELT | 30 s | oui |
| `internal/googleauth` | Google OAuth | 15 s | oui |
| `internal/claudecode` | API Anthropic (par le CLI) | session | — |
| `internal/vlm`, `internal/llm`, `internal/agent`, `internal/visual` | llama.cpp local | contexte | oui (64 Mo, SEC-14 corrigé) |
| `internal/cameras` | go2rtc local | 5 s | oui (64 Mo, SEC-14 corrigé) |
| `internal/imap` | serveur IMAP (TLS) | contexte | littéraux bornés à 64 Mo |
| `internal/backup` | commande d'envoi configurée | oui | — |

### E. Routes `GET`

Toutes les routes `GET` du routeur (`cmd/jarvisapp/*.go`) ont été relues :
pages, fragments HTMX, fichiers (PDF, original, aperçu, miniature, pièce
jointe), état (`/admin/architecture/version`, `/sidebar`). Seules
écritures : `/auth/local`, `/auth/callback` (authentification) et la
miniature calculée au premier affichage. Les autres actions sont en
`POST` ou `DELETE`, toutes couvertes par le contrôle d'origine
(`TestMutatingRoutes_RejectCrossSiteRequests`).

### F. Sorties des outils (commit `20e9750`)

- `gofmt -l .` : aucun fichier.
- `go vet ./...` : aucun avertissement.
- `go build ./...` : succès.
- `go test -cover ./...` : tout vert sauf un échec intermittent
  (`internal/notes`, cf. QUA-11, corrigé). Couverture par paquet :
  `cmd/jarvis` 70,2 % · `cmd/jarvis-launcher` 0 % · `cmd/jarvisapp` 67,2 %
  · accounts 55,9 · agent 90,6 · agents 74,4 · appicon 88,5 · assistant
  75,9 · assistantlocal 95,4 · backup 89,2 · bbox 68,1 · cameras 93,2 ·
  changes 66,3 · classify 86,4 · claudecode 91,3 · codemap 87,9 · collect
  66,4 · dbsync 56,0 · deploy 81,4 · diagram 94,9 · doctype 100 · email
  97,1 · extraction 89,2 · formats 14,6 · gate 92,7 · googleauth 82,4 ·
  highlight 89,4 · imap 82,1 · launcher 91,0 · llm 93,0 · mail 77,6 · mcp
  93,2 · models 84,1 · news 88,2 · notes 73,2 · parsing 67,5 · pipeline
  94,6 · polymarket 85,2 · projectinfo 94,0 · publicurl 96,0 · schema 94,7
  · secretbox 79,1 · store 85,6 · tenancy 92,3 · testmap 87,5 · testrunner
  88,2 · textview 95,2 · tickets 78,2 · trading 44,8 · triage 70,1 ·
  usagelimit 97,1 · visual 61,8 · vlm 92,5 · watch 80,0 · webapp 66,8 ·
  webguard 100 · workspace 79,0.
- `govulncheck`, `staticcheck` : non exécutés (outils absents).

### G. Points positifs constatés

- **Contrôle d'origine** sur toutes les routes modifiantes, verrouillé par
  une norme (`internal/webguard`).
- **Cloisonnement par portée** : chaque store refuse une méthode sans
  portée (norme par réflexion), contrats d'isolation Fake et Mongo, 404 et
  jamais 403 pour un objet d'un autre environnement.
- **Sessions** : jeton aléatoire de 32 octets, seul son SHA-256 est
  stocké ; droits relus à chaque requête ; OAuth avec PKCE.
- **Secrets** : mot de passe IMAP chiffré (`internal/secretbox`), URI de
  sauvegarde par fichier 0600 et jamais en argument, demande à Claude par
  l'entrée standard.
- **Contenus de tiers** : échappés partout ; aperçus sous CSP stricte en
  iframe `sandbox` ; liens de paiement jamais cliquables ; emails HTML
  convertis en texte ; images distantes bloquées.
- **Sous-processus** : jamais de shell ; git avec `--end-of-options` et
  hash hexadécimal seulement ; `GIT_TERMINAL_PROMPT=0`.
- **Agents** : outils de fichiers bornés au dossier de travail, assistant
  sans outil intégré par défaut, aucun outil d'envoi d'email (norme
  `TestNoSMTPAnywhere`), destinataire d'un brouillon jamais choisi par le
  modèle.
- **Déploiement** : avance rapide seulement, essai à blanc isolé, retour
  arrière par le lanceur, jamais de push forcé.
