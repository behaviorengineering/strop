package jev

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
	"github.com/XiaoConstantine/dspy-go/pkg/experimental/decide"
	"github.com/XiaoConstantine/dspy-go/pkg/experimental/typesafe"
)

// Options configures a JEV score backend.
type Options struct {
	ScorePrompt string
	Rubric      map[criteria.CriterionID]string
	BaseURL     string
	APIKey      string
	Model       string
	Timeout     time.Duration
	// Retry sets how System One calls retry 429s, 5xx and timeouts. Nil keeps the
	// dspy-go default, which gives up after about 1.5 seconds.
	Retry *typesafe.RetryPolicy
}

// jevBackend scores criteria via decide.Decide and TypeSafe System One.
type jevBackend struct {
	module       *decide.Decide
	client       decide.SystemOneClient
	criterionIDs []criteria.CriterionID
	maxPoints    map[criteria.CriterionID]float64
	levels       map[criteria.CriterionID][]decide.ScoreLevel
	scoreFields  []core.OutputField
	instruction  string
	opts         Options
}

// NewBackend builds a scoring.Backend for the given criterion IDs.
// When client is nil, a typesafe client is built from Options (BaseURL, APIKey, Model, Timeout).
func NewBackend(client decide.SystemOneClient, criterionIDs []criteria.CriterionID, opts Options) (scoring.Backend, error) {
	if len(criterionIDs) == 0 {
		return nil, fmt.Errorf("jev: at least one criterion ID is required")
	}
	seen := make(map[criteria.CriterionID]struct{}, len(criterionIDs))
	for _, id := range criterionIDs {
		if id == "" {
			return nil, fmt.Errorf("jev: empty criterion ID")
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("jev: duplicate criterion ID %q", id)
		}
		seen[id] = struct{}{}
	}

	if client == nil {
		c, err := newTypesafeClient(opts)
		if err != nil {
			return nil, fmt.Errorf("jev: typesafe client: %w", err)
		}
		client = c
	}

	registry := criteria.DefaultRegistry()
	outputFields := make([]core.OutputField, 0, len(criterionIDs))
	maxPoints := make(map[criteria.CriterionID]float64, len(criterionIDs))
	levels := make(map[criteria.CriterionID][]decide.ScoreLevel, len(criterionIDs))
	for _, id := range criterionIDs {
		name := string(id)
		crit, err := registry.Get(id)
		if err != nil {
			crit = criteria.CriterionDescription{ID: id, Name: name, Description: name, MaxPoints: 2}
		}
		if crit.MaxPoints <= 0 {
			crit.MaxPoints = 2
		}
		maxPoints[id] = crit.MaxPoints
		levels[id] = scoreLevelsForCriterion(crit, opts.Rubric[id], opts.ScorePrompt)
		outputFields = append(outputFields, core.OutputField{
			Field: core.NewField(name, core.WithNoPrefix(), core.WithDescription(crit.Name)),
		})
	}

	instruction := strings.TrimSpace(opts.ScorePrompt)
	if instruction == "" {
		instruction = "Score each criterion using the feedback checklist and generator output. Use each criterion's rubric anchors."
	}

	b := &jevBackend{
		client:       client,
		criterionIDs: append([]criteria.CriterionID(nil), criterionIDs...),
		maxPoints:    maxPoints,
		levels:       levels,
		scoreFields:  outputFields,
		instruction:  instruction,
		opts:         opts,
	}
	module, err := b.newModule(nil)
	if err != nil {
		return nil, err
	}
	b.module = module
	return b, nil
}

// newModule builds a decide module that asks every criterion score and one
// yes or no question per check, all in one System One request.
func (b *jevBackend) newModule(checks []scoring.Check) (*decide.Decide, error) {
	outputs := make([]decide.Output, 0, len(b.criterionIDs)+len(checks))
	fields := make([]core.OutputField, 0, len(b.criterionIDs)+len(checks))
	for _, id := range b.criterionIDs {
		outputs = append(outputs, decide.Score(string(id), b.levels[id]...))
	}
	fields = append(fields, b.scoreFields...)
	for _, check := range checks {
		outputs = append(outputs, decide.Noul(check.Name))
		fields = append(fields, core.OutputField{
			Field: core.NewField(check.Name, core.WithNoPrefix(), core.WithDescription(check.Question)),
		})
	}
	signature := core.NewSignature(
		[]core.InputField{
			{Field: core.NewField("generator_input", core.WithNoPrefix(), core.WithDescription("What the generator received"))},
			{Field: core.NewField("generator_output", core.WithNoPrefix(), core.WithDescription("What the generator produced"))},
			{Field: core.NewField("feedback", core.WithNoPrefix(), core.WithDescription("Checklist feedback from feedback analysis"))},
		},
		fields,
	).WithInstruction(b.instruction)

	module, err := decide.New(b.client, signature, outputs...)
	if err != nil {
		return nil, fmt.Errorf("jev: decide module: %w", err)
	}
	return module.WithName("JEV Score Generation"), nil
}

