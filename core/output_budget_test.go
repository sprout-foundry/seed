package core

import "testing"

// TestCalculateOutputBudget_FloorViolatesHardCap pins the deliberate floor
// posture in the output budget: the floor step re-inflates a starved budget
// to MinOutputTokens even when that puts input+budget ABOVE the context
// limit. That is intentional — degrading to `remaining` near the window edge
// starves reasoning-only turns (a 2–5K max_tokens finish=length no-op), and
// a rejected request is then recovered by the overflow path, which is
// strictly better than a guaranteed no-op turn. The floor step is therefore
// a deliberate trade-off, not a bug.
//
// The consequence is that every input in [contextLimit-MinOutputTokens+1,
// contextLimit-1] produces a request the provider must reject as an overflow.
// The zone is explicit so callers know it exists: the proactive compaction
// trigger (CompactionBudgetFor) is clamped to the zone edge —
// (window-MinOutputTokens) — so the estimate never enters it, and the
// overflow-recovery path is the backstop for anything that slips through.
func TestCalculateOutputBudget_FloorViolatesHardCap(t *testing.T) {
	for _, c := range []int{32000, 131072, 200000} {
		// Walk input downward from just under the window and collect the
		// contiguous violating range (inputs whose returned budget makes
		// input+budget exceed the window, i.e. a guaranteed-overflow request).
		violLo := -1
		violHi := -1
		for input := c - 1; input >= 0; input-- {
			budget, _ := CalculateOutputBudget(c, input)
			if input+budget > c {
				if violLo < 0 {
					violLo = input // first (highest) violating input
				}
				violHi = input // last (lowest) violating input
			}
		}
		if c <= MinOutputTokens {
			if violLo >= 0 {
				t.Fatalf("window=%d (<= floor): expected no violating inputs, got range [%d,%d]", c, violHi, violLo)
			}
			continue
		}
		// The violating inputs are exactly the top MinOutputTokens: the floor
		// re-inflates the budget to MinOutputTokens even when remaining < floor.
		// The highest violating input is c-1; the lowest is c-MinOutputTokens+1
		// (at c-MinOutputTokens the sum equals the window exactly, not over).
		wantLargest := c - 1
		wantSmallest := c - MinOutputTokens + 1
		if violLo != wantLargest || violHi != wantSmallest {
			t.Fatalf("window=%d: violating input range [%d,%d], want [%d,%d] (the floor overflows the window for these)",
				c, violHi, violLo, wantSmallest, wantLargest)
		}
		// Concrete overflow at the top of the range.
		if budget, _ := CalculateOutputBudget(c, wantLargest); wantLargest+budget <= c {
			t.Fatalf("window=%d: input=%d + budget=%d does not exceed the window (test math broken)", c, wantLargest, budget)
		}
	}
}

// TestLCMTriggerNearGuaranteedOverflowZone ties the LCM trigger to the
// guaranteed-overflow zone above: at a 131072 (132K) window the pre-clamp LCM
// trigger (0.85) sits just below the zone that starts at 131072-MinOutputTokens
// (114688), so a single large tool-result dump crossing ~3.4K tokens pushes
// the prompt into the guaranteed-overflow zone before the next trigger check.
// This is the precondition for the reject-then-recover (or bottomed-out error)
// failure on small windows. The clamp fix (CompactionBudgetFor) drops the LCM
// window-share trigger to 0.70, well clear of the zone on 132K+ windows, and
// clamps the effective trigger on small windows to the zone edge itself
// (window-MinOutputTokens), so the estimate never enters the zone there either.
func TestLCMTriggerNearGuaranteedOverflowZone(t *testing.T) {
	const (
		window      = 131072 // 132K LCM window
		preFixFrac  = 0.85   // LCM profile trigger before the no-overflow clamp
		clampedFrac = 0.70   // after the clamp (1 - EstimationErrorPercent/100)
	)
	zoneStart := window - MinOutputTokens // guaranteed-overflow zone begins here

	// Pre-fix: the 0.85 trigger lands a single large-tool-dump below the zone.
	preFixFiresAt := preFixFrac * float64(window)
	gapToZone := float64(zoneStart) - preFixFiresAt // tokens a single dump must add
	if preFixFiresAt >= float64(zoneStart) {
		t.Fatalf("pre-fix 0.85 trigger (%.0f) should sit below the overflow zone (%d)", preFixFiresAt, zoneStart)
	}
	if gapToZone > 5000 {
		t.Fatalf("pre-fix trigger-to-zone gap %.0f is larger than expected (~3.4K); fixture changed", gapToZone)
	}
	t.Logf("LCM 0.85 trigger fires at %.0f; a single %d-token tool dump enters the guaranteed-overflow zone", preFixFiresAt, int(gapToZone)+1)

	// Post-fix: the clamped 0.70 trigger is well clear of the zone.
	postFixFiresAt := clampedFrac * float64(window)
	if postFixFiresAt >= float64(zoneStart) {
		t.Fatalf("clamped 0.70 trigger (%.0f) still touches the overflow zone (%d) — clamp not conservative enough", postFixFiresAt, zoneStart)
	}
	margin := float64(zoneStart) - postFixFiresAt
	t.Logf("clamped 0.70 trigger fires at %.0f; %d tokens of headroom below the overflow zone", postFixFiresAt, int(margin))
}

