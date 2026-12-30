package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultKeep : archives gardées sur le serveur.
const DefaultKeep = 14

// archivePrefix, archiveSuffix : le nom d'une archive,
// jarvis-AAAA-MM-JJ-HHMM.archive.gz — l'ordre alphabétique est l'ordre
// chronologique. Seuls ces fichiers sont jamais supprimés.
const (
	archivePrefix = "jarvis-"
	archiveSuffix = ".archive.gz"
	archiveLayout = "2006-01-02-1504"
	stateFile     = "last.json"
)

// Result : une sauvegarde réussie.
type Result struct {
	Path string    `json:"path"`
	Size int64     `json:"size"`
	At   time.Time `json:"at"`
	// Uploaded : envoyée vers le service cloud.
	Uploaded    bool   `json:"uploaded"`
	UploadError string `json:"upload_error,omitempty"`
}

// Status : l'état des sauvegardes, pour l'Admin et la barre latérale.
type Status struct {
	LastSuccess   *Result   `json:"last_success,omitempty"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitempty"`
	// LastError : l'échec de la dernière tentative (vide si elle a réussi).
	LastError        string    `json:"last_error,omitempty"`
	UploadConfigured bool      `json:"-"`
	Running          bool      `json:"-"`
	NextRun          time.Time `json:"-"`
	Hour             int       `json:"-"`
	Minute           int       `json:"-"`
}

// Service : une sauvegarde chaque jour à Hour:Minute (heure locale du
// serveur), rattrapée au démarrage si le dernier créneau a été manqué.
type Service struct {
	Dir          string
	Keep         int
	Hour, Minute int
	// EveryDays : jours entre deux sauvegardes (0 ou 1 : chaque jour).
	EveryDays int
	Dumper    Dumper
	// Uploader : nil = envoi non configuré (rien ne part).
	Uploader Uploader
	Now      func() time.Time
	// After : la minuterie (nil : time.After) — remplacée dans les tests.
	After func(time.Duration) <-chan time.Time
	Logf  func(format string, args ...any)

	runMu  sync.Mutex // une sauvegarde à la fois
	mu     sync.Mutex
	loaded bool
	state  Status
	active bool
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

// load lit last.json une fois (mu tenu).
func (s *Service) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	b, err := os.ReadFile(filepath.Join(s.Dir, stateFile))
	if err != nil {
		return
	}
	var st Status
	if json.Unmarshal(b, &st) == nil {
		s.state = st
	}
}

// Status : une copie de l'état.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	st := s.state
	if st.LastSuccess != nil {
		c := *st.LastSuccess
		st.LastSuccess = &c
	}
	st.UploadConfigured = s.Uploader != nil
	st.Running = s.active
	st.Hour, st.Minute = s.Hour, s.Minute
	st.NextRun = NextRun(s.now(), s.Hour, s.Minute)
	return st
}

func (s *Service) saveState() error {
	b, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, ".last-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.Dir, stateFile))
}

// RunOnce : une sauvegarde maintenant — archive, élagage, envoi. Un échec
// de l'envoi n'est pas un échec de la sauvegarde (la copie locale existe) :
// il est noté sur le résultat.
func (s *Service) RunOnce(ctx context.Context) (Result, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.mu.Lock()
	s.load()
	s.active = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active = false
		s.mu.Unlock()
	}()

	at := s.now()
	res, err := s.dump(ctx, at)
	s.mu.Lock()
	s.state.LastAttemptAt = at
	if err != nil {
		s.state.LastError = err.Error()
	} else {
		s.state.LastError = ""
		r := res
		s.state.LastSuccess = &r
	}
	saveErr := s.saveState()
	s.mu.Unlock()
	if saveErr != nil {
		s.logf("backup: état des sauvegardes : %v", saveErr)
	}
	return res, err
}

func (s *Service) dump(ctx context.Context, at time.Time) (Result, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return Result{}, fmt.Errorf("backup: dossier %s : %w", s.Dir, err)
	}
	if s.Dumper == nil {
		return Result{}, fmt.Errorf("backup: aucun outil de sauvegarde (mongodump introuvable ?)")
	}
	path := filepath.Join(s.Dir, archivePrefix+at.Format(archiveLayout)+archiveSuffix)
	if err := s.Dumper.Dump(ctx, path); err != nil {
		return Result{}, err
	}
	res := Result{Path: path, At: at}
	if info, err := os.Stat(path); err == nil {
		res.Size = info.Size()
	} else {
		return Result{}, fmt.Errorf("backup: archive absente après la sauvegarde : %w", err)
	}
	s.prune()
	if s.Uploader != nil {
		if err := s.Uploader.Upload(ctx, path); err != nil {
			res.UploadError = err.Error()
			s.logf("backup: %s gardée sur le serveur, envoi en échec : %v", filepath.Base(path), err)
		} else {
			res.Uploaded = true
		}
	}
	s.logf("backup: %s (%d octets)%s", path, res.Size, map[bool]string{true: ", envoyée", false: ""}[res.Uploaded])
	return res, nil
}

// prune garde les Keep archives les plus récentes ; rien d'autre n'est
// touché.
func (s *Service) prune() {
	keep := s.Keep
	if keep <= 0 {
		keep = DefaultKeep
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	var archives []string
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && strings.HasPrefix(n, archivePrefix) && strings.HasSuffix(n, archiveSuffix) {
			archives = append(archives, n)
		}
	}
	sort.Strings(archives)
	for len(archives) > keep {
		if err := os.Remove(filepath.Join(s.Dir, archives[0])); err != nil {
			s.logf("backup: suppression de %s : %v", archives[0], err)
		}
		archives = archives[1:]
	}
}

func (s *Service) after(d time.Duration) <-chan time.Time {
	if s.After != nil {
		return s.After(d)
	}
	return time.After(d)
}

// Run : rattrapage si le dernier créneau a été manqué, puis une sauvegarde
// à chaque créneau, jusqu'à l'annulation de ctx.
func (s *Service) Run(ctx context.Context) {
	for ctx.Err() == nil {
		var last time.Time
		if st := s.Status(); st.LastSuccess != nil {
			last = st.LastSuccess.At
		}
		now := s.now()
		if DueEvery(now, last, s.Hour, s.Minute, s.EveryDays) {
			if _, err := s.RunOnce(ctx); err != nil {
				s.logf("backup: sauvegarde en échec : %v", err)
				if ctx.Err() != nil {
					return
				}
				// Pas de nouvel essai immédiat : au prochain créneau.
			}
			now = s.now()
		}
		select {
		case <-ctx.Done():
			return
		case <-s.after(NextRun(now, s.Hour, s.Minute).Sub(now)):
		}
	}
}
