package core

import "testing"

func TestPrepareMessages_MarksTransientMessages(t *testing.T) {
	a, err := NewAgent(Options{
		Provider:     &mockProvider{info: ProviderInfo{ContextSize: 10000}, tokenCount: 100},
		Executor:     &mockExecutor{},
		SystemPrompt: "You are helpful.",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.State().AddMessage(Message{Role: "user", Content: "hi"})
	a.State().AddMessage(Message{Role: "assistant", Content: "hello"})

	ch := newConversationHandler(a)
	nudge := Message{Role: "user", Content: "Please continue.", Meta: map[string]string{"k": "v"}}
	ch.enqueueTransientMessage(nudge)
	messages := ch.prepareMessages()

	last := messages[len(messages)-1]
	if last.Content != "Please continue." || last.Meta[MetaKeyTransient] != "true" || last.Meta["k"] != "v" {
		t.Fatalf("transient message not marked: %+v", last)
	}
	if _, ok := nudge.Meta[MetaKeyTransient]; ok {
		t.Fatal("marking mutated the queued message's Meta map")
	}
	for _, m := range messages[:len(messages)-1] {
		if m.Meta[MetaKeyTransient] != "" {
			t.Fatalf("history message marked transient: %+v", m)
		}
	}
	if !IsTransientUserMessage(Message{Role: "user", Content: "custom nudge", Meta: map[string]string{MetaKeyTransient: "true"}}) {
		t.Fatal("IsTransientUserMessage ignores the transient marker")
	}
}