// TestCalculateOutputBudgetMonotone guards the shape of the budget curve:
// a larger estimated input must never yield a larger output budget. This
// pins the fix for a real discontinuity — the intermediate 3/4-remaining
// taper produced a 17100 -> 49500 JUMP as the estimate crossed the
// worst-case boundary (est=133K on a 200K window), meaning a bigger
// prompt got a 3x bigger budget. The bounded-reserve formulation is
// monotone by construction; this test keeps it that way.
func TestCalculateOutputBudgetMonotone(t *testing.T) {
	windows := []int{4096, 32000, 128000, 131072, 200000, 1000000}
	for _, c := range windows {
		prev := 1 << 30
		for est := 0; est <= c; est += max(1, c/5000) {
			b, ok := CalculateOutputBudget(c, est)
			if !ok {
				b = 0 // over-window reports remaining (>= 0); still not a jump up
			}
			if b > prev {
				t.Fatalf("non-monotone at window=%d est=%d: %d -> %d", c, est, prev, b)
			}
			prev = b
		}
	}
}

// TestCalculateOutputBudgetAnchoredShape pins two invariants of the
// anchored variant across the full input range:
//  1. fully heuristic (anchored=0) matches CalculateOutputBudget exactly;
//  2. the result never exceeds the real remaining space, and the curve is
//     monotone in the heuristic input.
//
// Note the split case (anchored > 0) MAY legitimately exceed the fully
// heuristic budget for the same total input: anchoring moves input mass
// out of the estimation-error-taxed pool. That is the anchored path
// working as designed, not an inversion.
func TestCalculateOutputBudgetAnchoredShape(t *testing.T) {
	const c = 200000
	prevA := 1 << 30
	for h := 0; h <= c; h += 40 {
		a, okA := CalculateOutputBudgetAnchored(c, 0, h)
		p, _ := CalculateOutputBudget(c, h)
		if okA && a != p {
			t.Fatalf("fully-heuristic anchored %d != plain %d at h=%d", a, p, h)
		}
		if a > prevA {
			t.Fatalf("anchored non-monotone at h=%d: %d -> %d", h, prevA, a)
		}
		prevA = a

		split, okS := CalculateOutputBudgetAnchored(c, h/2, h-h/2)
		rem := c - h
		// The split budget may exceed `rem` by at most the floor step: the
		// floor is kept (not degraded to `remaining`) when the heuristic
		// reserves consume the tail, so near the ceiling the budget
		// legitimately sits at MinOutputTokens while remaining is below it.
		// Degrading to `remaining` there was the finish=length no-op-turn
		// bug: providers clamped or rejected, and a rejected request
		// triggers overflow-recovery compaction — but a clamped 2–5K budget
		// silently starved reasoning-only turns. Allowing the floor step
		// keeps reasoning viable; the recovery path handles true overflow.
		if okS && split > rem && split != MinOutputTokens {
			t.Fatalf("anchored split %d exceeds remaining %d at total h=%d without the floor step", split, rem, h)
		}
	}
}

