package factory

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	stropdspy "github.com/behaviorengineering/strop/pkg/dspy"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// shiftingIDServer answers like DeepInfra's DeepSeek route: a streamed answer
// changes its chunk ID partway through, and a plain request gets one completion.
func shiftingIDServer(t *testing.T, streamed *atomic.Bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if stream, _ := payload["stream"].(bool); stream {
			streamed.Store(true)
			w.Header().Set("Content-Type", "text/event-stream")
			for _, chunk := range []struct{ id, delta, finish string }{
				{id: "first", delta: ""},
				{id: "middle", delta: "hel"},
				{id: "middle", delta: "lo"},
				{id: "first", finish: "stop"},
			} {
				finish := "null"
				if chunk.finish != "" {
					finish = fmt.Sprintf("%q", chunk.finish)
				}
				fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-test\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":%s}]}\n\n", chunk.id, chunk.delta, finish)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"whole","object":"chat.completion","created":1,"model":"deepseek-test","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
}

func createShiftingIDLLM(t *testing.T, baseURL string, noStream bool) core.LLM {
	t.Helper()
	factory := NewLLMFactory(nil, 30*time.Second)
	llm, err := factory.CreateLLM(context.Background(), stropdspy.ProviderConfig{
		APIKey:    "test-key",
		Model:     "deepseek-test",
		BaseURL:   baseURL,
		APISchema: apiSchemaOpenAI,
		NoStream:  noStream,
	})
	if err != nil {
		t.Fatalf("CreateLLM: %v", err)
	}
	return llm
}

func drainStream(t *testing.T, stream *core.StreamResponse) (string, *core.TokenInfo, bool, error) {
	t.Helper()
	var content strings.Builder
	var usage *core.TokenInfo
	done := false
	for chunk := range stream.ChunkChannel {
		if chunk.Error != nil {
			return content.String(), usage, done, chunk.Error
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		if chunk.Done {
			done = true
			continue
		}
		content.WriteString(chunk.Content)
	}
	return content.String(), usage, done, nil
}

func TestCreateLLM_streamingFailsWhenTheChunkIDChanges(t *testing.T) {
	var streamed atomic.Bool
	srv := shiftingIDServer(t, &streamed)
	defer srv.Close()

	llm := createShiftingIDLLM(t, srv.URL, false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := llm.StreamGenerate(ctx, "say hello")
	if err == nil {
		_, _, _, err = drainStream(t, stream)
	}
	if err == nil {
		t.Fatal("streamed answer with a changing chunk ID was read without error; the client no longer rejects it")
	}
	if !strings.Contains(err.Error(), "ID changed") {
		t.Fatalf("err = %v, want the changing chunk ID refusal", err)
	}
	if !streamed.Load() {
		t.Fatal("server never got a stream request")
	}
}

func TestCreateLLM_noStreamAnswersAStreamRequestWithOneWholeCompletion(t *testing.T) {
	var streamed atomic.Bool
	srv := shiftingIDServer(t, &streamed)
	defer srv.Close()

	llm := createShiftingIDLLM(t, srv.URL, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := llm.StreamGenerate(ctx, "say hello")
	if err != nil {
		t.Fatalf("StreamGenerate: %v", err)
	}
	content, usage, done, err := drainStream(t, stream)
	if err != nil {
		t.Fatalf("stream chunk error: %v", err)
	}
	if streamed.Load() {
		t.Fatal("server got a stream request; NoStream should send one plain completion request")
	}
	if content != "hello" {
		t.Fatalf("content = %q, want hello", content)
	}
	if !done {
		t.Fatal("stream ended without a done chunk")
	}
	if usage == nil || usage.CompletionTokens != 2 {
		t.Fatalf("usage = %+v, want 2 completion tokens", usage)
	}
}

type fixedAnswerLLM struct {
	core.LLM
	response *core.LLMResponse
	err      error
}

func (f *fixedAnswerLLM) Generate(context.Context, string, ...core.GenerateOption) (*core.LLMResponse, error) {
	return f.response, f.err
}

func (f *fixedAnswerLLM) GenerateWithContent(context.Context, []core.ContentBlock, ...core.GenerateOption) (*core.LLMResponse, error) {
	return f.response, f.err
}

func TestWholeAnswerLLM_streamWithContentReturnsTheWholeAnswer(t *testing.T) {
	w := NewWholeAnswerLLM(&fixedAnswerLLM{response: &core.LLMResponse{Content: "a picture of a hand"}})
	stream, err := w.StreamGenerateWithContent(context.Background(), []core.ContentBlock{core.NewTextBlock("describe")})
	if err != nil {
		t.Fatalf("StreamGenerateWithContent: %v", err)
	}
	content, _, done, err := drainStream(t, stream)
	if err != nil || content != "a picture of a hand" || !done {
		t.Fatalf("got content %q, done %v, err %v", content, done, err)
	}
}

func TestWholeAnswerLLM_returnsTheCompletionError(t *testing.T) {
	want := fmt.Errorf("upstream 503")
	w := NewWholeAnswerLLM(&fixedAnswerLLM{err: want})
	if _, err := w.StreamGenerate(context.Background(), "hi"); err != want {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestWholeAnswerLLM_rejectsAMissingResponse(t *testing.T) {
	w := NewWholeAnswerLLM(&fixedAnswerLLM{})
	if _, err := w.StreamGenerate(context.Background(), "hi"); err == nil {
		t.Fatal("nil response with nil error was accepted")
	}
}
