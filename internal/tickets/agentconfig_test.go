package tickets

import (
	"reflect"
	"testing"
)

// Ticket « Sécu sandbox-claude-project-settings-copie » : les réglages de
// projet de Claude Code, à tout niveau de l'arborescence (Claude Code
// remonte les dossiers parents).
func TestIsAgentConfigPath(t *testing.T) {
	for _, c := range []struct {
		path string
		want bool
	}{
		{".claude/settings.json", true},
		{".claude/settings.local.json", true},
		{".claude/agents/x.md", true},
		{".claude", true},
		{".mcp.json", true},
		{"CLAUDE.local.md", true},
		{"sub/.claude/settings.json", true},
		{"a/b/.mcp.json", true},
		{"a/CLAUDE.local.md", true},
		{"CLAUDE.md", false},
		{"internal/claudecode/cli.go", false},
		{"docs/.claude.md", false},
		{"x.mcp.json", false},
		{"", false},
	} {
		if got := IsAgentConfigPath(c.path); got != c.want {
			t.Errorf("IsAgentConfigPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestAgentConfigPaths(t *testing.T) {
	got := AgentConfigPaths([]string{"a.go", ".claude/settings.json", ".mcp.json", ".claude/settings.json", "CLAUDE.md"})
	if want := []string{".claude/settings.json", ".mcp.json"}; !reflect.DeepEqual(got, want) {
		t.Errorf("AgentConfigPaths = %v, want %v", got, want)
	}
	if got := AgentConfigPaths([]string{"a.go"}); got != nil {
		t.Errorf("AgentConfigPaths(no config) = %v, want nil", got)
	}
}

func TestHeldPaths(t *testing.T) {
	got := HeldPaths([]string{"go.mod", "a.go", ".claude/settings.json", "go.mod"})
	if want := []string{"go.mod", ".claude/settings.json"}; !reflect.DeepEqual(got, want) {
		t.Errorf("HeldPaths = %v, want %v", got, want)
	}
	if got, want := HeldPaths([]string{"a.go", "internal/deploy/.gitattributes"}), []string{"internal/deploy/.gitattributes"}; !reflect.DeepEqual(got, want) {
		t.Errorf("HeldPaths(gitattributes) = %v, want %v", got, want)
	}
	if got := HeldPaths([]string{"a.go"}); got != nil {
		t.Errorf("HeldPaths(ordinary) = %v, want nil", got)
	}
}
