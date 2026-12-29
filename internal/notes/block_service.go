package notes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
)

// Les opérations de l'interface sur les boîtes d'une note.

// editNote charge la note, normalise ses boîtes (BlocksOf : une note
// d'avant les boîtes devient une boîte), applique fn, puis réécrit la note
// avec Body (dérivé des boîtes) et UpdatedAt. wantVersion >= 0 exige que
// la note soit encore à cette version (sinon *Conflict, rien d'écrit) ;
// -1 écrit sur la version qu'elle vient de lire. Seul endroit qui écrit
// les boîtes — Body en dépend, un second chemin le laisserait décrocher.
func (s *Service) editNote(ctx context.Context, noteID string, wantVersion int, fn func(*Note) error) (Note, error) {
	n, err := s.note(ctx, noteID)
	if err != nil {
		return Note{}, err
	}
	if wantVersion >= 0 && n.Version != wantVersion {
		return Note{}, &Conflict{Current: n}
	}
	before := n
	n.Blocks = BlocksOf(n)
	if err := fn(&n); err != nil {
		return Note{}, err
	}
	n.Body, n.UpdatedAt = JoinBlocks(n.Blocks), s.now()
	if err := s.db(ctx).UpdateNote(ctx, n); err != nil {
		if errors.Is(err, ErrConflict) {
			if current, ok, gerr := s.db(ctx).GetNote(ctx, n.ID); gerr == nil && ok {
				return Note{}, &Conflict{Current: current}
			}
		}
		return Note{}, err
	}
	// Le texte d'une note est écrit par un humain : il est journalisé (et
	// mis en attente dans son changeset) comme n'importe quel autre champ.
	// Body est journalisé plutôt que Blocks : c'est le texte, lisible dans
	// l'onglet Activité ; Blocks, lui, voyage dans le changeset (noteFields)
	// parce que c'est lui qui porte vraiment l'état.
	var ops []changes.Op
	for _, c := range []struct {
		field         string
		before, after any
	}{
		{"title", before.Title, n.Title},
		{"body", before.Body, n.Body},
	} {
		if op, ok := setOp(noteOp(n, c.field, changes.Set), c.before, c.after); ok {
			ops = append(ops, op)
		}
	}
	s.Changes.Record(ctx, ops...)
	return n, nil
}

// editBlocks : editNote réduit aux boîtes, sur la version lue.
func (s *Service) editBlocks(ctx context.Context, noteID string, fn func([]Block) ([]Block, error)) (Note, error) {
	return s.editNote(ctx, noteID, -1, func(n *Note) error {
		blocks, err := fn(n.Blocks)
		if err != nil {
			return err
		}
		n.Blocks = blocks
		return nil
	})
}

// SaveNoteText enregistre le titre et le texte d'une note (page Notes) en
// exigeant que rien n'ait changé depuis la version affichée (sinon
// *Conflict portant l'état courant, et aucune tâche créée). Le texte
// remplace celui des boîtes actives, réunies en une seule (SetNoteText) ;
// ses lignes « ^ » deviennent des tâches (syncCaretTasks).
func (s *Service) SaveNoteText(ctx context.Context, id string, version int, title, text string) (Note, error) {
	_, err := s.editNote(ctx, id, version, func(n *Note) error {
		if n.Title = strings.TrimSpace(title); n.Title == "" {
			n.Title = untitled
		}
		blocks, err := SetNoteText(n.Blocks, text, s.now())
		n.Blocks = blocks
		return err
	})
	if err != nil {
		return Note{}, err
	}
	serr := s.syncCaretTasks(ctx, id)
	n, err := s.note(ctx, id)
	if err != nil {
		return Note{}, err
	}
	return n, serr
}

// syncCaretTasks crée une tâche pour chaque ligne « ^ » des boîtes actives
// qui n'en a pas encore (saisie rapide : échéance et priorité lues en fin
// de ligne), liée à la note, et mémorise le lien sur la boîte. Le lien
// d'une ligne disparue est oublié, mais sa tâche n'est jamais supprimée.
// Rien n'est écrit quand rien n'a changé. Une création en échec est
// retentée au prochain enregistrement ; son erreur est rendue après
// l'écriture des liens obtenus.
func (s *Service) syncCaretTasks(ctx context.Context, noteID string) error {
	n, err := s.note(ctx, noteID)
	if err != nil {
		return err
	}
	links := map[string][]CaretTask{} // par identifiant de boîte
	changed := false
	var firstErr error
	for _, b := range BlocksOf(n) {
		if b.Archived {
			continue
		}
		known := map[string]string{}
		for _, ct := range b.CaretTasks {
			if _, dup := known[ct.Line]; !dup {
				known[ct.Line] = ct.TaskID
			}
		}
		var out []CaretTask
		for _, line := range CaretLines(b.Text) {
			if id, ok := known[line]; ok {
				out = append(out, CaretTask{Line: line, TaskID: id})
				continue
			}
			t, err := s.AddTask(ctx, line, noteID, "")
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			out = append(out, CaretTask{Line: line, TaskID: t.ID})
		}
		if !slices.Equal(out, b.CaretTasks) {
			changed = true
		}
		links[b.ID] = out
	}
	if !changed {
		return firstErr
	}
	_, err = s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		for i := range blocks {
			if l, ok := links[blocks[i].ID]; ok {
				blocks[i].CaretTasks = l
			}
		}
		return blocks, nil
	})
	if err != nil {
		return err
	}
	return firstErr
}

