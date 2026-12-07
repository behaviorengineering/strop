package dspy

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/behaviorengineering/strop/pkg/evaluation"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

type recordingScoreBackend struct {
	called  bool
	lastReq scoring.ScoreRequest
	result  scoring.ScoreResult
	onCall  func()
}

func (b *recordingScoreBackend) Generate(ctx context.Context, req scoring.ScoreRequest, _ ...core.Option) (scoring.ScoreResult, error) {
	b.called = true
	b.lastReq = req
	if b.onCall != nil {
		b.onCall()
	}
	return b.result, nil
}

func TestChainedEvaluatorModule_injectedScoreBackend_skipsScoreModule(t *testing.T) {
	t.Parallel()
	stub := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"instruction_compliance": 2},
			DirectivesAck:   "stub scoring ack",
		},
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze feedback.",
		scorePrompt,
		"",
		nil,
		stub,
	)
	require.NoError(t, err)
	assert.Nil(t, mod.GetScoreGenerationModule())
	assert.Equal(t, stub, mod.GetScoreBackend())
}

func TestChainedEvaluatorModule_Process_usesInjectedScoreBackend(t *testing.T) {
	stub := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"instruction_compliance": 2},
			DirectivesAck:   "stub scoring ack",
		},
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze feedback.",
		scorePrompt,
		"",
		nil,
		stub,
	)
	require.NoError(t, err)

	mod.SetInterceptors([]core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				return map[string]any{
					FieldFeedback:      "[✓] All criteria met.",
					FieldDirectivesAck: "1. Reviewed checklist.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	})

	outs, err := mod.Process(context.Background(), map[string]interface{}{
		FieldGeneratorInput:  map[string]interface{}{"version": 1},
		FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
	})
	require.NoError(t, err)
	require.True(t, stub.called)
	assert.Equal(t, "[✓] All criteria met.", outs[FieldFeedback])
	assert.Equal(t, 2.0, outs[FieldCriterionScores].(map[string]interface{})["instruction_compliance"])
	assert.Contains(t, outs[FieldDirectivesAck], "stub scoring ack")
	assert.Equal(t, "[✓] All criteria met.", stub.lastReq.Feedback)
	assert.Equal(t, []criteria.CriterionID{criteria.CriterionIDInstructionCompliance}, stub.lastReq.CriterionIDs)
}

func TestChainedEvaluatorModule_Process_feedbackThenScore_order(t *testing.T) {
	var steps []string
	stub := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{
				"instruction_compliance": 1.41,
				"completeness":           1.80,
			},
			DirectivesAck: "jev ack",
		},
		onCall: func() { steps = append(steps, "score") },
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n- Completeness → \"completeness\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze the draft.",
		scorePrompt,
		"",
		nil,
		stub,
	)
	require.NoError(t, err)

	const checklist = "[ ] [Style Editor] instruction_compliance below max"
	mod.SetInterceptors([]core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				steps = append(steps, "feedback")
				return map[string]any{
					FieldFeedback:      checklist,
					FieldDirectivesAck: "1. Reviewed draft.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	})

	outs, err := mod.Process(context.Background(), map[string]interface{}{
		FieldGeneratorInput:  map[string]interface{}{"version": 1},
		FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
	})
	require.NoError(t, err)
	require.True(t, stub.called)
	require.Equal(t, []string{"feedback", "score"}, steps)
	assert.Equal(t, checklist, stub.lastReq.Feedback)
	assert.NotContains(t, stub.lastReq.Feedback, "===")
	assert.Equal(t, 1.41, outs[FieldCriterionScores].(map[string]interface{})["instruction_compliance"])
	assert.Equal(t, checklist, outs[FieldFeedback])
}

func TestChainedEvaluatorModule_Process_feedbackThenScore_ranksDingedParentLeaves(t *testing.T) {
	reg := criteria.DefaultRegistry()
	reg.Register(criteria.CriterionDescription{
		ID:        "leaf_a",
		Name:      "A miss",
		Scoring:   "2 points: this is the hole.\n1 point: mixed.\n0 points: not this hole.",
		MaxPoints: 2,
	})
	reg.Register(criteria.CriterionDescription{
		ID:        "leaf_b",
		Name:      "B miss",
		Scoring:   "2 points: this is the hole.\n1 point: mixed.\n0 points: not this hole.",
		MaxPoints: 2,
	})

	parent := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"instruction_compliance": 1.41},
			DirectivesAck:   "jev ack",
		},
	}
	leaves := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"leaf_a": 1.90, "leaf_b": 0.20},
			DirectivesAck:   "leaf ack",
		},
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze the draft.",
		scorePrompt,
		"",
		nil,
		parent,
	)
	require.NoError(t, err)
	mod.SetParentLeafRank([]criteria.ParentModifiers{{
		Parent: criteria.CriterionIDInstructionCompliance,
		Leaves: []criteria.Modifier{{ID: "leaf_a"}, {ID: "leaf_b"}},
	}}, leaves)

	const checklist = "[ ] instruction_compliance: fix"
	mod.SetInterceptors([]core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				return map[string]any{
					FieldFeedback:      checklist,
					FieldDirectivesAck: "1. Used draft.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	})

	outs, err := mod.Process(context.Background(), map[string]interface{}{
		FieldGeneratorInput:  map[string]interface{}{"version": 1},
		FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
	})
	require.NoError(t, err)
	require.True(t, parent.called)
	require.True(t, leaves.called)
	assert.Equal(t, []criteria.CriterionID{"leaf_a", "leaf_b"}, leaves.lastReq.CriterionIDs)
	feedback := outs[FieldFeedback].(string)
	require.Contains(t, feedback, checklist)
	require.Contains(t, feedback, "LEAF RANK for instruction_compliance")
	require.Contains(t, feedback, "Top leaf is leaf_a")
	idxA := strings.Index(feedback, "leaf_a")
	idxB := strings.Index(feedback, "leaf_b")
	require.Greater(t, idxB, idxA)
}

func TestChainedEvaluatorModule_Process_feedbackThenScore_skipsLeavesAtParentMax(t *testing.T) {
	parent := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"instruction_compliance": 2.0},
			DirectivesAck:   "jev ack",
		},
	}
	leaves := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"leaf_a": 2.0},
			DirectivesAck:   "leaf ack",
		},
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze the draft.",
		scorePrompt,
		"",
		nil,
		parent,
	)
	require.NoError(t, err)
	mod.SetParentLeafRank([]criteria.ParentModifiers{{
		Parent: criteria.CriterionIDInstructionCompliance,
		Leaves: []criteria.Modifier{{ID: "leaf_a"}},
	}}, leaves)

	mod.SetInterceptors([]core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				return map[string]any{
					FieldFeedback:      "[✓] All criteria met.",
					FieldDirectivesAck: "1. Parent at max.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	})

	_, err = mod.Process(context.Background(), map[string]interface{}{
		FieldGeneratorInput:  map[string]interface{}{"version": 1},
		FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
	})
	require.NoError(t, err)
	require.True(t, parent.called)
	require.False(t, leaves.called)
}

func TestChainedEvaluatorModule_Process_feedbackThenScore_emptyFeedbackErrors(t *testing.T) {
	stub := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"instruction_compliance": 2},
			DirectivesAck:   "jev ack",
		},
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze the draft.",
		scorePrompt,
		"",
		nil,
		stub,
	)
	require.NoError(t, err)

	mod.SetInterceptors([]core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				return map[string]any{
					FieldFeedback:      "",
					FieldDirectivesAck: "1. Empty checklist.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	})

	_, err = mod.Process(context.Background(), map[string]interface{}{
		FieldGeneratorInput:  map[string]interface{}{"version": 1},
		FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "feedback field is empty")
	require.False(t, stub.called)
}

func TestChainedEvaluatorModule_Process_feedbackThenScore_emptyLeafScoresError(t *testing.T) {
	criteria.DefaultRegistry().Register(criteria.CriterionDescription{
		ID:        "leaf_a",
		Name:      "A miss",
		Scoring:   "2 points: this is the hole.\n1 point: mixed.\n0 points: not this hole.",
		MaxPoints: 2,
	})
	parent := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"instruction_compliance": 1.41},
			DirectivesAck:   "jev ack",
		},
	}
	leaves := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{},
			DirectivesAck:   "leaf ack",
		},
	}
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	mod, err := CreateChainedEvaluatorModuleWithScoreBackend(
		DefaultChainedEvaluatorSignature(),
		"Test Evaluator",
		"Analyze the draft.",
		scorePrompt,
		"",
		nil,
		parent,
	)
	require.NoError(t, err)
	mod.SetParentLeafRank([]criteria.ParentModifiers{{
		Parent: criteria.CriterionIDInstructionCompliance,
		Leaves: []criteria.Modifier{{ID: "leaf_a"}},
	}}, leaves)

	mod.SetInterceptors([]core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				return map[string]any{
					FieldFeedback:      "[ ] instruction_compliance: fix",
					FieldDirectivesAck: "1. Used draft.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	})

	_, err = mod.Process(context.Background(), map[string]interface{}{
		FieldGeneratorInput:  map[string]interface{}{"version": 1},
		FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "leaf rank after score generation")
	assert.Contains(t, err.Error(), "empty criterion_scores")
	require.True(t, parent.called)
	require.True(t, leaves.called)
}

func TestConsolidatorPromptBuilder_BuildIncludesLeafRank(t *testing.T) {
	t.Parallel()
	got := NewConsolidatorPromptBuilder().WithSuffix("=== SUFFIX ===").Build()
	assert.Contains(t, got, "=== LEAF RANK")
	assert.Contains(t, got, "LEAF RANK for")
	assert.Contains(t, got, "Top leaf")
	assert.Contains(t, got, "Do NOT invent a LEAF RANK")
	assert.Contains(t, got, "=== SUFFIX ===")
}

func TestCreateChainedModulesFromConfig_setsParentLeafRankOnEveryRole(t *testing.T) {
	criteria.DefaultRegistry().Register(criteria.CriterionDescription{
		ID:        "leaf_a",
		Name:      "A miss",
		Scoring:   "2 points: this is the hole.\n1 point: mixed.\n0 points: not this hole.",
		MaxPoints: 2,
	})
	scorePrompt := "CRITERION ID MAPPING\n- Instruction Compliance → \"instruction_compliance\"\n"
	leafBackend := &recordingScoreBackend{
		result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"leaf_a": 1.90},
			DirectivesAck:   "leaf ack",
		},
	}
	parentMods := []criteria.ParentModifiers{{
		Parent: criteria.CriterionIDInstructionCompliance,
		Leaves: []criteria.Modifier{{ID: "leaf_a"}},
	}}
	cfg := &ChainedEvaluatorConfig{
		Signature: DefaultChainedEvaluatorSignature(),
		RolePrompts: map[evaluation.EvaluatorKey]ChainedEvaluatorRolePrompts{
			"evaluator_a": {
				FeedbackAnalysisPrompt: "Analyze.",
				ScoreGenerationPrompt:  scorePrompt,
			},
			"evaluator_b": {
				FeedbackAnalysisPrompt: "Analyze.",
				ScoreGenerationPrompt:  scorePrompt,
			},
		},
		ParentModifiers: parentMods,
		LeafScoreBackendFactory: func() (scoring.Backend, error) {
			return leafBackend, nil
		},
	}
	mods, err := CreateChainedModulesFromConfig(cfg, nil)
	require.NoError(t, err)
	require.Len(t, mods, 2)

	const checklist = "[ ] instruction_compliance: fix"
	intercept := []core.ModuleInterceptor{
		func(ctx context.Context, inputs map[string]any, info *core.ModuleInfo, handler core.ModuleHandler, _ ...core.Option) (map[string]any, error) {
			if info != nil && strings.Contains(info.ModuleName, "Feedback Analysis") {
				return map[string]any{
					FieldFeedback:      checklist,
					FieldDirectivesAck: "1. Reviewed draft.",
				}, nil
			}
			return handler(ctx, inputs)
		},
	}

	for key, mod := range mods {
		chained, ok := mod.(*ChainedEvaluatorModule)
		require.True(t, ok, "role %s", key)
		parent := &recordingScoreBackend{
			result: scoring.ScoreResult{
				CriterionScores: map[string]float64{"instruction_compliance": 1.41},
				DirectivesAck:   "jev ack",
			},
		}
		chained.scoreBackend = parent
		chained.SetInterceptors(intercept)
		outs, err := chained.Process(context.Background(), map[string]interface{}{
			FieldGeneratorInput:  map[string]interface{}{"version": 1},
			FieldGeneratorOutput: map[string]interface{}{"text": "hello"},
		})
		require.NoError(t, err, "role %s", key)
		require.True(t, parent.called, "role %s", key)
		feedback := outs[FieldFeedback].(string)
		require.Contains(t, feedback, checklist, "role %s", key)
		require.Contains(t, feedback, "LEAF RANK for instruction_compliance", "role %s", key)
		require.Contains(t, feedback, "Top leaf is leaf_a", "role %s", key)
	}
	require.True(t, leafBackend.called)
}
