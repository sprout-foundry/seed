package core

import (
	"context"
	"strings"
	"testing"
)

type echoExecutor struct{ out string }

func (e *echoExecutor) GetTools() []Tool { return nil }

func (e *echoExecutor) Execute(_ context.Context, calls []ToolCall) []Message {
	msgs := make([]Message, len(calls))
	for i, c := range calls {
		msgs[i] = Message{Role: "tool", ToolCallID: c.ID, Content: e.out}
	}
	return msgs
}

func TestRepeatNotes(t *testing.T) {
	inner := &echoExecutor{out: "same"}
	r := NewRepeatNotes(inner)
	call := func(id, args string) string {
		return r.Execute(context.Background(), []ToolCall{{ID: id, Function: ToolCallFunction{Name: "search", Arguments: args}}})[0].Content
	}
	if got := call("1", `{"q":"login"}`); got != "same" {
		t.Fatalf("first call noted: %q", got)
	}
	if got := call("2", `{"q":"login"}`); got != "same" {
		t.Fatalf("second call noted: %q", got)
	}
	third := call("3", "{\"q\":\"login\"}  \n")
	if !strings.HasPrefix(third, "[repeat guard] search with") || !strings.Contains(third, "3 times") || !strings.Contains(third, "byte-identical") || !strings.HasSuffix(third, "\n\nsame") {
		t.Fatalf("third identical call (spacing aside): %q", third)
	}
	if got := call("4", `{"q":"logout"}`); got != "same" {
		t.Fatalf("other arguments are a new call: %q", got)
	}
	inner.out = "changed"
	if got := call("5", `{"q":"login"}`); strings.Contains(got, "byte-identical") || !strings.Contains(got, "4 times") {
		t.Fatalf("a changed result is noted without the identical flag: %q", got)
	}
}
