package factory

import (
	"encoding/json"
	"testing"
)

func TestThinkingRoundTripperAddsReasoningEffort(t *testing.T) {
	capture := &captureRoundTripper{}
	body := forwardedBody(t, capture, thinkingRoundTripper{base: capture}, "https://api.example.com/v1/chat/completions", `{"model":"gemma","messages":[]}`)
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode forwarded request: %v", err)
	}
	if payload["chat_template_kwargs"] != nil {
		t.Fatalf("chat_template_kwargs must be absent, got %#v", payload["chat_template_kwargs"])
	}
	reasoning, ok := payload["reasoning"].(map[string]any)
	if !ok {
		t.Fatalf("reasoning = %#v, want object", payload["reasoning"])
	}
	if effort, _ := reasoning["effort"].(string); effort != "high" {
		t.Fatalf("reasoning.effort = %#v, want high", reasoning["effort"])
	}
}

func TestThinkingRoundTripperLeavesNonChatRequestsUnchanged(t *testing.T) {
	capture := &captureRoundTripper{}
	raw := `{"model":"gemma","input":"hello"}`
	got := forwardedBody(t, capture, thinkingRoundTripper{base: capture}, "https://api.example.com/v1/embeddings", raw)
	if string(got) != raw {
		t.Fatalf("forwarded body = %s, want %s", got, raw)
	}
}