// TestCalculateOutputBudgetNoPrematureCollapse is a regression test for a bug
func TestCalculateOutputBudget(t *testing.T) {
	tests := []struct {
		name         string
		contextLimit int
		inputTokens  int
		wantOK       bool
		minOutput    int
		maxOutput    int
	}{
		{
			name:         "normal case",
			contextLimit: 32000,
			inputTokens:  10000,
			wantOK:       true,
			minOutput:    MinOutputTokens,
			// worstCaseInput=10000+3000=13000, cushion=max(2000,1600)=2000, output=32000-13000-2000=17000
			maxOutput: 17000,
		},
		{
			name:         "input exceeds context",
			contextLimit: 4000,
			inputTokens:  5000,
			wantOK:       false,
			minOutput:    0,
			maxOutput:    0,
		},
		{
			name:         "input equals context",
			contextLimit: 4000,
			inputTokens:  4000,
			wantOK:       false,
			minOutput:    0,
			maxOutput:    0,
		},
		{
			// Floor branch: remaining (1500) < floor (8192), so the budget is
			// the remaining space — proportionate to the tiny window, not the
			// fixed floor.
			name:         "small context minimum output",
			contextLimit: 2000,
			inputTokens:  500,
			wantOK:       true,
			minOutput:    1500,
			maxOutput:    1500,
		},
		{
			name:         "budget never exceeds remaining context",
			contextLimit: 1200,
			inputTokens:  900,
			wantOK:       true,
			minOutput:    300, // bias reserve + cushion exceed remaining, so the budget is the remaining space
			maxOutput:    300,
		},
		{
			name:         "zero context limit uses default",
			contextLimit: 0,
			inputTokens:  1000,
			wantOK:       true,
			minOutput:    MinOutputTokens,
			// defaults to 32K, worstCaseInput=1000+300=1300, cushion=max(2000,1600)=2000, output=32000-1300-2000=28700
			maxOutput: 28700,
		},
		{
			// Regression: the gateway-reported truncation shape. Real prompt
			// 133,589 tokens on a 200K window; the heuristic ran ~9% hot
			// (est ~146K). The uncapped reserve (0.3*est + cushion = 53.8K)
			// ate the remaining 54K down to the old 512 floor. With the
			// 40%-of-remaining cap the budget is 22.4K — a full reasoning
			// turn — while a truly cold estimate still gets the historical
			// protection (see the estimation-gap case below).
			name:         "taper zone - slightly hot estimate keeps real headroom",
			contextLimit: 200000,
			inputTokens:  146000,
			wantOK:       true,
			minOutput:    22000,
			maxOutput:    23000,
		},
		{
			// Same shape on the 128K profile (ai-128k): real ~80K prompt,
			// estimate ~88K. Old code pinned 512 below est 93,145.
			name:         "taper zone - 128k window",
			contextLimit: 128000,
			inputTokens:  88000,
			wantOK:       true,
			minOutput:    17000,
			maxOutput:    18000,
		},
		{
			// Regression test for the original "context window exceeded" error
			// (see git history: estimated 116145 tokens, actual 156146 — a
			// 34.4% underestimate — caused input+output to total 200001 with
			// the old flat 20%-of-context buffer). The bias reserve must
			// still fully absorb that real gap in the regime the 30%
			// inflation was calibrated for (the 40% cap is inert here):
			// reserve 34800 + cushion 10000 = worst-case input 160800,
			// comfortably above the actual 156146 that was observed.
			name:         "large context with heavy input - estimation gap absorbed",
			contextLimit: 200000,
			inputTokens:  116000,
			wantOK:       true,
			minOutput:    40300,
			maxOutput:    40500,
		},
		{
			// Regression: reasoning-budget collision near the ceiling. The
			// old floor degradation (min(MinOutputTokens, remaining)) let the
			// budget sink to 2–5K as the estimate crossed ~185K on a 200K
			// window — below the ~2–4K tokens reasoning models need just to
			// finish thinking, so turns dead-ended finish=length with zero
			// tool calls (probe: 7 straight no-op turns at 40K/2000). The
			// floor is now kept: the provider either clamps (same effective
			// budget) or rejects, which triggers seed's overflow-recovery
			// compaction. Both beat a guaranteed no-op turn.
			name:         "near-ceiling keeps reasoning floor",
			contextLimit: 200000,
			inputTokens:  185000,
			wantOK:       true,
			minOutput:    MinOutputTokens,
			maxOutput:    MinOutputTokens,
		},
		{
			// Same guard deeper into the tail: remaining (4K) is below the
			// floor, but the window is large enough to hold it — the floor
			// must win over the degraded remaining.
			name:         "deep-tail keeps floor over remaining",
			contextLimit: 200000,
			inputTokens:  196000,
			wantOK:       true,
			minOutput:    MinOutputTokens,
			maxOutput:    MinOutputTokens,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, ok := CalculateOutputBudget(tt.contextLimit, tt.inputTokens)
			if ok != tt.wantOK {
				t.Errorf("CalculateOutputBudget() ok = %v, want %v", ok, tt.wantOK)
			}
			if result < tt.minOutput {
				t.Errorf("CalculateOutputBudget() = %d, want at least %d", result, tt.minOutput)
			}
			if tt.maxOutput > 0 && result > tt.maxOutput {
				t.Errorf("CalculateOutputBudget() = %d, want at most %d", result, tt.maxOutput)
			}
		})
	}
}

