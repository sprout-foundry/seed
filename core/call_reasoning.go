package core

// CallInfo is what a model call is for, as the loop knows it when it sends
// the call.
type CallInfo struct {
	// Iteration is the call's place in the run, from 0.
	Iteration int
	// ResultsFrom names the tools whose results the call reads, in the order
	// they were called; empty when the call answers the person's message.
	ResultsFrom []string
}

// callInfoFor reads what a call is for from the messages it is sent with:
// the tool results at their end, named by the assistant message that called
// them.
func callInfoFor(iteration int, messages []Message) CallInfo {
	info := CallInfo{Iteration: iteration}
	end := len(messages)
	start := end
	for start > 0 && messages[start-1].Role == "tool" {
		start--
	}
	if start == end || start == 0 {
		return info
	}
	names := map[string]string{}
	for _, tc := range messages[start-1].ToolCalls {
		names[tc.ID] = tc.Function.Name
	}
	for _, m := range messages[start:end] {
		if name := names[m.ToolCallID]; name != "" {
			info.ResultsFrom = append(info.ResultsFrom, name)
		}
	}
	return info
}
