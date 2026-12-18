package core

import (
	"fmt"
	"strings"
	"testing"
)

// summaryDropMessages builds a history with one fresh checkpoint summary ahead
// of four large raw turns and a short verbatim tail. The summary is the only
// checkpoint: Phase 1 can drop it, but dropping it alone never settles the
// pass because the old turns dominate the estimate.
func summaryDropMessages() []Message {
	msgs := []Message{
		{Role: "system", Content: "system prompt"},
		{
			Role:    "assistant",
			Content: "Compacted earlier conversation state:\n- Summarized 12 earlier messages.",
			Meta:    map[string]string{MetaKeyCheckpoint: "true"},
		},
	}
	pad := strings.Repeat("x", 4800) // ~1200 tokens per message
	for i := 0; i < 4; i++ {
		msgs = append(msgs,
			Message{Role: "user", Content: fmt.Sprintf("Q%d %s", i, pad)},
			Message{Role: "assistant", Content: fmt.Sprintf("A%d %s", i, pad)},
		)
	}
	for i := 0; i < 12; i++ {
		msgs = append(msgs, Message{Role: "user", Content: "tail question"})
		msgs = append(msgs, Message{Role: "assistant", Content: "tail answer"})
	}
	msgs = append(msgs, Message{Role: "user", Content: "final " + pad})
	return msgs
}

func hasSummary(msgs []Message) bool {
	for _, m := range msgs {
		if isCompactionSummaryMessage(m) {
			return true
		}
	}
	return false
}

func compactToTarget(msgs []Message, target int) CompactionResult {
	return CompactWith(CompactInputs{
		Messages:     msgs,
		TokenLimit:   1_000_000,
		TargetTokens: target,
	})
}

// A summary that cannot settle the pass must survive: dropping raw turns alone
// reaches the target, so the pipeline keeps the recap and reports tool_trim.
func TestCompactWith_KeepsSummaryWhenTurnDropSettles(t *testing.T) {
	msgs := summaryDropMessages()
	target := roughTokens(msgs) - 5000

	result := compactToTarget(msgs, target)

	if result.Strategy != "tool_trim" {
		t.Errorf("expected strategy 'tool_trim', got %q", result.Strategy)
	}
	if !hasSummary(result.Messages) {
		t.Error("expected the checkpoint summary to survive a turn-drop pass")
	}
	if got := roughTokens(result.Messages); got > target {
		t.Errorf("expected estimate %d at or below target %d", got, target)
	}
}

// When dropping the summary alone settles the pass, Phase 1 still wins and the
// strategy stays checkpoint_drop.
func TestCompactWith_SummaryDropSettles(t *testing.T) {
	msgs := summaryDropMessages()
	// The summary is the only droppable thing whose removal reaches the target.
	target := roughTokens(msgs) - 20

	result := compactToTarget(msgs, target)

	if result.Strategy != "checkpoint_drop" {
		t.Errorf("expected strategy 'checkpoint_drop', got %q", result.Strategy)
	}
	if hasSummary(result.Messages) {
		t.Error("expected the checkpoint summary to be dropped")
	}
}

// When dropping turns alone does not settle, the cascade then drops the
// summary on top of the turn-dropped slice (still ahead of emergency
// truncation).
func TestCompactWith_FullCascadeDropsSummaryAfterTurns(t *testing.T) {
	msgs := summaryDropMessages()
	// Below what dropping turns alone reaches: only dropping the summary on
	// top of the turn-dropped slice settles.
	turnDropped := dropOldestTurns(msgs, 0, nil, 0)
	target := roughTokens(turnDropped) - 20

	result := compactToTarget(msgs, target)

	if result.Strategy != "checkpoint_drop" {
		t.Errorf("expected strategy 'checkpoint_drop', got %q", result.Strategy)
	}
	if hasSummary(result.Messages) {
		t.Error("expected the checkpoint summary to be dropped in the full cascade")
	}
	if got := roughTokens(result.Messages); got > target {
		t.Errorf("expected estimate %d at or below target %d", got, target)
	}
}

// The cascade labels checkpoint_drop only when a summary was actually
// removable: a history without summaries keeps the historical label.
func TestCompactWith_NoSummariesKeepsSinglePhaseLabel(t *testing.T) {
	msgs := summaryDropMessages()[2:]

	result := compactToTarget(msgs, roughTokens(msgs)-5000)

	if result.Strategy != "tool_trim" {
		t.Errorf("expected strategy 'tool_trim', got %q", result.Strategy)
	}
	if strings.Contains(result.Strategy, "checkpoint_drop") {
		t.Errorf("expected no checkpoint_drop label without summaries, got %q", result.Strategy)
	}
}
