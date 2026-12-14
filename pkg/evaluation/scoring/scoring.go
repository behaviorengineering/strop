package scoring

import (
	"context"

	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// ScoreRequest is input for a criterion score generation backend (LLM or JEV).
type ScoreRequest struct {
	GeneratorInput  map[string]any
	GeneratorOutput map[string]any
	Feedback        string
	CriterionIDs    []criteria.CriterionID
	Rubric          map[criteria.CriterionID]string
	ScorePrompt     string
	// Checks are yes or no questions asked in the same request as the scores,
	// so their answers come from the same read of the generator output. A
	// backend that cannot answer them in that request returns an error.
	Checks []Check
	// ModuleOptions are passed to LLM score modules only (XML interceptors, tracing).
	ModuleOptions []core.Option
}

// Check is a yes or no question answered alongside the criterion scores.
type Check struct {
	// Name identifies the answer in ScoreResult.Checks. It must be unique and
	// must not equal a criterion ID.
	Name string
	// Question is what the model answers about the request's inputs.
	Question string
}

// CheckAnswer is the model's answer to one Check.
type CheckAnswer struct {
	Value       bool
	Probability float64
}

// ScoreResult is the normalized output of score generation.
type ScoreResult struct {
	CriterionScores map[string]float64
	DirectivesAck   string
	// Checks holds one answer per ScoreRequest.Checks entry, keyed by name.
	Checks map[string]CheckAnswer
}

// Backend generates per-criterion scores from generator context and feedback.
type Backend interface {
	Generate(ctx context.Context, req ScoreRequest, opts ...core.Option) (ScoreResult, error)
}

// ScoreModuleProvider is implemented by LLM-backed score backends so factory setup can wire LLM/XML.
type ScoreModuleProvider interface {
	Backend
	ScoreModule() core.Module
}
