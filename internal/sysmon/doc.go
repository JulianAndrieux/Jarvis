// Package sysmon : supervision de la machine — charge (CPU, mémoire,
// disque, réseau, GPU), espace disque, tailles des bases MongoDB et des
// dossiers de Jarvis, disponibilité de l'application. Tout est lu
// localement (/proc, statfs, nvidia-smi, commandes de statistiques de
// MongoDB) ; rien ne sort de la machine.
package sysmon
