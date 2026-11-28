package factory

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestExtraBodyRoundTripperMergesMissingKeys(t *testing.T) {
	capture := &captureRoundTripper{}
	extra := map[string]any{
		"service_tier": "flex",
		"provider":     map[string]any{"only": []any{"openai"}},
	}
	req, err := http.NewRequest(
		http.MethodPost,
		"https://openrouter.ai/api/v1/chat/completions",
		strings.NewReader(`{"model":"openai/gpt-6-luna","messages":[]}`),
	)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}

	resp, err := (extraBodyRoundTripper{base: capture, extra: extra}).RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			t.Errorf("close response: %v", cerr)
		}
	}()

	var payload map[string]any
	if err := json.Unmarshal(capture.body, &payload); err != nil {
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
	if got, _ := payload["model"].(string); got != "openai/gpt-6-luna" {
		t.Fatalf("model = %#v", payload["model"])
	}
}

func TestExtraBodyRoundTripperLeavesExistingKeys(t *testing.T) {
	capture := &captureRoundTripper{}
	extra := map[string]any{"service_tier": "flex"}
	req, err := http.NewRequest(
		http.MethodPost,
		"https://openrouter.ai/api/v1/chat/completions",
		strings.NewReader(`{"model":"openai/gpt-6-luna","service_tier":"priority"}`),
	)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}

	resp, err := (extraBodyRoundTripper{base: capture, extra: extra}).RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			t.Errorf("close response: %v", cerr)
		}
	}()

	var payload map[string]any
	if err := json.Unmarshal(capture.body, &payload); err != nil {
		t.Fatalf("decode forwarded request: %v", err)
	}
	if got, _ := payload["service_tier"].(string); got != "priority" {
		t.Fatalf("service_tier = %#v, want priority", payload["service_tier"])
	}
}

func TestExtraBodyRoundTripperLeavesNonChatRequestsUnchanged(t *testing.T) {
	capture := &captureRoundTripper{}
	body := `{"model":"openai/gpt-6-luna","input":"hello"}`
	req, err := http.NewRequest(
		http.MethodPost,
		"https://openrouter.ai/api/v1/embeddings",
		strings.NewReader(body),
	)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}

	resp, err := (extraBodyRoundTripper{
		base:  capture,
		extra: map[string]any{"service_tier": "flex"},
	}).RoundTrip(req)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil {
			t.Errorf("close response: %v", cerr)
		}
	}()

	if string(capture.body) != body {
		t.Fatalf("forwarded body = %s, want %s", capture.body, body)
	}
}
