# Base MongoDB locale, réplique Atlas, sauvegardes du soir (jalon 57)

Jarvis utilise en priorité une base MongoDB **locale** au serveur. Atlas en
devient une **réplique**, que Jarvis tient à jour lui-même (change streams,
`internal/dbsync`). Une **sauvegarde compressée** de la base part chaque soir
à 22 h (`internal/backup`), gardée sur le serveur et, si configuré, envoyée
vers un service cloud.

Tant que `MONGO_LOCAL_URI` est vide, rien ne change : Atlas seul, comme avant.

Recette : `docs/recette.md`, REC-02 et REC-03.

## 1. Installer mongod en replica set à un nœud (WSL2 / systemd)

Les change streams exigent un replica set. Un seul nœud suffit.

```
# Paquets officiels MongoDB (mongod, mongosh, mongodb-database-tools)
sudo apt install mongodb-org mongodb-database-tools

# /etc/mongod.conf
net:
  bindIp: 127.0.0.1
  port: 27017
replication:
  replSetName: rs0
  oplogSizeMB: 2048      # assez pour couvrir une coupure d'Atlas de plusieurs jours

sudo systemctl enable --now mongod
mongosh --eval 'rs.initiate({_id: "rs0", members: [{_id: 0, host: "127.0.0.1:27017"}]})'
mongosh --eval 'db.hello().setName'   # doit afficher rs0
```

Puis, dans `~/.jarvis/jarvisapp.env` (lu par le service systemd) :

```
MONGO_LOCAL_URI=mongodb://127.0.0.1:27017/?replicaSet=rs0
```

`MONGO_URI` (Atlas) reste requis : c'est la réplique, et le repli.

## Ce qui reste sur le serveur

Les documents (`--db-local-only` : `jobs`, `jobs_files.*`) **ne sont pas
envoyés à Atlas**, trop petit pour eux. La copie qu'Atlas en avait à la mise
en service y reste, figée. Pendant un repli sur Atlas, la bibliothèque est
donc incomplète ; au retour, Jarvis ajoute les documents déposés entre-temps
sans remplacer ni supprimer ceux de la base locale (un document supprimé
localement mais encore présent sur Atlas réapparaît alors).

## 2. Ce qui se passe au démarrage

Jarvis attend la base locale jusqu'à une minute avant de se replier.

| Situation | Base utilisée | Action |
|---|---|---|
| Pas de `MONGO_LOCAL_URI` | Atlas | aucune (comme avant) |
| Première mise en service | locale | copie complète Atlas → local, puis réplication |
| Déjà initialisée | locale | réplication reprise au jeton enregistré |
| Base locale injoignable | **Atlas (repli)** | marqueur `~/.jarvis/db-fallback.json`, réplication coupée |
| Retour après un repli | locale | **sauvegarde de la base locale**, copie Atlas → local, marqueur retiré, réplication |

La première copie peut être longue (fichiers GridFS compris) ; elle est
journalisée collection par collection et se relance sans dommage si elle est
interrompue. Vérifier que `TimeoutStartSec` du service systemd ne la coupe
pas (`TimeoutStartSec=infinity` au besoin).

Le repli ne se décide qu'au démarrage. Si la base locale tombe en cours de
route, les écritures échouent (comme aujourd'hui quand Atlas tombe) :
redémarrer Jarvis bascule sur Atlas.

**Atlas est désormais écrit par Jarvis seul.** Une écriture directe dans Atlas
(script, instance de test sur `jobs_test`) peut être écrasée ou supprimée par
une convergence complète local → Atlas (oplog dépassé, conflit persistant).

Les collections des instances de contrôle (`*_deploycheck`, `*_visualcheck`,
`*_check…`) et `_jarvis_sync` (le jeton de reprise) ne sont jamais répliquées
ni sauvegardées.

## 3. Sauvegardes

- `mongodump --archive --gzip` de la base en service, chaque jour à
  `--backup-time` (22:00 par défaut, heure locale du serveur — vérifier
  `timedatectl` sous WSL2) ; un créneau manqué (PC éteint) est rattrapé au
  démarrage.
- **Sans les fichiers des documents** (`--backup-light-skip`) : la fiche, le
  texte et le classement y sont, pas les PDF.
- **Sauvegarde complète**, fichiers compris, tous les 7 jours une heure plus
  tard, dans `~/.jarvis/backups/complet/`, 2 gardées (`--backup-full-days`,
  `--backup-full-keep`). Jamais envoyée par `--backup-upload-cmd`.
- **Restaurer la bibliothèque** : d'abord la dernière complète, puis la
  quotidienne la plus récente par-dessus (`--drop` ne touche que les
  collections présentes dans l'archive).
- Tout est sur le disque du serveur : aucune ne protège d'une panne de ce
  disque sans copie ailleurs.
- Fichiers `~/.jarvis/backups/jarvis-AAAA-MM-JJ-HHMM.archive.gz`, les
  `--backup-keep` (14) plus récents gardés. État : `last.json`.
- L'URI passe par un fichier `--config` 0600 temporaire, jamais en argument.

### Envoi vers un service cloud (exception n° 10)

Rien ne part tant que `--backup-upload-cmd` est vide. La commande est lancée
**sans shell** ; `{file}` est le chemin de l'archive, `{name}` son nom :

```
--backup-upload-cmd 'rclone copyto {file} jarvis-crypt:backups/{name}'
```

rclone couvre S3, Scaleway, OVH, Backblaze… **Jarvis ne chiffre pas les
sauvegardes** : utiliser un remote rclone `crypt`, avec une phrase de passe
gardée ailleurs que sur le serveur (`rclone config` → `crypt`). Chiffrer avec
`~/.jarvis/secret.key` rendrait la sauvegarde inutilisable si le serveur est
perdu.

`~/.jarvis/mail.json` et `secret.key` ne sont pas dans la base, donc pas dans
les sauvegardes : après une restauration sur une autre machine, ressaisir le
mot de passe de la boîte mail.

### Restaurer

```
# Tout, dans la base d'origine (Jarvis arrêté) :
mongorestore --uri "$MONGO_LOCAL_URI" --archive=jarvis-2026-12-21-2200.archive.gz --gzip --drop

# Dans une base à part, pour inspecter :
mongorestore --uri "$MONGO_LOCAL_URI" --archive=… --gzip \
  --nsFrom 'jarvis.*' --nsTo 'jarvis_restore.*'
```

Après une restauration dans `jarvis`, supprimer l'état de la réplication
(`db._jarvis_sync.drop()`) : au démarrage suivant, Jarvis recopiera depuis
Atlas — ou, si c'est la base restaurée qui doit faire foi, lancer une
convergence complète local → Atlas en supprimant seulement le champ
`resume_token` du document `replicator`.

## 4. Options

`--mongo-local-uri` (ou `MONGO_LOCAL_URI`), `--db-sync`, `--db-fallback-marker`,
`--backup`, `--backup-dir`, `--backup-time`, `--backup-keep`,
`--backup-upload-cmd`, `--mongodump-bin`. L'essai à blanc du déploiement et la
relecture visuelle tournent avec `--db-sync=false --backup=false`.
