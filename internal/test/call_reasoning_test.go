package test

import (
	"context"
	"strings"
	"testing"

	"github.com/sprout-foundry/seed/core"
)

// Each model call carries the effort CallReasoning names from what the call is
// for: the person's message first, then the results of the tools it called.
func TestE2E_CallReasoningPerCall(t *testing.T) {
	h := NewHarnessWithT(t)
	h.Provider().AddToolCallResponse("Looking.",
		core.ToolCall{ID: "c1", Function: core.ToolCallFunction{Name: "search", Arguments: `{}`}},
		core.ToolCall{ID: "c2", Function: core.ToolCallFunction{Name: "read_file", Arguments: `{}`}},
	)
	h.Provider().AddTextResponse("Done.")
	h.Executor().AddToolResult("c1", "found")
	h.Executor().AddToolResult("c2", "contents")

	var seen []core.CallInfo
	agent := h.NewAgentWithOptions(core.Options{CallReasoning: func(c core.CallInfo) string {
		seen = append(seen, c)
		if len(c.ResultsFrom) == 0 {
			return "high"
		}
		return "low"
	}})
	_, err := agent.Run(context.Background(), "Find it")
	h.AssertNoError(err)

	calls := h.Provider().Calls
	if len(calls) != 2 {
		t.Fatalf("want 2 calls, got %d", len(calls))
	}
	if calls[0].Reasoning != "high" || calls[1].Reasoning != "low" {
		t.Fatalf("efforts %q, %q; want high then low", calls[0].Reasoning, calls[1].Reasoning)
	}
	if got := strings.Join(seen[1].ResultsFrom, ","); got != "search,read_file" {
		t.Fatalf("the second call reads %q, want search,read_file", got)
	}
}

// Without CallReasoning no effort is sent.
func TestE2E_CallReasoningUnset(t *testing.T) {
	h := NewHarnessWithT(t)
	h.Provider().AddTextResponse("Hi.")
	_, err := h.NewAgent().Run(context.Background(), "Hello")
	h.AssertNoError(err)
	if r := h.Provider().LastRequest().Reasoning; r != "" {
		t.Fatalf("no effort expected, got %q", r)
	}
}
