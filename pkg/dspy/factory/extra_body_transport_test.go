package factory

import (
	"encoding/json"
	"testing"
)

func TestExtraBodyRoundTripperMergesMissingKeys(t *testing.T) {
	capture := &captureRoundTripper{}
	rt := extraBodyRoundTripper{base: capture, extra: map[string]any{
		"service_tier": "flex",
		"provider":     map[string]any{"only": []any{"openai"}},
	}}
	body := forwardedBody(t, capture, rt, "https://openrouter.ai/api/v1/chat/completions", `{"model":"openai/gpt-6-luna","messages":[]}`)
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode forwarded request: %v", err)
	}
	if got, _ := payload["service_tier"].(string); got != "flex" {
		t.Fatalf("service_tier = %#v, want flex", payload["service_tier"])
	}
	provider, ok := payload["provider"].(map[string]any)
	if !ok {
		t.Fatalf("provider = %#v, want object", payload["provider"])
	}
	only, ok := provider["only"].([]any)
	if !ok || len(only) != 1 || only[0] != "openai" {
		t.Fatalf("provider.only = %#v, want [openai]", provider["only"])
	}
}

func TestExtraBodyRoundTripperLeavesExistingKeys(t *testing.T) {
	capture := &captureRoundTripper{}
	rt := extraBodyRoundTripper{base: capture, extra: map[string]any{"service_tier": "flex"}}
	body := forwardedBody(t, capture, rt, "https://openrouter.ai/api/v1/chat/completions", `{"model":"openai/gpt-6-luna","service_tier":"priority"}`)
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode forwarded request: %v", err)
	}
	if got, _ := payload["service_tier"].(string); got != "priority" {
		t.Fatalf("service_tier = %#v, want priority", payload["service_tier"])
	}
}

func TestExtraBodyRoundTripperLeavesNonChatRequestsUnchanged(t *testing.T) {
	capture := &captureRoundTripper{}
	raw := `{"model":"openai/gpt-6-luna","input":"hello"}`
	rt := extraBodyRoundTripper{base: capture, extra: map[string]any{"service_tier": "flex"}}
	got := forwardedBody(t, capture, rt, "https://openrouter.ai/api/v1/embeddings", raw)
	if string(got) != raw {
		t.Fatalf("forwarded body = %s, want %s", got, raw)
	}
}