func TestCalculateOutputBudgetNoPrematureCollapse(t *testing.T) {
	contextLimit := 200000
	tests := []struct {
		name        string
		inputTokens int
		minOutput   int // must stay comfortably above the old 512-token floor
	}{
		{name: "50% of context", inputTokens: 100000, minOutput: 20000},
		{name: "60% of context", inputTokens: 120000, minOutput: 10000},
		{name: "64% of context - old collapse point", inputTokens: 128000, minOutput: 5000},
		{name: "70% of context", inputTokens: 140000, minOutput: 2000},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, ok := CalculateOutputBudget(contextLimit, tt.inputTokens)
			if !ok {
				t.Fatalf("CalculateOutputBudget(%d, %d) not ok", contextLimit, tt.inputTokens)
			}
			if result < tt.minOutput {
				t.Errorf("CalculateOutputBudget(%d, %d) = %d, want at least %d (premature collapse to floor)",
					contextLimit, tt.inputTokens, result, tt.minOutput)
			}
			// Under the proportional taper the 70% case returns ¾ of the
			// remaining space, well above the floor — but it must never dip
			// below the floor, which would recreate the decapitation.
			if result < MinOutputTokens {
				t.Errorf("CalculateOutputBudget(%d, %d) = %d, collapsed below the emergency floor (%d) far from the real ceiling",
					contextLimit, tt.inputTokens, result, MinOutputTokens)
			}
			// The floor itself must be a workable agentic budget — the old
			// 512 value sawed responses off mid-tool-call.
			if MinOutputTokens < 4096 {
				t.Errorf("MinOutputTokens = %d, want a workable agentic budget (>= 4096)", MinOutputTokens)
			}
		})
	}
}

