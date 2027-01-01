package main

import "testing"

func TestAgentModels(t *testing.T) {
	m := agentModels(modelFlags{LLMModel: "qwen3-8b", LLMVersion: "Q5_K_M"}, agentFlags{Model: "devstral"})
	if m.Documents != "qwen3-8b Q5_K_M" || m.Tickets != "devstral" {
		t.Errorf("%+v", m)
	}
	if m := agentModels(modelFlags{LLMModel: "qwen3-8b"}, agentFlags{}); m.Documents != "qwen3-8b" {
		t.Errorf("sans version : %q", m.Documents)
	}
}
