// Package backup sauvegarde chaque soir la base MongoDB locale (ticket
// « MongoDB », jalon 57) : archive compressée par mongodump, gardée sur le
// serveur (les N plus récentes), puis envoyée par une commande configurée
// (rclone…) vers le service cloud de l'utilisateur — rien ne part tant que
// cette commande n'est pas donnée. Une sauvegarde manquée (machine
// éteinte à l'heure dite) est rattrapée au démarrage.
package backup
