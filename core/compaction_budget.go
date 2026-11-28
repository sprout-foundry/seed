package core

// Shares of the window kept free for the response, the thinking and tool I/O
// when the compaction trigger is worked out.
const (
	ReservedForResponseFraction = 0.15
	ReservedForThinkingFraction = 0.10
	ReservedForToolIOFraction   = 0.05
)

// CompactionSettleShare is how far below its trigger a proactive compaction
// settles, as a share of the trigger: each compaction makes the provider
// re-read the conversation, so settling well below means one re-read per long
// stretch of work rather than one every few tool calls.
const CompactionSettleShare = 0.30

// DefaultCompactionCeilingTokens bounds the live conversation however large
// the window is: past it, long-context tool-call reliability degrades on the
// large-window families in use.
const DefaultCompactionCeilingTokens = 300 * 1024

const (
	continuationTargetTokens  = 24_000
	continuationSummaryTokens = 6_000
	// minContinuationTargetTokens is the smallest target worth a summary call.
	minContinuationTargetTokens = 8_000
)

// CompactionBudget is when a conversation compacts and where it settles.
type CompactionBudget struct {
	// TriggerFraction is the share of the window at which it compacts.
	TriggerFraction float64
	// SettleMargin is how far below the trigger it settles, as a share of
	// the window.
	SettleMargin float64
	// Continuation is the summary-by-continuation budget, nil when the
	// trigger leaves too little room for one.
	Continuation *ContinuationCompaction
}

// CompactionBudgetFor is the compaction budget for a window of contextLimit
// tokens. profileTrigger overrides the default window share when above zero;
// ceiling is the live-conversation ceiling in tokens (0 is
// DefaultCompactionCeilingTokens).
//
// The trigger is the lowest of three, as token counts: the window share
// (never above what the estimator's worst-case underestimate and the output
// reservations allow), the edge below which the output floor still fits the
// window, and the ceiling. A context cap is already the window here, so a cap
// below the ceiling binds instead of it.
func CompactionBudgetFor(contextLimit int, profileTrigger float64, ceiling int) CompactionBudget {
	trigger := windowShareTrigger(profileTrigger)
	if contextLimit > 0 {
		if ceiling <= 0 {
			ceiling = DefaultCompactionCeilingTokens
		}
		tokens := float64(contextLimit) * trigger
		if zoneEdge := float64(contextLimit - MinOutputTokens); zoneEdge > 0 && tokens > zoneEdge {
			tokens = zoneEdge
		}
		tokens = min(tokens, float64(ceiling))
		trigger = tokens / float64(contextLimit)
	}
	return CompactionBudget{
		TriggerFraction: trigger,
		SettleMargin:    trigger * CompactionSettleShare,
		Continuation:    continuationCompactionFor(contextLimit, trigger),
	}
}

func windowShareTrigger(profileTrigger float64) float64 {
	reserved := ReservedForResponseFraction + ReservedForThinkingFraction + ReservedForToolIOFraction
	trigger := 1.0 - reserved
	if profileTrigger > 0 {
		trigger = profileTrigger
	}
	underestimate := float64(EstimationErrorPercent) / 100
	return min(trigger, 1.0-max(underestimate, reserved))
}

func continuationCompactionFor(contextLimit int, trigger float64) *ContinuationCompaction {
	target := min(continuationTargetTokens, int(float64(contextLimit)*trigger)/2)
	if target < minContinuationTargetTokens {
		return nil
	}
	return &ContinuationCompaction{
		TargetTokens:  target,
		SummaryTokens: min(continuationSummaryTokens, target/4),
	}
}
