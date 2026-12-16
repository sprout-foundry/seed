package core

import (
	"context"
	"strings"
	"testing"
)

// A reply without tool calls that says "tool_calls", or is empty with no
// finish reason, goes through the stall checks before it can end the turn.

func TestNoCallReply_EmptyWithNoFinishReasonIsNudged(t *testing.T) {
	provider := newFRProvider(
		frToolCallOnlyResponse("call_1", "read_file", "{}"),
		frTextResponse("", ""),
		frTextResponse("The booking form saves to bookings.json.", "stop"),
	)
	agent, _ := NewAgent(Options{
		Provider: provider,
		Executor: &mockExecutor{results: []Message{{Role: "tool", Content: "export function save() {}", ToolCallID: "call_1"}}},
	})

	result, err := agent.Run(context.Background(), "where do bookings go")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "bookings.json") {
		t.Errorf("result = %q, want the answer after the nudge", result)
	}
	if provider.idx != 3 {
		t.Errorf("provider calls = %d, want 3 (tool, empty, answer)", provider.idx)
	}
}

func TestNoCallReply_NarrationWithDroppedCallIsNudged(t *testing.T) {
	provider := newFRProvider(
		frToolCallOnlyResponse("call_1", "read_file", "{}"),
		frTextResponse("I have the full picture now. Let me check a few remaining details in `bookings.css` and the client `labels`/`hours` helpers.", "tool_calls"),
		frToolCallOnlyResponse("call_2", "read_file", "{}"),
		frTextResponse("Fixed the hours label in labels.js.", "stop"),
	)
	agent, _ := NewAgent(Options{
		Provider: provider,
		Executor: &mockExecutor{results: []Message{
			{Role: "tool", Content: "body {}", ToolCallID: "call_1"},
			{Role: "tool", Content: "export const hours = []", ToolCallID: "call_2"},
		}},
	})

	result, err := agent.Run(context.Background(), "fix the hours label")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "labels.js") {
		t.Errorf("result = %q, want the answer after the re-emitted call", result)
	}
	if provider.idx != 4 {
		t.Errorf("provider calls = %d, want 4 (tool, narration, tool, answer)", provider.idx)
	}
}
