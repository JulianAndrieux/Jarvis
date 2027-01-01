package main

import (
	"log"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// commitBases : les stores sur lesquels un commit applique les
// modifications en attente.
type commitBases struct {
	Notes    notes.Store
	Jobs     webapp.Store
	Folders  webapp.FolderStore
	Projects projects.Store
	Mail     mail.Store
}

// wireCommitter : un seul commit pour tous les genres d'entités, chaque
// paquet fournissant l'Applier de ce qu'il possède. Rien sans changeset.
func wireCommitter(srv *Server, changeset changes.ChangesetStore, stager *changes.Stager, b commitBases, autoCommit bool) {
	if changeset == nil {
		return
	}
	srv.Changeset = changeset
	srv.Committer = &changes.Committer{Staged: changeset, Appliers: []changes.Applier{
		notes.Applier{Base: b.Notes},
		webapp.Applier{Base: b.Jobs, Folders: b.Folders},
		webapp.FolderApplier{Base: b.Folders},
		projects.Applier{Base: b.Projects},
		// Archivage et « payé » de l'assistant en mode validation
		// (SEC-12).
		mail.Applier{Base: b.Mail},
	}}
	if autoCommit {
		// Même Committer que le bouton : les conflits par champ restent
		// en attente, rien n'est appliqué par-dessus quelqu'un d'autre.
		stager.AutoCommit, stager.Logf = srv.Committer, log.Printf
		srv.AutoCommit = true
		log.Printf("jarvisapp: commit automatique des modifications activé")
	}
}
