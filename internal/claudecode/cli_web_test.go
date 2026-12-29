package claudecode

import (
	"slices"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Web autorisé pour une question : exactement WebSearch et WebFetch en plus,
// aucun autre outil intégré.
func TestCLI_Args_ToolServerSessionWithWeb(t *testing.T) {
	args := CLI{}.args(Request{Prompt: "q", SystemPrompt: "c", NoBuiltins: true, MCPConfig: "/tmp/x/mcp.json",
		BuiltinTools: []string{"WebSearch", "WebFetch"},
		Tools:        []string{"mcp__jarvis__*", "WebSearch", "WebFetch"}})
	if i := slices.Index(args, "--tools"); i < 0 || args[i+1] != "WebSearch,WebFetch" {
		t.Errorf("--tools = %q", args)
	}
	if j := slices.Index(args, "--allowedTools"); j < 0 || args[j+1] != "mcp__jarvis__*,WebSearch,WebFetch" {
		t.Errorf("--allowedTools = %q", args)
	}
	for _, other := range []string{"Read", "Write", "Edit", "Bash", "Glob", "Grep", "NotebookEdit", "Task"} {
		for _, a := range args {
			for _, part := range strings.Split(a, ",") {
				if part == other {
					t.Errorf("outil intégré %s offert : %q", other, args)
				}
			}
		}
	}
}

func TestToolSummary_Web(t *testing.T) {
	if got := toolSummary("WebFetch", []byte(`{"url":"https://ex.com/a","prompt":"résume"}`), "/d"); got != "WebFetch https://ex.com/a" {
		t.Errorf("WebFetch = %q", got)
	}
	if got := toolSummary("WebSearch", []byte(`{"query":"taux BCE"}`), "/d"); got != "WebSearch « taux BCE »" {
		t.Errorf("WebSearch = %q", got)
	}
}

func TestParse_WebSearchStep(t *testing.T) {
	in := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"WebSearch","input":{"query":"taux BCE"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"2 %"}]}}
{"type":"result","subtype":"success","result":"ok"}
`
	var steps []tickets.AgentStep
	if _, err := parse(strings.NewReader(in), "/d", func(s tickets.AgentStep) { steps = append(steps, s) }); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Summary != "WebSearch « taux BCE »" || steps[0].Detail != "2 %" {
		t.Errorf("steps = %+v", steps)
	}
}
