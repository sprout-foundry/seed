package core

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestCompactionBudgetFor(t *testing.T) {
	const share = 0.70
	cases := []struct {
		name           string
		window         int
		profileTrigger float64
		ceiling        int
		wantTrigger    float64
	}{
		{"a mid window compacts at the window share", 128 * 1024, 0, 0, share},
		{"the ceiling binds on a large window", 1_000_000, 0, 0, float64(DefaultCompactionCeilingTokens) / 1_000_000},
		{"a small window stops at the edge the output floor still fits", 32_000, 0, 0, float64(32_000-MinOutputTokens) / 32_000},
		{"a tiny window skips the floor edge", 8_000, 0, 0, share},
		{"no window keeps the share", 0, 0, 0, share},
		{"a configured ceiling replaces the default", 1_000_000, 0, 80 * 1024, float64(80*1024) / 1_000_000},
		{"a profile trigger above the safe share is clamped", 128 * 1024, 0.85, 0, share},
		{"a profile trigger below it is kept", 128 * 1024, 0.50, 0, 0.50},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := CompactionBudgetFor(c.window, c.profileTrigger, c.ceiling)
			if !near(b.TriggerFraction, c.wantTrigger) {
				t.Fatalf("trigger %v, want %v", b.TriggerFraction, c.wantTrigger)
			}
			if !near(b.SettleMargin, c.wantTrigger*CompactionSettleShare) {
				t.Fatalf("settle margin %v, want %v of the trigger", b.SettleMargin, CompactionSettleShare)
			}
		})
	}
}

func TestCompactionBudgetForContinuation(t *testing.T) {
	large := CompactionBudgetFor(200_000, 0, 0).Continuation
	if large == nil || large.TargetTokens != continuationTargetTokens || large.SummaryTokens != continuationSummaryTokens {
		t.Fatalf("a large window settles near %d with a %d summary, got %+v", continuationTargetTokens, continuationSummaryTokens, large)
	}
	small := CompactionBudgetFor(60_000, 0, 0).Continuation
	if small == nil || small.TargetTokens != 21_000 || small.SummaryTokens != 21_000/4 {
		t.Fatalf("a smaller window settles at half its trigger with a quarter of that for the summary, got %+v", small)
	}
	if tiny := CompactionBudgetFor(12_000, 0, 0).Continuation; tiny != nil {
		t.Fatalf("a trigger under twice the minimum target has no summary call, got %+v", tiny)
	}
}

func TestCompactionTriggerKeepsOutputFloorInWindow(t *testing.T) {
	for _, window := range []int{20_000, 32_000, 64_000, 128 * 1024, 200_000, 1_000_000} {
		b := CompactionBudgetFor(window, 0, 0)
		input := int(float64(window) * b.TriggerFraction)
		if out, _ := CalculateOutputBudget(window, input); input+out > window && window > MinOutputTokens {
			t.Fatalf("window %d: input %d at the trigger plus output %d overflows", window, input, out)
		}
	}
}
