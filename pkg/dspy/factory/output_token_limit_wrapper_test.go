package factory

import (
	"context"
	"testing"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

type recordingLLM struct {
	core.LLM
	maxTokens int
}

func (r *recordingLLM) apply(options []core.GenerateOption) {
	opts := core.NewGenerateOptions()
	for _, option := range options {
		option(opts)
	}
	r.maxTokens = opts.MaxTokens
}

func (r *recordingLLM) Generate(_ context.Context, _ string, options ...core.GenerateOption) (*core.LLMResponse, error) {
	r.apply(options)
	return &core.LLMResponse{Content: "ok"}, nil
}

func (r *recordingLLM) GenerateWithContent(_ context.Context, _ []core.ContentBlock, options ...core.GenerateOption) (*core.LLMResponse, error) {
	r.apply(options)
	return &core.LLMResponse{Content: "ok"}, nil
}

func closedStream() *core.StreamResponse {
	ch := make(chan core.StreamChunk)
	close(ch)
	return &core.StreamResponse{ChunkChannel: ch, Cancel: func() {}}
}

func (r *recordingLLM) StreamGenerate(_ context.Context, _ string, options ...core.GenerateOption) (*core.StreamResponse, error) {
	r.apply(options)
	return closedStream(), nil
}

func (r *recordingLLM) StreamGenerateWithContent(_ context.Context, _ []core.ContentBlock, options ...core.GenerateOption) (*core.StreamResponse, error) {
	r.apply(options)
	return closedStream(), nil
}

func TestOutputTokenLimitWrapper_replacesLibraryDefault(t *testing.T) {
	t.Parallel()
	libraryDefault := core.NewGenerateOptions().MaxTokens
	const configured = 32000

	rec := &recordingLLM{}
	wrapper := NewOutputTokenLimitWrapper(rec, configured, "test-model", nil)
	if _, err := wrapper.Generate(context.Background(), "prompt"); err != nil {
		t.Fatal(err)
	}
	if rec.maxTokens != configured {
		t.Fatalf("max tokens = %d, want configured %d (library default %d)", rec.maxTokens, configured, libraryDefault)
	}

	rec = &recordingLLM{}
	wrapper = NewOutputTokenLimitWrapper(rec, configured, "test-model", nil)
	if _, err := wrapper.GenerateWithContent(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if rec.maxTokens != configured {
		t.Fatalf("GenerateWithContent max tokens = %d, want %d", rec.maxTokens, configured)
	}

	rec = &recordingLLM{}
	wrapper = NewOutputTokenLimitWrapper(rec, configured, "test-model", nil)
	if _, err := wrapper.StreamGenerate(context.Background(), "prompt"); err != nil {
		t.Fatal(err)
	}
	if rec.maxTokens != configured {
		t.Fatalf("StreamGenerate max tokens = %d, want %d", rec.maxTokens, configured)
	}

	rec = &recordingLLM{}
	wrapper = NewOutputTokenLimitWrapper(rec, configured, "test-model", nil)
	if _, err := wrapper.StreamGenerateWithContent(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if rec.maxTokens != configured {
		t.Fatalf("StreamGenerateWithContent max tokens = %d, want %d", rec.maxTokens, configured)
	}
}

func TestOutputTokenLimitWrapper_callerOverrideWins(t *testing.T) {
	t.Parallel()
	rec := &recordingLLM{}
	wrapper := NewOutputTokenLimitWrapper(rec, 32000, "test-model", nil)
	if _, err := wrapper.Generate(context.Background(), "prompt", core.WithMaxTokens(1000)); err != nil {
		t.Fatal(err)
	}
	if rec.maxTokens != 1000 {
		t.Fatalf("max tokens = %d, want caller override 1000", rec.maxTokens)
	}
}

func TestOutputTokenLimitWrapper_zeroConfigLeavesLibraryDefault(t *testing.T) {
	t.Parallel()
	libraryDefault := core.NewGenerateOptions().MaxTokens
	rec := &recordingLLM{}
	wrapper := NewOutputTokenLimitWrapper(rec, 0, "test-model", nil)
	if _, err := wrapper.Generate(context.Background(), "prompt"); err != nil {
		t.Fatal(err)
	}
	if rec.maxTokens != libraryDefault {
		t.Fatalf("max tokens = %d, want library default %d", rec.maxTokens, libraryDefault)
	}
}
