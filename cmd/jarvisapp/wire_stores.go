package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/trading"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// appStores : les stores MongoDB de l'application, ouverts au démarrage.
type appStores struct {
	Agents    *agents.Registry
	Notes     *notes.MongoStore
	Projects  *projects.MongoStore
	Trading   *trading.MongoStore
	Mail      *mail.MongoStore
	Journal   *changes.MongoJournal
	Recorder  *changes.Recorder
	Changeset changes.ChangesetStore
	Stager    *changes.Stager
	Jobs      *webapp.MongoStore
	Folders   *webapp.MongoFolderStore
}

// agentModels : les modèles annoncés par l'onglet Agents.
func agentModels(m modelFlags, a agentFlags) agents.Models {
	return agents.Models{
		Documents: strings.TrimSpace(m.LLMModel + " " + m.LLMVersion),
		Tickets:   a.Model,
	}
}

// openStores ouvre chaque store sur la base retenue, puis pose les
// migrations idempotentes et les index. Demande une vraie base : pas de test
// unitaire (les constructeurs ont leurs propres tests d'intégration).
func openStores(f *appFlags, uri string) (appStores, error) {
	var st appStores
	db := f.Mongo
	timeout := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 10*time.Second)
	}

	// Onglet Agents : le prompt en vigueur de chaque agent, modifiable
	// depuis l'interface et relu à chaque appel.
	agentsCtx, cancelAgents := timeout()
	agentStore, err := agents.NewMongoStore(agentsCtx, uri, db.DB, db.Agents)
	if err != nil {
		cancelAgents()
		return st, fmt.Errorf("agents : %w", err)
	}
	st.Agents, err = agents.NewRegistry(agentsCtx, agentStore, agents.Defaults(agentModels(f.Models, f.Agent)))
	cancelAgents()
	if err != nil {
		return st, fmt.Errorf("agents : %w", err)
	}

	// Notes et tâches (jalon 32), dans Atlas comme les documents
	// (décision de l'utilisateur).
	ctx, cancel := timeout()
	st.Notes, err = notes.NewMongoStore(ctx, uri, db.DB, db.Notes, db.Tasks)
	cancel()
	if err != nil {
		return st, fmt.Errorf("notes : %w", err)
	}
	// Projets (ticket « Projets »), stockés comme les notes.
	ctx, cancel = timeout()
	st.Projects, err = projects.NewMongoStore(ctx, uri, db.DB, db.Projects, db.ProjectLinks)
	if err == nil {
		if ierr := st.Projects.EnsureIndexes(ctx); ierr != nil {
			log.Printf("jarvisapp: projets : index : %v", ierr)
		}
	}
	cancel()
	if err != nil {
		return st, fmt.Errorf("projets : %w", err)
	}
	// Marchés suivis (jalon 53), dans Atlas par environnement (décision de
	// l'utilisateur).
	ctx, cancel = timeout()
	st.Trading, err = trading.NewMongoStore(ctx, uri, db.DB, db.Markets)
	cancel()
	if err != nil {
		return st, fmt.Errorf("marchés : %w", err)
	}
	// Emails (jalon 39), copiés dans Atlas (décision de l'utilisateur).
	ctx, cancel = timeout()
	st.Mail, err = mail.NewMongoStore(ctx, uri, db.DB, db.Mail, db.MailFiles)
	cancel()
	if err != nil {
		return st, fmt.Errorf("emails : %w", err)
	}

	// Journal des modifications faites par les humains (jalon 46) :
	// append-only, cloisonné par environnement. Un échec d'écriture ne
	// défait jamais la modification qu'il décrit — il est seulement
	// journalisé.
	ctx, cancel = timeout()
	st.Journal, err = changes.NewMongoJournal(ctx, uri, db.DB, db.Changes)
	cancel()
	if err != nil {
		return st, fmt.Errorf("journal des modifications : %w", err)
	}
	st.Recorder = &changes.Recorder{Journal: st.Journal, Logf: log.Printf}

	// Changeset (jalon 48) : les modifications d'un humain attendent son
	// commit, invisibles des autres. Le travail de fond, lui, écrit
	// toujours directement — il n'a pas de session.
	if db.Changeset != "" {
		ctx, cancel = timeout()
		cs, err := changes.NewMongoChangesetStore(ctx, uri, db.DB, db.Changeset)
		cancel()
		if err != nil {
			return st, fmt.Errorf("changeset : %w", err)
		}
		st.Changeset, st.Stager = cs, &changes.Stager{Store: cs}
		if db.ChangesetAutoCommit {
			log.Printf("jarvisapp: changeset activé, commit automatique (seuls les conflits attendent)")
		} else {
			log.Printf("jarvisapp: changeset activé (les modifications attendent un commit)")
		}
	} else {
		log.Printf("jarvisapp: changeset désactivé (écritures directes)")
	}

	// Le contexte ne sert qu'à la connexion (le driver ne le garde pas).
	ctx, cancel = timeout()
	st.Jobs, err = webapp.NewMongoStore(ctx, uri, db.DB, db.Jobs)
	cancel()
	if err != nil {
		return st, err
	}

	// Ticket "Ajouter commentaire sur document" : chaque document existant
	// reçoit un commentaire vide. Idempotent, donc sans risque à chaque
	// démarrage ; un échec n'empêche pas l'application de servir.
	if n, err := st.Jobs.MigrateComments(context.Background()); err != nil {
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
		"documents":    st.Jobs,
		"notes/tâches": st.Notes,
		"emails":       st.Mail,
	})

	// Dossiers de la bibliothèque : index (unicité d'un nom parmi ses
	// frères, doublons par empreinte) posés à chaque démarrage, idempotents ;
	// un échec se dit sans empêcher de servir.
	st.Folders = webapp.NewMongoFolderStore(st.Jobs.Database(), db.Folders)
	if err := st.Folders.EnsureIndexes(context.Background()); err != nil {
		log.Printf("jarvisapp: index des dossiers : %v", err)
	}
	if err := st.Jobs.EnsureIndexes(context.Background()); err != nil {
		log.Printf("jarvisapp: index des documents : %v", err)
	}
	return st, nil
}

// openTicketStore : les tickets, ouverts après les emails et l'agenda (ordre
// du démarrage d'avant le découpage).
func openTicketStore(f *appFlags, uri string) (*tickets.MongoStore, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := tickets.NewMongoStore(ctx, uri, f.Mongo.DB, f.Mongo.Tickets)
	if err != nil {
		return nil, fmt.Errorf("tickets : %w", err)
	}
	return s, nil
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
