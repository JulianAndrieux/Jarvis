package main

import (
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

func TestWireCommitter(t *testing.T) {
	bases := commitBases{
		Notes: notes.NewFakeStore(), Jobs: webapp.NewFakeStore(), Folders: webapp.NewFakeFolderStore(),
		Projects: projects.NewFakeStore(), Mail: mail.NewFakeStore(),
	}
	srv := &Server{}
	wireCommitter(srv, nil, nil, bases, true)
	if srv.Committer != nil || srv.Changeset != nil || srv.AutoCommit {
		t.Fatal("commit câblé sans changeset")
	}

	cs := changes.NewFakeChangesetStore()
	stager := &changes.Stager{Store: cs}
	wireCommitter(srv, cs, stager, bases, false)
	if srv.Committer == nil || srv.Changeset != cs || srv.AutoCommit || stager.AutoCommit != nil {
		t.Fatal("commit manuel mal câblé")
	}
	ap := srv.Committer.Appliers
	if len(ap) != 5 {
		t.Fatalf("appliers : %d", len(ap))
	}
	if _, ok := ap[0].(notes.Applier); !ok {
		t.Errorf("0 : %T", ap[0])
	}
	if a, ok := ap[1].(webapp.Applier); !ok || a.Folders == nil {
		t.Errorf("1 : %T", ap[1])
	}
	if _, ok := ap[2].(webapp.FolderApplier); !ok {
		t.Errorf("2 : %T", ap[2])
	}
	if _, ok := ap[3].(projects.Applier); !ok {
		t.Errorf("3 : %T", ap[3])
	}
	if _, ok := ap[4].(mail.Applier); !ok {
		t.Errorf("4 : %T", ap[4])
	}

	srv = &Server{}
	wireCommitter(srv, cs, stager, bases, true)
	if !srv.AutoCommit || stager.AutoCommit != srv.Committer {
		t.Error("commit automatique mal câblé")
	}
}