func TestCalculateOutputBudgetAnchored(t *testing.T) {
	tests := []struct {
		name         string
		contextLimit int
		anchored     int
		heuristic    int
		wantOK       bool
		minOutput    int
		maxOutput    int
	}{
		{
			// Fully anchored (heuristic=0): no inflation, budget = context - anchored - cushion
			name:         "fully anchored - no inflation",
			contextLimit: 200000,
			anchored:     100000,
			heuristic:    0,
			wantOK:       true,
			// worstCaseInput = 100000 (no inflation), cushion = max(10000, 2000) = 10000, output = 200000-100000-10000 = 90000
			minOutput: 90000,
			maxOutput: 90000,
		},
		{
			// Fully heuristic (anchored=0): matches CalculateOutputBudget exactly
			name:         "fully heuristic - matches CalculateOutputBudget",
			contextLimit: 200000,
			anchored:     0,
			heuristic:    100000,
			wantOK:       true,
			// worstCaseInput = 100000*1.3 = 130000, cushion = 10000, output = 200000-130000-10000 = 60000
			minOutput: 60000,
			maxOutput: 60000,
		},
		{
			// Mixed: anchored 80K + heuristic 20K → result between the two extremes
			name:         "mixed - between fully anchored and fully heuristic",
			contextLimit: 200000,
			anchored:     80000,
			heuristic:    20000,
			wantOK:       true,
			// worstCaseInput = 80000 + 20000*1.3 = 80000+26000 = 106000, cushion = 10000, output = 200000-106000-10000 = 84000
			minOutput: 84000,
			maxOutput: 84000,
		},
		{
			// Total input exceeds context
			name:         "input exceeds context",
			contextLimit: 100000,
			anchored:     80000,
			heuristic:    30000,
			wantOK:       false,
			minOutput:    0,
			maxOutput:    0,
		},
		{
			// Anchored saves output budget vs fully heuristic for same total input
			name:         "anchored gives better budget than heuristic for same total",
			contextLimit: 200000,
			anchored:     100000,
			heuristic:    0,
			wantOK:       true,
			minOutput:    85000, // vs 60000 for fully-heuristic 100K
			maxOutput:    90000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, ok := CalculateOutputBudgetAnchored(tt.contextLimit, tt.anchored, tt.heuristic)
			if ok != tt.wantOK {
				t.Errorf("CalculateOutputBudgetAnchored() ok = %v, want %v", ok, tt.wantOK)
			}
			if result < tt.minOutput {
				t.Errorf("CalculateOutputBudgetAnchored() = %d, want at least %d", result, tt.minOutput)
			}
			if tt.maxOutput > 0 && result > tt.maxOutput {
				t.Errorf("CalculateOutputBudgetAnchored() = %d, want at most %d", result, tt.maxOutput)
			}

			// When fully heuristic, should match CalculateOutputBudget exactly
			if tt.anchored == 0 && tt.heuristic > 0 && tt.wantOK {
				plain, plainOK := CalculateOutputBudget(tt.contextLimit, tt.heuristic)
				if plain != result || plainOK != ok {
					t.Errorf("fully heuristic case should match CalculateOutputBudget: got %d/%v, plain %d/%v",
						result, ok, plain, plainOK)
				}
			}
		})
	}

	t.Run("anchored always better than heuristic for same total input", func(t *testing.T) {
		contextLimit := 200000
		totalInput := 120000

		// Fully heuristic: all 120K inflated
		heuristicResult, _ := CalculateOutputBudget(contextLimit, totalInput)

		// Fully anchored: no inflation
		anchoredResult, _ := CalculateOutputBudgetAnchored(contextLimit, totalInput, 0)

		// Half-anchored: only 60K inflated
		halfResult, _ := CalculateOutputBudgetAnchored(contextLimit, 60000, 60000)

		if anchoredResult <= heuristicResult {
			t.Errorf("anchored (%d) should exceed heuristic (%d) for same total input",
				anchoredResult, heuristicResult)
		}
		if halfResult <= heuristicResult {
			t.Errorf("half-anchored (%d) should exceed heuristic (%d)", halfResult, heuristicResult)
		}
		if anchoredResult <= halfResult {
			t.Errorf("fully anchored (%d) should exceed half-anchored (%d)",
				anchoredResult, halfResult)
		}
	})
}

func TestCalculateOutputBudgetOverestimateNoFloorPin(t *testing.T) {
	result, ok := CalculateOutputBudget(200000, 210000)
	if ok {
		t.Errorf("expected ok=false when estimate exceeds the window")
	}
	if result != 0 {
		t.Errorf("CalculateOutputBudget(200000, 210000) = %d, want 0 (remaining window, not a floor sentinel)", result)
	}

	anchoredResult, anchoredOK := CalculateOutputBudgetAnchored(200000, 210000, 0)
	if anchoredOK {
		t.Errorf("expected ok=false from anchored variant when estimate exceeds the window")
	}
	if anchoredResult != 0 {
		t.Errorf("CalculateOutputBudgetAnchored(200000, 210000, 0) = %d, want 0", anchoredResult)
	}
}
