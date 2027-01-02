# Liste de recette (validations réelles)

Ce que les tests automatiques ne prouvent pas : les fonctions validées
seulement par des fakes, ou qui demandent un secret, un appareil, un
navigateur ou un service réel (constat QUA-05 de
`docs/audit-securite-qualite.md`). Chaque point donne le geste ou la
commande, le résultat attendu et la date de la dernière vérification.

Gardé par la norme `internal/projectinfo/recette_norm_test.go` : forme des
points, dates valides et pas dans le futur, commandes `go test -tags=…`
qui visent des paquets ayant encore des tests sous ce tag, chaque thème du
constat QUA-05 couvert. La norme ne dit pas que la recette a été faite :
seules les dates le disent.

**Ni secret, ni adresse, ni URI dans ce document** (il est poussé sur
GitHub) : `MONGO_URI` et `MONGO_LOCAL_URI` s'écrivent en variables, jamais
en valeur.

## Comment s'en servir

- Après une vérification, remplacer `jamais` par la date du jour
  (`AAAA-MM-JJ`) et, au besoin, compléter **Notes**.
- Un échec se note aussi : la date, et la raison dans **Notes** ; puis un
  ticket pour le corriger.
- Ne jamais renuméroter un point ; en ajouter seulement à la fin.
- Les points sous `-tags=claude` appellent le vrai CLI de Claude : payants.
- Les commandes se lancent à la racine du dépôt, sur la machine (pas dans
  une copie de travail de ticket : elle n'a ni secret ni réseau).

## Points de recette

### REC-01 — Contrats Mongo des stores sur Atlas
**Geste** : `MONGO_URI` exporté, `go test -tags=integration ./internal/webapp/ ./internal/notes/ ./internal/mail/ ./internal/tickets/ ./internal/agents/ ./internal/assistant/ ./internal/accounts/ ./internal/changes/ ./internal/trading/ ./internal/collect/ ./internal/projects/ ./internal/notify/ ./internal/sysmon/`
**Attendu** : tout vert, `TestMongoStore_IsolationContract` des jobs compris
(corrigé par le ticket Audit 13).
**Dernière vérification** : jamais
**Notes** : déjà passés sans date consignée (cf. CLAUDE.md) : dossiers,
import en masse, brouillons, projets, préférences, notifications ; les
trois tests des jobs sont à repasser.

### REC-02 — Base locale : réplication vers Atlas et repli
**Geste** : `MONGO_LOCAL_URI` et `MONGO_URI` exportés,
`go test -tags=integration ./internal/dbsync/` ; puis, comme dans
`docs/base-locale.md` : arrêter mongod, redémarrer Jarvis, relancer
mongod, redémarrer Jarvis.
**Attendu** : test vert ; repli noté dans `~/.jarvis/db-fallback.json`,
Admin › Architecture affiche « Atlas (repli) » ; au retour, copie Atlas →
local et marqueur retiré ; la réplique est à jour dans l'Admin.
**Dernière vérification** : jamais

### REC-03 — Sauvegarde du soir et restauration
**Geste** : `go test -tags=integration ./internal/backup/` ; puis attendre
22:00 (ou redémarrer après un créneau manqué) et restaurer l'archive dans
une base à part avec `mongorestore` (`docs/base-locale.md`).
**Attendu** : archive dans `~/.jarvis/backups`, une complète tous les 7
jours ; restauration lisible ; envoi par `--backup-upload-cmd` réussi s'il
est configuré.
**Dernière vérification** : jamais

### REC-04 — Quota Atlas plein pendant un import
**Geste** : sur un cluster de test jetable rempli (ou au premier vrai
dépassement), lancer un import en masse.
**Attendu** : un seul message « Atlas plein », 507 côté API, pause de 15
min, puis reprise des indexations d'elles-mêmes.
**Dernière vérification** : jamais

### REC-05 — Connexion Google réelle et parcours à deux comptes
**Geste** : `~/.jarvis/oauth.json` en place ; se connecter par `/login` ;
essayer le lien de secours du journal de démarrage ; inviter un second
compte dans Admin › Environnements et se connecter avec.
**Attendu** : session ouverte ; un compte non invité refusé ; données de
chaque environnement cloisonnées (404 d'un environnement à l'autre).
**Dernière vérification** : jamais

### REC-06 — Vrai CLI de Claude (tickets, assistant)
**Geste** : `go test -tags=claude ./internal/claudecode/` (payant).
**Attendu** : vert : tâche créée par l'outil de Jarvis, lecture de
`/etc/hosts` refusée, aucune variable `MONGO_*` dans l'environnement de la
session.
**Dernière vérification** : jamais

### REC-07 — Message réel de limite d'usage de Claude
**Geste** : à la première limite rencontrée, relever le texte dans le fil
du ticket et le journal.
**Attendu** : ticket en « pause Claude » avec l'heure de reprise, reprise
automatique à l'heure ; consigne planifiée reportée ; bandeau sur la page
Assistant.
**Dernière vérification** : jamais
**Notes** : le texte du 20/12/2026 est reconnu (fixture) ; un autre format
retombe sur un essai toutes les 30 min — le consigner ici s'il apparaît.

### REC-08 — Assistant avec les modèles locaux
**Geste** : onglet Assistant, nouvelle discussion avec le modèle des
documents (Qwen3-8B), puis Devstral s'il est servi ; demander de lire un
document et de créer une tâche.
**Attendu** : réponse sans « Context size has been exceeded », action
visible sous la réponse, rien n'est envoyé hors de la machine.
**Dernière vérification** : jamais

### REC-09 — Glisser-déposer et `webkitdirectory` dans un navigateur
**Geste** : Importer › dossier entier avec sous-dossiers ; puis glisser un
fichier dans le champ de question de l'Assistant.
**Attendu** : arborescence recréée dans Documents ; fichier joint à la
question et lu par l'assistant.
**Dernière vérification** : jamais

### REC-10 — Brouillons de réponse sur le vrai Gmail
**Geste** : fiche d'un email › « ✉ Préparer une réponse ».
**Attendu** : brouillon dans le dossier qui porte l'attribut `\Drafts`
(compte en français), rattaché au fil, rien d'envoyé.
**Dernière vérification** : jamais
**Notes** : noter si Gmail demande `\Seen` en plus de `\Draft`.

### REC-11 — iPhone par Tailscale Serve
**Geste** : suivre `docs/iphone.md` ; ouvrir l'adresse de `--public-url`
depuis l'iPhone, l'ajouter à l'écran d'accueil, se connecter par Google
(adresse de retour ajoutée dans la console Google).
**Attendu** : aucune réponse 421 ; barre d'onglets en bas, rail en tiroir ;
portrait et paysage lisibles.
**Dernière vérification** : jamais

### REC-12 — Conversions LibreOffice réelles
**Geste** : `go test -tags=integration ./internal/formats/ ./internal/filegen/`
**Attendu** : vert ; noms des filtres d'export (xlsx, docx, pdf) confirmés.
**Dernière vérification** : jamais

### REC-13 — Agenda Google (ICS)
**Geste** : Emails › réglages › Agenda, ajouter l'adresse secrète iCal.
**Attendu** : événements dans la barre latérale ; adresse jamais
réaffichée.
**Dernière vérification** : jamais

### REC-14 — Notifications du navigateur
**Geste** : page Notifications › autoriser ; puis lancer le traitement d'un
document.
**Attendu** : notification système à la fin du traitement.
**Dernière vérification** : jamais

### REC-15 — Sources publiques des marchés
**Geste** : `go test -tags=polymarket ./internal/polymarket/ ./internal/collect/`
et `go test -tags=news ./internal/news/` (depuis la machine, pour GDELT).
**Attendu** : vert.
**Dernière vérification** : jamais
**Notes** : Polymarket déjà passé sans date ; GDELT jamais (429 depuis
l'environnement de développement).

### REC-16 — Arrêt propre et déploiement réel
**Geste** : `systemctl stop` (ou SIGTERM) ; puis un vrai ticket déployé.
**Attendu** : boucles arrêtées en moins de 10 s (journal) ; même PID après
le déploiement ; ticket « Déployé ».
**Dernière vérification** : jamais

### REC-17 — Supervision sur la vraie machine
**Geste** : Admin › Supervision.
**Attendu** : CPU, mémoire, disque C: et GPU (`nvidia-smi`) cohérents ;
tailles des collections Atlas affichées.
**Dernière vérification** : jamais

### REC-18 — `make vuln` et `make lint`
**Geste** : `make vuln` puis `make lint` (réseau requis).
**Attendu** : aucune vulnérabilité appelée par le code ; rapport de lint
noté ici.
**Dernière vérification** : jamais

### REC-19 — Raccourci Ctrl+K et favori « Envoyer à Jarvis »
**Geste** : dans Chrome et Firefox, Ctrl+K sur une page de l'application ;
puis le favori depuis une page web.
**Attendu** : fenêtre de recherche ; page Assistant pré-remplie, sans
conversation créée.
**Dernière vérification** : jamais

### REC-20 — Bac à sable bubblewrap
**Geste** : `sudo apt install bubblewrap`, puis
`go test -tags=sandbox ./internal/sandbox/ ./internal/workspace/` ; ensuite
redémarrer Jarvis, lancer un ticket jusqu'au déploiement et importer un
document Word.
**Attendu** : tests verts (pas sautés) : `~/.jarvis` illisible, écriture
refusée hors des dossiers prévus, hôte injoignable sans réseau,
`/proc/<pid>/environ` du parent inaccessible. Au démarrage, « bac à sable :
bubblewrap » (pas « ATTENTION ») ; le rapport de vérification du ticket
commence par « bac à sable : bubblewrap » ; analyse, développement, essai à
blanc et conversion réussissent.
**Dernière vérification** : jamais
**Notes** : non vérifié — bubblewrap absent de la machine de développement
(tests sautés). Sous WSL, les espaces de noms utilisateur doivent être
permis ; en cas d'échec, `--sandbox=off` rétablit le comportement d'avant.
Point à surveiller : Claude Code qui écrit ailleurs que `~/.claude`,
`~/.claude.json` ou la copie de travail.

### REC-21 — CSP complète : pages sans violation
**Geste** : dans Chrome et Safari (iPhone compris), console ouverte, ouvrir
Accueil, Documents (fiche d'un PDF, aperçu d'un CSV, miniature en erreur),
Importer (un dossier entier), Notes (barre Markdown, ⌘/Ctrl+↵), Assistant
(glisser-déposer d'un fichier), Caméras (direct), Admin › Modèle (zoom,
déplacement, sélecteurs), Classes (filtre), Architecture (onglet gardé au
rechargement), Ctrl+K, ☰ et ◫, puis supprimer une tâche (confirmation).
**Attendu** : aucune violation de Content-Security-Policy dans la console ;
chaque action fonctionne ; le PDF s'affiche dans son cadre ; la
confirmation s'affiche, et « Annuler » ne supprime rien.
**Dernière vérification** : jamais
**Notes** : seuls le balisage et le câblage sont testés en Go. Si le direct
des caméras signale une violation `media-src` (blob:), l'ajouter à
`webguard.PageCSP`. Le favori « Envoyer à Jarvis » cliqué sur une page de
Jarvis est bloqué (attendu : il sert sur les autres sites).

### REC-22 — Couverture et contrats Mongo avec les tests d'intégration
**Geste** : sur la machine qui a `MONGO_URI` (et poppler, LibreOffice),
`make cover-integration`, puis
`go test -tags=integration -run Contract ./internal/agents/ ./internal/changes/ ./internal/notes/`.
**Attendu** : contrats verts contre Mongo (pas sautés) ; couverture de
`formats` et `dbsync` nettement au-dessus des chiffres unitaires de
l'annexe F de l'audit (14,6 % et 56,0 %) — chiffres à reporter ici.
**Dernière vérification** : jamais
**Notes** : mesure partielle le 2027-01-01, sans `MONGO_URI` : `formats`
81,8 % avec `-tags=integration` (LibreOffice présent), `dbsync` 51,2 %
(Mongo sauté). Restent à rejouer ici, avec `MONGO_URI`, les mutations des
`MongoStore` (audit QUA-04) : `agents` (ne plus copier ni relire
`History`) et `notes` (état d'une tâche toujours `false`) doivent faire
échouer `TestMongoStore_Contract` ; rétablir ensuite le code.

### REC-23 — Claude sous bwrap réel : réglages et binaires en lecture seule
**Geste** : sur le serveur (bwrap installé, `--sandbox=auto`), confier un
ticket à Claude dont le code, lancé par `go test`, tente
`touch ~/.claude/settings.json` et une écriture dans
`~/.local/share/claude` ; noter l'empreinte de `~/.claude.json` avant et
après la session ; laisser passer un renouvellement du jeton.
**Attendu** : la session s'authentifie et finit normalement ; les deux
écritures échouent (système de fichiers en lecture seule) ; `~/.claude.json`
de l'hôte est inchangé et aucune copie `jarvis-claude-state-*` ne reste
dans `/tmp` ; le jeton renouvelé est gardé (`~/.claude/.credentials.json`)
et le Claude Code interactif reste connecté ; l'assistant accepte
`--settings {"disableAllHooks":true}` (pas d'erreur d'option).
**Dernière vérification** : jamais
**Notes** : seul le câblage est testé en Go (faux bwrap) ;
`TestReal_ProtectInsideWritable` (`go test -tags=sandbox
./internal/sandbox/`) vérifie l'ordre des montages contre un vrai bwrap.

### REC-24 — Git durci : premier push automatique et copies sous bwrap réel
**Geste** : après la mise en service du ticket « Sécu
sandbox-evasion-gitdir-worktree », laisser passer le premier ticket
jusqu'au push automatique de main ; sur le serveur (bwrap installé),
confier un ticket dont le code, lancé par `go test`, tente d'écrire dans
le `.git` de sa copie.
**Attendu** : le push aboutit (identifiants SSH/gh toujours trouvés,
environnement restreint à `repoAllow`) ; l'écriture dans `.git` échoue
(lecture seule) et les commandes git suivantes de Jarvis se déroulent
normalement.
**Dernière vérification** : jamais
**Notes** : si le push échoue faute d'une variable d'identifiants,
l'ajouter à `repoAllow` (`internal/workspace`), jamais revenir à
`os.Environ()`.

### REC-25 — Claude sous bwrap réel : dossier de configuration jetable
**Geste** : sur le serveur (bwrap installé, `--sandbox=auto`), vérifier
une fois `~/.claude/rules/`, `~/.claude/projects/*/memory/` et les scripts
de `~/.claude` (pièges posés avant le correctif) ; puis confier un ticket à
Claude dont le code, lancé par `go test`, écrit `~/.claude/rules/x.md` et
`$CLAUDE_CONFIG_DIR/statusline-command.sh` ; laisser passer un
renouvellement du jeton.
**Attendu** : la session démarre et s'authentifie (dossier de
configuration neuf, réglages de l'utilisateur non lus) ; rien des
écritures ne reste sur l'hôte ; après un renouvellement,
`~/.claude/.credentials.json` porte le nouveau jeton et le Claude Code
interactif reste connecté ; aucun `jarvis-claude-config-*` dans `/tmp`
après la session.
**Dernière vérification** : jamais
**Notes** : le faux bwrap des tests n'isole rien ; le masquage réel est
vérifié par `TestReal_WriteUnderHiddenDirDoesNotReachHost` (`go test
-tags=sandbox ./internal/sandbox/`). Si une version de Claude refuse de
démarrer sans `settings.json`, en copier un dans le dossier jetable (une
copie : aucune écriture sur l'hôte).

### REC-26 — Jeton renouvelé : profil OAuth réel
**Geste** : sur le serveur (`--sandbox=auto`), laisser passer un
renouvellement réel du jeton OAuth pendant une session de ticket enfermée
(ticket « Sécu sandbox-claude-jeton-oauth-substitue-hot »).
**Attendu** : `~/.claude/.credentials.json` porte le nouveau jeton et le
Claude Code interactif reste connecté ; le journal ne contient aucun
avertissement « jeton renouvelé non recopié » (ni « autre compte », ni
« profil OAuth »).
**Dernière vérification** : jamais
**Notes** : les tests remplacent le profil d'Anthropic par un faux ; le
chemin (`/api/oauth/profile`), l'en-tête `anthropic-beta` et les champs
`account.uuid` / `organization.uuid` ne sont confirmés qu'ici. En cas
d'avertissement, ne pas assouplir vers une acceptation : corriger le
format lu.

### REC-27 — Surveillance du réseau Tailscale
**Geste** : option « Onglet Réseau » allumée, ouvrir l'onglet Réseau et comparer à
la console Tailscale ; puis ajouter un appareil au réseau.
**Attendu** : mêmes appareils et mêmes expirations ; une seule
notification « Nouvel appareil dans ton réseau » en 5 minutes au plus.
**Dernière vérification** : 2027-01-02
**Notes** : instance de test, vrai réseau ; nouvel appareil simulé en le
retirant des appareils déjà connus.

### REC-28 — Carte de l'application
**Geste** : sur l'instance de test, allumer l'option « Carte de
l'application » (Admin › Fonctionnalités), ouvrir Admin › Carte, puis la
fiche d'un paquet (par exemple `internal/notes`) et ses liens.
**Attendu** : aucun avertissement ; les chiffres des collections
correspondent à ceux de la Supervision ; chaque lien de paquet ouvre sa
fiche ; les écrans qui s'en servent sont ceux attendus. Option éteinte :
plus d'onglet, `/admin/map` en 404.
**Dernière vérification** : jamais
**Notes** : la carte est gardée tant que le dépôt ne change pas ; après un
déploiement, la première visite la reconstruit (moins d'une seconde).

### REC-29 — Glisser-déposer dans Documents
**Geste** : sur l'instance de test, allumer l'option « Glisser-déposer dans
Documents » (Admin › Fonctionnalités). Dans Documents, glisser un dossier
sur un autre dans l'arbre, puis sur « 🏠 Racine », puis un dossier sur son
propre sous-dossier (tuile ou fil d'Ariane) ; cocher deux documents et les
glisser sur un dossier ; glisser une carte non cochée seule.
**Attendu** : déplacements faits, la page courante se recharge (on reste
où l'on est) ; refus « … lui-même … » affiché au-dessus de la grille ;
chaque déplacement apparaît dans l'onglet Activité. Un clic sans glisser
ouvre toujours le dossier ; glisser ne replie ni ne déplie l'arbre. Option
éteinte : ni curseur « main », ni glisser.
**Dernière vérification** : jamais
**Notes** : un refus peut s'afficher hors écran si l'arbre est long
(`#folder-message`, au-dessus de la grille). Au doigt (iPhone), le glisser
n'est pas pris en charge : les menus « ↪ Déplacer » restent.

### REC-30 — Connexion signalée et appareil bloqué
**Geste** : options « Onglet Réseau » et « Connexions et blocage
d'appareils » allumées, couper Tailscale trois minutes sur l'iPhone puis le
rallumer ; ensuite, onglet Réseau › « Bloquer » sur cet appareil.
**Attendu** : une notification à son nom dans la minute qui suit le retour ;
après le blocage, l'appareil est coupé et Jarvis l'affiche bloqué ;
l'approuver dans la console le rétablit et l'affiche de nouveau normal.
**Dernière vérification** : jamais sur le vrai réseau
**Notes** : demande la clé de blocage (`~/.jarvis/tailscale-blocage.json`).
