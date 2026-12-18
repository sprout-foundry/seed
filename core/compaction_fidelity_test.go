package core

import (
	"context"
	"strings"
	"testing"
)

// firstPassFixture builds a conversation whose first assistant has tool
// calls, so the opening anchor ends at the user brief and a spliced summary
// lands immediately after it.
func firstPassFixture() []Message {
	msgs := []Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "Refactor the auth module."},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Function: ToolCallFunction{Name: "read_file", Arguments: `{"path":"x"}`}}}},
		{Role: "tool", ToolCallID: "c1", Content: "result"},
	}
	for i := 0; i < 20; i++ {
		msgs = append(msgs,
			Message{Role: "user", Content: "u" + strings.Repeat("x", 100)},
			Message{Role: "assistant", Content: "a" + strings.Repeat("y", 100)},
		)
	}
	return msgs
}

func growFixture(msgs []Message, turns int) []Message {
	out := append([]Message{}, msgs...)
	for i := 0; i < turns; i++ {
		out = append(out,
			Message{Role: "user", Content: "u" + strings.Repeat("x", 100)},
			Message{Role: "assistant", Content: "a" + strings.Repeat("y", 100)},
		)
	}
	return out
}

func assertNoConsecutiveAssistants(t *testing.T, msgs []Message) {
	t.Helper()
	for i := 1; i < len(msgs); i++ {
		if msgs[i-1].Role == "assistant" && msgs[i].Role == "assistant" &&
			len(msgs[i-1].ToolCalls) == 0 && len(msgs[i].ToolCalls) == 0 {
			t.Fatalf("consecutive assistant messages at %d/%d", i-1, i)
		}
	}
}

// A summary spliced after the brief must survive the next compaction pass:
// the anchor scan must not treat it as the anchored assistant reply.
func TestCompactWithLLMSummary_SummarySurvivesSecondPass(t *testing.T) {
	msgs := firstPassFixture()
	first := CompactWithLLMSummary(context.Background(), msgs, stubSummarizer("FIRST-SUMMARY"))
	if first.Strategy == "none" {
		t.Fatalf("expected first pass to compact")
	}
	assertNoConsecutiveAssistants(t, first.Messages)

	second := CompactWithLLMSummary(context.Background(), growFixture(first.Messages, 20), stubSummarizer("SECOND-SUMMARY"))
	if second.Strategy == "none" {
		t.Fatalf("expected second pass to compact")
	}
	assertNoConsecutiveAssistants(t, second.Messages)

	found := false
	for _, m := range second.Messages {
		if strings.Contains(m.Content, "FIRST-SUMMARY") {
			found = true
		}
	}
	if !found {
		t.Errorf("FIRST-SUMMARY lost on the second compaction pass")
	}
}

// A plain anchored assistant reply is superseded by the summary rather than
// demoted to a stub ahead of it (which produced two consecutive assistants).
func TestCompactWithLLMSummary_PlainAnchorHasNoConsecutiveAssistants(t *testing.T) {
	msgs := []Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "Refactor the auth module."},
		{Role: "assistant", Content: "I'll start by reading the files."},
	}
	for i := 0; i < 20; i++ {
		msgs = append(msgs,
			Message{Role: "user", Content: "u" + strings.Repeat("x", 100)},
			Message{Role: "assistant", Content: "a" + strings.Repeat("y", 100)},
		)
	}
	res := CompactWithLLMSummary(context.Background(), msgs, stubSummarizer("SUMMARY"))
	if res.Strategy == "none" {
		t.Fatalf("expected compaction to fire")
	}
	assertNoConsecutiveAssistants(t, res.Messages)
	if res.Messages[1].Content != "Refactor the auth module." {
		t.Errorf("brief not preserved verbatim: %q", res.Messages[1].Content)
	}
}

