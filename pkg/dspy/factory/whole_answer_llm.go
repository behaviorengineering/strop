package factory

import (
	"context"
	"errors"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// errEmptyWholeAnswer reports a completion call that returned neither an answer nor an error.
var errEmptyWholeAnswer = errors.New("whole answer: model returned no response")

// WholeAnswerLLM answers stream requests with one non-streamed completion.
// Callers that attach a stream handler still get their chunks: the whole answer
// arrives as one content chunk, then a done chunk.
type WholeAnswerLLM struct {
	core.LLM
}

// NewWholeAnswerLLM wraps an LLM so its stream calls make a single completion call.
func NewWholeAnswerLLM(wrapped core.LLM) *WholeAnswerLLM {
	if wrapped == nil {
		panic("factory.NewWholeAnswerLLM: wrapped LLM is required")
	}
	return &WholeAnswerLLM{LLM: wrapped}
}

// StreamGenerate makes one Generate call and returns its answer as a finished stream.
func (w *WholeAnswerLLM) StreamGenerate(ctx context.Context, prompt string, options ...core.GenerateOption) (*core.StreamResponse, error) {
	response, err := w.LLM.Generate(ctx, prompt, options...)
	if err != nil {
		return nil, err
	}
	return wholeAnswerStream(response)
}

// StreamGenerateWithContent makes one GenerateWithContent call and returns its answer as a finished stream.
func (w *WholeAnswerLLM) StreamGenerateWithContent(ctx context.Context, content []core.ContentBlock, options ...core.GenerateOption) (*core.StreamResponse, error) {
	response, err := w.LLM.GenerateWithContent(ctx, content, options...)
	if err != nil {
		return nil, err
	}
	return wholeAnswerStream(response)
}

// wholeAnswerStream returns a closed stream holding the answer and a done chunk.
func wholeAnswerStream(response *core.LLMResponse) (*core.StreamResponse, error) {
	if response == nil {
		return nil, errEmptyWholeAnswer
	}
	chunks := make(chan core.StreamChunk, 2)
	chunks <- core.StreamChunk{Content: response.Content, Usage: response.Usage}
	chunks <- core.StreamChunk{Done: true}
	close(chunks)
	return &core.StreamResponse{ChunkChannel: chunks, Cancel: func() {}}, nil
}