// validateChecks rejects a check with no name or question, a repeated name,
// or a name that collides with a criterion ID.
func (b *jevBackend) validateChecks(checks []scoring.Check) error {
	seen := make(map[string]struct{}, len(b.criterionIDs)+len(checks))
	for _, id := range b.criterionIDs {
		seen[string(id)] = struct{}{}
	}
	for _, check := range checks {
		if strings.TrimSpace(check.Name) == "" {
			return fmt.Errorf("jev: check name is required")
		}
		if strings.TrimSpace(check.Question) == "" {
			return fmt.Errorf("jev: check %q needs a question", check.Name)
		}
		if _, dup := seen[check.Name]; dup {
			return fmt.Errorf("jev: check name %q repeats a criterion or another check", check.Name)
		}
		seen[check.Name] = struct{}{}
	}
	return nil
}

func newTypesafeClient(opts Options) (*typesafe.Client, error) {
	clientOpts := make([]typesafe.ClientOption, 0, 5)
	if opts.Retry != nil {
		clientOpts = append(clientOpts, typesafe.WithRetryPolicy(*opts.Retry))
	}
	if strings.TrimSpace(opts.APIKey) != "" {
		clientOpts = append(clientOpts, typesafe.WithAPIKey(strings.TrimSpace(opts.APIKey)))
	}
	if strings.TrimSpace(opts.BaseURL) != "" {
		clientOpts = append(clientOpts, typesafe.WithBaseURL(strings.TrimSpace(opts.BaseURL)))
	}
	if strings.TrimSpace(opts.Model) != "" {
		clientOpts = append(clientOpts, typesafe.WithDefaultModel(strings.TrimSpace(opts.Model)))
	}
	if opts.Timeout > 0 {
		clientOpts = append(clientOpts, typesafe.WithTimeout(opts.Timeout))
	}
	return typesafe.NewClient(clientOpts...)
}

func (b *jevBackend) Generate(ctx context.Context, req scoring.ScoreRequest, _ ...core.Option) (scoring.ScoreResult, error) {
	if b == nil || b.module == nil {
		return scoring.ScoreResult{}, fmt.Errorf("jev: backend is not configured")
	}
	if strings.TrimSpace(req.Feedback) == "" {
		return scoring.ScoreResult{}, fmt.Errorf("jev: feedback is required")
	}

	inputs := map[string]any{
		"generator_input":  marshalInput(req.GeneratorInput),
		"generator_output": marshalInput(req.GeneratorOutput),
		"feedback":         req.Feedback,
	}

	module := b.module
	if len(req.Checks) > 0 {
		if err := b.validateChecks(req.Checks); err != nil {
			return scoring.ScoreResult{}, err
		}
		m, err := b.newModule(req.Checks)
		if err != nil {
			return scoring.ScoreResult{}, err
		}
		module = m
	}

	result, err := module.ProcessDecision(ctx, inputs)
	if err != nil {
		return scoring.ScoreResult{}, fmt.Errorf("jev: %w", err)
	}

	scores := make(map[string]float64, len(b.criterionIDs))
	var ackParts []string
	for _, id := range b.criterionIDs {
		name := string(id)
		value, ok := result.Outputs[name]
		if !ok {
			return scoring.ScoreResult{}, fmt.Errorf("jev: missing score for criterion %q", name)
		}
		score, ok := asFloat64(value)
		if !ok {
			return scoring.ScoreResult{}, fmt.Errorf("jev: criterion %q score is not numeric", name)
		}
		score = clampScore(score, b.maxPoints[id])
		scores[name] = score
		ackParts = append(ackParts, fmt.Sprintf("%s=%.2f", name, score))
	}

	ack := "JEV score backend (typesafe/decide): " + strings.Join(ackParts, ", ")

	checks, err := checkAnswers(result, req.Checks)
	if err != nil {
		return scoring.ScoreResult{}, err
	}
	return scoring.ScoreResult{
		CriterionScores: scores,
		DirectivesAck:   ack,
		Checks:          checks,
	}, nil
}

func checkAnswers(result *decide.Result, checks []scoring.Check) (map[string]scoring.CheckAnswer, error) {
	if len(checks) == 0 {
		return nil, nil
	}
	out := make(map[string]scoring.CheckAnswer, len(checks))
	for _, check := range checks {
		decision, ok := decide.Get[decide.NoulDecision](result, check.Name)
		if !ok {
			return nil, fmt.Errorf("jev: missing answer for check %q", check.Name)
		}
		out[check.Name] = scoring.CheckAnswer{Value: decision.Value, Probability: decision.Probability}
	}
	return out, nil
}

func marshalInput(value map[string]any) string {
	if len(value) == 0 {
		return ""
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}

func asFloat64(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}
