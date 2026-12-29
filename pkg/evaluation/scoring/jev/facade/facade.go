// Package facade answers System One requests with a chat model.
//
// A System One model takes a state and named questions and returns a
// probability for each answer. Client keeps that contract and puts any chat
// model behind it, so a host can swap a decision model for a stronger chat
// model, or compare the two, without changing the caller:
//
//	client, err := facade.New(llm, facade.Options{})
//	backend, err := jev.NewBackend(client, criterionIDs, jev.Options{})
//
// Handler serves the same thing over HTTP for callers that post to a URL.
//
// The facade adds no judgement of its own. The questions, their criteria and
// any cut-off belong to the caller. A chat model's percentage is a number it
// writes down, not a measured probability, so a cut-off set for one model does
// not carry over to another.
package facade

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
	"github.com/XiaoConstantine/dspy-go/pkg/experimental/decide"
	"github.com/XiaoConstantine/dspy-go/pkg/experimental/typesafe"
)

const defaultAttempts = 2

var (
	// ErrInvalidRequest marks a request the facade refused before calling the model.
	ErrInvalidRequest = errors.New("facade: invalid request")
	// ErrUnusableReply marks a model that never gave a complete, valid set of answers.
	ErrUnusableReply = errors.New("facade: unusable model reply")
)

var _ decide.SystemOneClient = (*Client)(nil)

// Options configures a Client.
type Options struct {
	// Attempts is how many times the model may be asked before a malformed
	// reply becomes an error. Zero means 2. A failed call is not repeated here:
	// the model's own retry policy covers it.
	Attempts int
	// Generate holds model settings, such as temperature, sent with every call.
	Generate []core.GenerateOption
}

// Client implements decide.SystemOneClient with a chat model.
type Client struct {
	model core.PromptModel
	opts  Options
}

// New returns a Client that asks model every question.
func New(model core.PromptModel, opts Options) (*Client, error) {
	if isNil(model) {
		return nil, errors.New("facade: model is required")
	}
	if strings.TrimSpace(model.ModelID()) == "" {
		return nil, errors.New("facade: model has no ID")
	}
	if opts.Attempts < 0 {
		return nil, errors.New("facade: attempts must not be negative")
	}
	if opts.Attempts == 0 {
		opts.Attempts = defaultAttempts
	}
	opts.Generate = append([]core.GenerateOption(nil), opts.Generate...)
	return &Client{model: model, opts: opts}, nil
}

// SystemOne asks the chat model every question in one call. It returns answers
// to all of them or an error, never a partial set. Usage covers every attempt.
func (c *Client) SystemOne(ctx context.Context, request typesafe.SystemOneRequest) (*typesafe.SystemOneResponse, error) {
	if c == nil || c.model == nil {
		return nil, errors.New("facade: client is not configured")
	}
	if ctx == nil {
		return nil, fmt.Errorf("%w: context is required", ErrInvalidRequest)
	}
	modelID := c.model.ModelID()
	if request.Model != "" && request.Model != modelID {
		return nil, fmt.Errorf("%w: model %q was asked for, but %q is behind this facade", ErrInvalidRequest, request.Model, modelID)
	}
	questions, err := parseQuestions(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	prompt, err := buildPrompt(request.State, questions)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}

	var usage typesafe.Usage
	var problem error
	for range c.opts.Attempts {
		ask := prompt
		if problem != nil {
			ask += fmt.Sprintf(retryNote, problem)
		}
		reply, err := c.model.Generate(ctx, ask, c.opts.Generate...)
		if err != nil {
			return nil, fmt.Errorf("facade: %s: %w", modelID, err)
		}
		if reply == nil {
			return nil, fmt.Errorf("facade: %s returned no reply", modelID)
		}
		if reply.Usage != nil {
			usage.InputTokens += int64(reply.Usage.PromptTokens)
			usage.OutputTokens += int64(reply.Usage.CompletionTokens)
		}
		var answers map[string]typesafe.Answer
		answers, problem = parseReply(reply.Content, questions)
		if problem == nil {
			return &typesafe.SystemOneResponse{Model: modelID, Answers: answers, Usage: usage}, nil
		}
	}
	return nil, fmt.Errorf("%w: %s, after %d attempts: %w", ErrUnusableReply, modelID, c.opts.Attempts, problem)
}

// isNil reports a nil interface or an interface holding a nil pointer.
func isNil(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	return v.Kind() == reflect.Pointer && v.IsNil()
}
