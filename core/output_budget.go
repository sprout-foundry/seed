package core

// Output budget constants. The token estimate is a heuristic: it runs 25-34%
// low on tool-heavy prompts and high on prose and reasoning, so the reserve
// for its error is capped at a share of the space left.
const (
	// MinOutputTokens is the least a call asks for when the window allows:
	// a reasoning turn needs its thinking, one tool-call batch and prose.
	MinOutputTokens = 16384
	// EstimationErrorPercent inflates the input estimate for the reserve.
	EstimationErrorPercent = 30
	// BiasReservePercent caps that reserve at a share of the space left.
	BiasReservePercent = 40
	// BaseCushionPercent and BaseCushionFloor size a small fixed cushion for
	// output-side slop, separate from the estimation reserve.
	BaseCushionPercent = 5
	BaseCushionFloor   = 2000
	// DefaultMaxRequestOutputTokens holds a call under what providers accept
	// when the model reports no output limit of its own.
	DefaultMaxRequestOutputTokens = 64000
)

// CalculateOutputBudget is the output tokens a call can ask for in a window of
// contextLimit tokens holding inputTokens of estimated input. ok is false when
// the estimate says the input already fills the window; the budget is then the
// remaining space as estimated, and the provider owns the real limit.
func CalculateOutputBudget(contextLimit, inputTokens int) (budget int, ok bool) {
	return CalculateOutputBudgetAnchored(contextLimit, 0, inputTokens)
}

// CalculateOutputBudgetAnchored is CalculateOutputBudget when anchoredInput of
// the input was measured (a provider's prompt count) and only heuristicInput
// was estimated: the error reserve applies to the estimated part alone.
func CalculateOutputBudgetAnchored(contextLimit, anchoredInput, heuristicInput int) (budget int, ok bool) {
	if contextLimit <= 0 {
		contextLimit = 32000
	}
	total := anchoredInput + heuristicInput
	if total >= contextLimit {
		return max(contextLimit-total, 0), false
	}
	remaining := contextLimit - total
	biasReserve := min(heuristicInput*EstimationErrorPercent/100, remaining*BiasReservePercent/100)
	cushion := max(contextLimit*BaseCushionPercent/100, BaseCushionFloor)
	maxOutput := min(remaining-biasReserve-cushion, remaining)
	if maxOutput < MinOutputTokens {
		if contextLimit <= MinOutputTokens {
			return min(MinOutputTokens, remaining), true
		}
		return MinOutputTokens, true
	}
	return maxOutput, true
}
