package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// RepeatNoteMinCount is the identical-call count at which the repeat note
// starts appearing in the model-visible result (the 3rd identical call).
const RepeatNoteMinCount = 3

var (
	repeatArgsSpaceRe   = regexp.MustCompile(`[ \t\r\n]+`)
	repeatToolChannelRe = regexp.MustCompile(`<\|channel\|\>\d+$`)
)

// RepeatTool is a tool name without seed's per-channel suffix, so a tool
// reached through different channels counts as one.
func RepeatTool(name string) string {
	return repeatToolChannelRe.ReplaceAllString(name, "")
}

// RepeatArgs is a call's arguments with whitespace runs collapsed, so
// cosmetically different but identical arguments count as one call.
func RepeatArgs(args string) string {
	return strings.TrimSpace(repeatArgsSpaceRe.ReplaceAllString(args, " "))
}

// RepeatNote is the note put before a result once a call has run count times
// in the run with the same arguments: it names the call and the count, says
// when the output is byte-identical to the last, and asks for a change of
// tack.
func RepeatNote(tool, args string, count int, identicalResult bool) string {
	var b strings.Builder
	if strings.TrimSpace(args) != "" {
		snippet := args
		if len(snippet) > 80 {
			snippet = snippet[:77] + "..."
		}
		fmt.Fprintf(&b, "[repeat guard] %s with %s has now run %d times this turn with these arguments.", tool, snippet, count)
	} else {
		fmt.Fprintf(&b, "[repeat guard] %s has now run %d times this turn with these arguments.", tool, count)
	}
	if identicalResult {
		b.WriteString(" The output is byte-identical to the previous identical call.")
	}
	b.WriteString(" Repeating it will not change the outcome — change the command, inspect a different signal, or record the blocker and stop.")
	return b.String()
}

// RepeatNotes wraps a tool executor so a call repeated with the same
// arguments in one run gets RepeatNote before its result from the
// RepeatNoteMinCount-th time on. It only notes: it never refuses a call or
// ends the run. A new RepeatNotes is a fresh count.
type RepeatNotes struct {
	inner ToolExecutor

	mu     sync.Mutex
	counts map[string]int
	last   map[string][32]byte
}

// NewRepeatNotes wraps inner.
func NewRepeatNotes(inner ToolExecutor) *RepeatNotes {
	return &RepeatNotes{inner: inner, counts: map[string]int{}, last: map[string][32]byte{}}
}

// GetTools is the inner executor's tools.
func (r *RepeatNotes) GetTools() []Tool {
	return r.inner.GetTools()
}

// Execute runs the batch on the inner executor and notes repeated calls.
func (r *RepeatNotes) Execute(ctx context.Context, calls []ToolCall) []Message {
	results := r.inner.Execute(ctx, calls)
	byID := make(map[string]*Message, len(results))
	for i := range results {
		if results[i].ToolCallID != "" {
			byID[results[i].ToolCallID] = &results[i]
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range calls {
		msg := byID[call.ID]
		if msg == nil {
			continue
		}
		tool, args := RepeatTool(call.Function.Name), RepeatArgs(call.Function.Arguments)
		key := tool + "\x00" + args
		digest := sha256.Sum256([]byte(msg.Content))
		r.counts[key]++
		prev, seen := r.last[key]
		r.last[key] = digest
		if count := r.counts[key]; count >= RepeatNoteMinCount {
			msg.Content = RepeatNote(tool, args, count, seen && prev == digest) + "\n\n" + msg.Content
		}
	}
	return results
}
