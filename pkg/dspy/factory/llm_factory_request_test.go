package factory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/XiaoConstantine/dspy-go/pkg/interceptors"

	stropdspy "github.com/behaviorengineering/strop/pkg/dspy"
)

const chatAnswer = `{"id":"1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

// chatServer answers every chat completion, failing the first failures calls
// with a 503, and records the last request body.
func chatServer(t *testing.T, failures int32) (url string, calls *atomic.Int32, body func() map[string]any) {
	t.Helper()
	calls = &atomic.Int32{}
	var last atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		last.Store(raw)
		if calls.Add(1) <= failures {
			http.Error(w, "the model is overloaded", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, chatAnswer)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", calls, func() map[string]any {
		t.Helper()
		raw, _ := last.Load().([]byte)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode request %q: %v", raw, err)
		}
		return out
	}
}

func generate(t *testing.T, f *LLMFactory, provider stropdspy.ProviderConfig) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	llm, err := f.CreateLLM(ctx, provider)
	if err != nil {
		t.Fatalf("create LLM: %v", err)
	}
	if _, err := llm.Generate(ctx, "say hello"); err != nil {
		t.Fatalf("generate: %v", err)
	}
}

// The settings are checked on the request a server receives. A test of the
// round tripper alone passes while the model sends without it.
func TestCreateLLM_sendsThinkingAndExtraBody(t *testing.T) {
	url, _, body := chatServer(t, 0)
	generate(t, NewLLMFactory(nil, 10*time.Second), stropdspy.ProviderConfig{
		APISchema: apiSchemaOpenAI, APIKey: "k", BaseURL: url, Model: "m", Thinking: true,
		ExtraBody: map[string]any{"service_tier": "flex", "provider": map[string]any{"only": []any{"openai"}}},
	})
	got := body()
	for key, want := range map[string]any{
		"reasoning":    map[string]any{"effort": "high"},
		"service_tier": "flex",
		"provider":     map[string]any{"only": []any{"openai"}},
	} {
		if !reflect.DeepEqual(got[key], want) {
			t.Errorf("%s = %#v, want %#v", key, got[key], want)
		}
	}
}

func TestCreateLLM_leavesThinkingOutWhenItIsOff(t *testing.T) {
	url, _, body := chatServer(t, 0)
	generate(t, NewLLMFactory(nil, 10*time.Second), stropdspy.ProviderConfig{
		APISchema: apiSchemaOpenAI, APIKey: "k", BaseURL: url, Model: "m",
	})
	if got, ok := body()["reasoning"]; ok {
		t.Fatalf("reasoning = %#v, want none", got)
	}
}

func TestCreateLLM_retriesAndInstrumentsTheClientThatSends(t *testing.T) {
	url, calls, _ := chatServer(t, 1)
	f := NewLLMFactory(nil, 10*time.Second)
	f.SetRetryConfig(&interceptors.RetryConfig{MaxAttempts: 2, Delay: time.Millisecond})
	var seen atomic.Int32
	f.SetInstrumentHTTP(func(c *http.Client) {
		base := c.Transport
		c.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen.Add(1)
			return base.RoundTrip(r)
		})
	})
	generate(t, f, stropdspy.ProviderConfig{APISchema: apiSchemaOpenAI, APIKey: "k", BaseURL: url, Model: "m"})
	if calls.Load() != 2 || seen.Load() != 1 {
		t.Fatalf("server calls = %d, instrumented requests = %d, want 2 and 1", calls.Load(), seen.Load())
	}
}

func TestCreateLLM_keepsTheServersMessageWhenRetriesRunOut(t *testing.T) {
	url, calls, _ := chatServer(t, 100)
	f := NewLLMFactory(nil, 10*time.Second)
	f.SetRetryConfig(&interceptors.RetryConfig{MaxAttempts: 2, Delay: time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	llm, err := f.CreateLLM(ctx, stropdspy.ProviderConfig{
		APISchema: apiSchemaOpenAI, APIKey: "k", BaseURL: url, Model: "m",
	})
	if err != nil {
		t.Fatalf("create LLM: %v", err)
	}
	_, err = llm.Generate(ctx, "say hello")
	if err == nil || !strings.Contains(err.Error(), "the model is overloaded") {
		t.Fatalf("error %v, want the server's message", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("server saw %d calls, want 2", n)
	}
}

func TestCreateLLM_refusesSettingsItCannotSend(t *testing.T) {
	for name, p := range map[string]stropdspy.ProviderConfig{
		"thinking":   {Thinking: true},
		"extra body": {ExtraBody: map[string]any{"service_tier": "flex"}},
	} {
		p.APISchema, p.APIKey, p.Model = apiSchemaOpenAI, "k", "m"
		if _, err := NewLLMFactory(nil, time.Second).CreateLLM(context.Background(), p); err == nil {
			t.Errorf("%s without a base_url: want an error", name)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
