# Instance de test

Une seule branche, `main`. Une nouveauté y arrive **éteinte**, est allumée
et essayée sur la machine de test, puis allumée en prod si le test est bon
(Admin > Fonctionnalités sur chaque machine).

## La machine

- Un portable Windows 11 du tailnet, dédié au test. Ubuntu 24.04 sous WSL2,
  avec les mêmes versions que la prod : MongoDB 8.0 (`rs0`), Go, poppler,
  LibreOffice, en plus Chrome et bubblewrap.
- SSH : `jarvis-test-win` (Windows) et `jarvis-test` (Linux, à travers
  Windows, aucun port de plus), dans `~/.ssh/config` de la prod. Le pare-feu
  n'accepte que la machine de prod.
- Linux démarre avec le portable, sans session ouverte (tâche planifiée
  « Jarvis test - keep Linux running ») ; écran éteint après une minute,
  jamais de veille sur secteur.
- Services : `mongod`, `jarvis-llm`, `jarvis-vlm` (processeur seul, donc bien
  plus lents qu'en prod) et `jarvisapp` sur `127.0.0.1:8090`.

## Ce qui la sépare de la prod

- Base `jarvis_test`, sur la machine : jamais Atlas ni la base de prod.
- Documents fictifs seulement (`testdata/`) ; ni boîte mail, ni agenda.
- Dépôt sans remote : elle ne peut rien pousser sur GitHub.
- Tickets, agent sécurité, collecte, sauvegardes et réplication coupés par
  ses options : seule la prod écrit du code.

## Mettre à jour

    scripts/test_deploy.sh            # main
    scripts/test_deploy.sh <commit>   # un commit pas encore dans main

Il refuse (code 3) si des documents sont en cours de lecture : le
redémarrage interromprait un essai. `FORCE=1` passe outre.

Le script écrit `~/.jarvis/test-instance.json` sur la prod (nom, adresse,
version, date) : le schéma d'Admin > Architecture le relit et sonde la
machine. Supprimer le fichier retire la machine du schéma.
Voir l'application : `ssh -L 8091:127.0.0.1:8090 jarvis-test`, puis
`http://localhost:8091`.