// block : la boîte blockID de la note, avec sa position.
func block(blocks []Block, blockID string) (int, error) {
	i := indexOfBlock(blocks, blockID)
	if i < 0 {
		return 0, fmt.Errorf("boîte %s introuvable", blockID)
	}
	return i, nil
}

// AddBlock insère une boîte vide après afterID ("" ou boîte inconnue :
// à la fin).
func (s *Service) AddBlock(ctx context.Context, noteID, afterID string) (Block, error) {
	b, err := newBlock("", s.now())
	if err != nil {
		return Block{}, err
	}
	_, err = s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		at := len(blocks)
		if i := indexOfBlock(blocks, afterID); i >= 0 {
			at = i + 1
		}
		out := make([]Block, 0, len(blocks)+1)
		out = append(out, blocks[:at]...)
		out = append(out, b)
		return append(out, blocks[at:]...), nil
	})
	if err != nil {
		return Block{}, err
	}
	return b, nil
}

// SaveBlock enregistre le texte et les tags d'une boîte. tags : séparés
// par des virgules (doublons et vides retirés).
func (s *Service) SaveBlock(ctx context.Context, noteID, blockID, text, tags string) (Block, error) {
	var saved Block
	_, err := s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		i, err := block(blocks, blockID)
		if err != nil {
			return nil, err
		}
		blocks[i].Text, blocks[i].Tags, blocks[i].UpdatedAt = text, splitTags(tags), s.now()
		saved = blocks[i]
		return blocks, nil
	})
	if err != nil {
		return Block{}, err
	}
	// Les lignes « ^ » deviennent des tâches, quel que soit le chemin
	// d'écriture (l'assistant ajoute à une note par ici).
	return saved, s.syncCaretTasks(ctx, noteID)
}

// MoveBlock échange la boîte avec sa voisine ; aux bornes, ne fait rien.
func (s *Service) MoveBlock(ctx context.Context, noteID, blockID string, up bool) error {
	_, err := s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		i, err := block(blocks, blockID)
		if err != nil {
			return nil, err
		}
		j := i + 1
		if up {
			j = i - 1
		}
		if j >= 0 && j < len(blocks) {
			blocks[i], blocks[j] = blocks[j], blocks[i]
		}
		return blocks, nil
	})
	return err
}

// DeleteBlock supprime une boîte. Une note a toujours une boîte :
// supprimer la dernière en laisse une vide.
func (s *Service) DeleteBlock(ctx context.Context, noteID, blockID string) error {
	empty, err := newBlock("", s.now())
	if err != nil {
		return err
	}
	_, err = s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		i, err := block(blocks, blockID)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks[:i], blocks[i+1:]...)
		if len(blocks) == 0 {
			blocks = []Block{empty}
		}
		return blocks, nil
	})
	return err
}

// BlockToTask crée une tâche depuis une boîte (saisie rapide sur sa
// première ligne, cf. ParseQuickAdd) et la mémorise sur la boîte. La
// boîte est gardée : la note reste la trace.
func (s *Service) BlockToTask(ctx context.Context, noteID, blockID string) (Task, error) {
	n, err := s.note(ctx, noteID)
	if err != nil {
		return Task{}, err
	}
	blocks := BlocksOf(n)
	i, err := block(blocks, blockID)
	if err != nil {
		return Task{}, err
	}
	title := TaskTitleFrom(blocks[i].Text)
	if title == "" {
		return Task{}, fmt.Errorf("boîte vide : rien à transformer en tâche")
	}
	if id := blocks[i].TaskID; id != "" {
		if _, ok, err := s.db(ctx).GetTask(ctx, id); err != nil {
			return Task{}, err
		} else if ok {
			return Task{}, fmt.Errorf("cette boîte a déjà une tâche")
		}
		// Tâche supprimée entre-temps : la boîte peut en refaire une.
	}
	task, err := s.AddTask(ctx, title, noteID, "")
	if err != nil {
		return Task{}, err
	}
	_, err = s.editBlocks(ctx, noteID, func(bs []Block) ([]Block, error) {
		j, err := block(bs, blockID)
		if err != nil {
			return nil, err
		}
		bs[j].TaskID = task.ID
		return bs, nil
	})
	return task, err
}

// ArchiveBlock archive une boîte en la taguant : au moins un tag est
// exigé (ceux donnés remplacent les siens ; sans tag donné, les siens
// suffisent s'il y en a).
func (s *Service) ArchiveBlock(ctx context.Context, noteID, blockID, tags string) (Block, error) {
	var saved Block
	_, err := s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		i, err := block(blocks, blockID)
		if err != nil {
			return nil, err
		}
		if t := splitTags(tags); len(t) > 0 {
			blocks[i].Tags = t
		}
		if len(blocks[i].Tags) == 0 {
			return nil, fmt.Errorf("pour archiver une boîte, donne-lui au moins un tag")
		}
		now := s.now()
		blocks[i].Archived, blocks[i].ArchivedAt, blocks[i].UpdatedAt = true, now, now
		saved = blocks[i]
		return blocks, nil
	})
	return saved, err
}

// UnarchiveBlock remet une boîte archivée en place ; ses tags restent.
func (s *Service) UnarchiveBlock(ctx context.Context, noteID, blockID string) (Block, error) {
	var saved Block
	_, err := s.editBlocks(ctx, noteID, func(blocks []Block) ([]Block, error) {
		i, err := block(blocks, blockID)
		if err != nil {
			return nil, err
		}
		blocks[i].Archived, blocks[i].ArchivedAt, blocks[i].UpdatedAt = false, time.Time{}, s.now()
		saved = blocks[i]
		return blocks, nil
	})
	return saved, err
}