func TestPruneByImportanceKeepsCompactionSummary(t *testing.T) {
	cp := NewConversationPruner(PrunerOptions{Strategy: PruneStrategyImportance})
	msgs := []Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "brief"},
		{Role: "assistant", Content: "ack"},
		{Role: "assistant", Content: "Compacted earlier conversation state:\n- old summary", Meta: map[string]string{MetaKeyCheckpoint: "true"}},
	}
	for i := 0; i < 15; i++ {
		msgs = append(msgs,
			Message{Role: "user", Content: strings.Repeat("L", 12000)},
			Message{Role: "assistant", Content: strings.Repeat("L", 12000)},
		)
	}
	for i := 0; i < 24; i++ {
		msgs = append(msgs, Message{Role: "user", Content: "recent"})
	}

	pruned := cp.pruneByImportance(msgs, "openai", 100000, inflatedEstimateFn)
	found := false
	for _, m := range pruned {
		if strings.HasPrefix(m.Content, "Compacted earlier conversation state:") {
			found = true
		}
	}
	if !found {
		t.Errorf("importance pruning dropped the compaction summary")
	}
}

func TestPruneByImportanceKeepsToolPairsForAllProviders(t *testing.T) {
	msgs := []Message{
		{Role: "system", Content: "system prompt"},
		{Role: "user", Content: "brief"},
		{Role: "assistant", Content: "ack"},
	}
	for i := 0; i < 8; i++ {
		id := "call_" + string(rune('a'+i))
		msgs = append(msgs,
			Message{Role: "assistant", Content: strings.Repeat("L", 12000), ToolCalls: []ToolCall{{ID: id, Function: ToolCallFunction{Name: "read_file", Arguments: `{"path":"x"}`}}}},
			Message{Role: "tool", ToolCallID: id, Content: strings.Repeat("R", 12000)},
		)
	}
	for i := 0; i < 24; i++ {
		msgs = append(msgs, Message{Role: "user", Content: "recent"})
	}

	for _, provider := range []string{"openai", "minimax", "deepseek"} {
		cp := NewConversationPruner(PrunerOptions{Strategy: PruneStrategyImportance})
		pruned := cp.pruneByImportance(msgs, provider, 100000, inflatedEstimateFn)

		keptCalls := make(map[string]bool)
		for _, m := range pruned {
			if m.Role == "assistant" {
				for _, tc := range m.ToolCalls {
					keptCalls[tc.ID] = true
				}
			}
		}
		for _, m := range pruned {
			if m.Role == "tool" && !keptCalls[m.ToolCallID] {
				t.Errorf("%s: orphaned tool result %q kept", provider, m.ToolCallID)
			}
		}
		seenResults := make(map[string]bool)
		for _, m := range pruned {
			if m.Role == "tool" {
				seenResults[m.ToolCallID] = true
			}
		}
		for id := range keptCalls {
			if !seenResults[id] {
				t.Errorf("%s: tool call %q kept without its result", provider, id)
			}
		}
	}
}

func TestCascadePrefersSummarizerOverPruner(t *testing.T) {
	provider := &settleTestProvider{
		info: ProviderInfo{Model: "test", ContextSize: 80000},
		resp: &ChatResponse{
			Choices: []ChatChoice{{Message: Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}},
			Usage:   ChatUsage{PromptTokens: 100, CompletionTokens: 5, TotalTokens: 105},
		},
	}
	var summaryCalls int
	summarizer := func(_ context.Context, _ []Message, _ SummarizerHint) (string, error) {
		summaryCalls++
		return "SUMMARY-OF-DROPPED-SPAN", nil
	}
	a, err := NewAgent(Options{
		Provider:                  provider,
		Executor:                  NoopExecutor,
		Pruner:                    NewConversationPruner(PrunerOptions{Strategy: PruneStrategyAdaptive}),
		LLMSummarizer:             summarizer,
		InitialMessages:           settleMessages(250),
		CompactionTriggerFraction: 0.70,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if summaryCalls == 0 {
		t.Fatal("expected the LLM summarizer to run ahead of the pruner")
	}
	found := false
	for _, m := range provider.lastReqMsgs {
		if strings.Contains(m.Content, "SUMMARY-OF-DROPPED-SPAN") {
			found = true
		}
	}
	if !found {
		t.Error("expected the summary to reach the provider request")
	}
}
