package workspace

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// commitHash : un commit écrit en hexadécimal, jamais une révision ni une
// option (« main », « --all », « HEAD~1 »).
var commitHash = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// MaxChangedFiles borne la liste rendue par ChangedFiles.
const MaxChangedFiles = 500

// ChangedFiles : les fichiers modifiés sur main depuis le commit from
// (triés, MaxChangedFiles au plus) ; from vide : nil.
func (m Manager) ChangedFiles(ctx context.Context, from string) ([]string, error) {
	if from == "" {
		return nil, nil
	}
	if !commitHash.MatchString(from) {
		return nil, fmt.Errorf("workspace: commit refusé : %q", from)
	}
	out, err := m.git(ctx, m.Repo, "diff", "--name-only", "--end-of-options", from, m.base())
	if err != nil {
		return nil, err
	}
	var files []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	sort.Strings(files)
	if len(files) > MaxChangedFiles {
		files = files[:MaxChangedFiles]
	}
	return files, nil
}
