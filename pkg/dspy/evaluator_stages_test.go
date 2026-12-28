package dspy

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/behaviorengineering/strop/pkg/evaluation"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/faults"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

const stagedScorePrompt = "CRITERION ID MAPPING\n- Rule A → \"rule_a\"\n- Rule B → \"rule_b\"\n"

func stagedConfig(stages []EvaluatorStage, judges []faults.Judge, backend scoring.Backend) *ChainedEvaluatorConfig {
	return &ChainedEvaluatorConfig{
		Signature: DefaultChainedEvaluatorSignature(),
		RolePrompts: map[evaluation.EvaluatorKey]ChainedEvaluatorRolePrompts{
			"editor": {FeedbackAnalysisPrompt: "The rules.", ScoreGenerationPrompt: stagedScorePrompt, Stages: stages},
		},
		ScoreBackendFactory: func(evaluation.EvaluatorKey, []criteria.CriterionID, string) (scoring.Backend, error) {
			return backend, nil
		},
		FaultJudgeFactory: func(evaluation.EvaluatorKey, []criteria.CriterionID) ([]faults.Judge, error) { return judges, nil },
	}
}

type dropJudge struct{ quote string }

func (dropJudge) Name() string { return "dropper" }

func (j dropJudge) Judge(_ context.Context, req faults.JudgeRequest) ([]faults.Verdict, error) {
	out := make([]faults.Verdict, len(req.Faults))
	for i, f := range req.Faults {
		out[i].Keep = f.Quote != j.quote
	}
	return out, nil
}

// One stage or four, with names the code has never heard of, take the same path.
func TestStagedEvaluator_anyNumberOfStages(t *testing.T) {
	t.Parallel()
	for _, names := range [][]string{{"zib"}, {"zib", "quorn", "fleb", "wug"}} {
		var stages []EvaluatorStage
		answer := map[string]any{
			FieldDirectivesAck: "ack",
			FieldFaults:        []any{`rule_a | "keep me" | wrong`, `rule_b | "drop me" | fine really`},
		}
		wantFields := []string{FieldDirectivesAck}
		var wantNotes []faults.StageNote
		for _, name := range names {
			stages = append(stages, EvaluatorStage{Name: name, Holds: "What " + name + " found.", Task: "Do the " + name + " work."})
			answer[name] = "secret " + name
			wantFields = append(wantFields, name)
			wantNotes = append(wantNotes, faults.StageNote{Stage: name, Text: "secret " + name})
		}
		backend := &recordingScoreBackend{result: scoring.ScoreResult{
			CriterionScores: map[string]float64{"rule_a": 1, "rule_b": 2}, DirectivesAck: "scored",
		}}
		mods, err := CreateChainedModulesFromConfig(stagedConfig(stages, []faults.Judge{dropJudge{"drop me"}}, backend), DefaultEvaluatorSignatureFormatter())
		require.NoError(t, err)
		mod := mods["editor"].Clone().(*ChainedEvaluatorModule)
		require.True(t, mod.HasStages())

		signature := mod.GetFeedbackAnalysisModule().GetSignature()
		var gotFields []string
		for _, f := range signature.Outputs {
			gotFields = append(gotFields, f.Name)
		}
		assert.Equal(t, append(wantFields, FieldFaults), gotFields)
		assert.Contains(t, signature.Instruction, "Stage 1, zib. Do the zib work.")
		assert.Contains(t, signature.Instruction, "criterion_id is one of: rule_a, rule_b")
		assert.NotContains(t, signature.Instruction, SharedInstructions.ChainedFeedbackAnalysisOutputSplit)

		mod.SetInterceptors([]core.ModuleInterceptor{
			func(context.Context, map[string]any, *core.ModuleInfo, core.ModuleHandler, ...core.Option) (map[string]any, error) {
				return answer, nil
			},
		})
		outs, err := mod.Process(context.Background(), map[string]any{FieldGeneratorOutput: map[string]any{"text": "keep me, drop me"}})
		require.NoError(t, err)

		const checklist = `- [ ] [editor] rule_a: "keep me": wrong`
		assert.Equal(t, checklist, outs[FieldFeedback])
		assert.Equal(t, checklist, backend.lastReq.Feedback, "scoring reads only the faults that stand")
		findings := outs[FieldFindings].(*faults.Findings)
		assert.Equal(t, wantNotes, findings.StageNotes)
		require.Len(t, findings.Dropped, 1)
		assert.Equal(t, "drop me", findings.Dropped[0].Quote)
	}
}

func TestStagedEvaluator_malformedAnswerStopsBeforeScoring(t *testing.T) {
	t.Parallel()
	stages := []EvaluatorStage{{Name: "zib", Holds: "What it found.", Task: "Find."}}
	for name, answer := range map[string]map[string]any{
		"empty stage": {FieldDirectivesAck: "ack", "zib": " ", FieldFaults: []any{"NONE"}},
		"no faults":   {FieldDirectivesAck: "ack", "zib": "x"},
		"bad fault":   {FieldDirectivesAck: "ack", "zib": "x", FieldFaults: []any{"it is all wrong"}},
	} {
		backend := &recordingScoreBackend{}
		mods, err := CreateChainedModulesFromConfig(stagedConfig(stages, nil, backend), nil)
		require.NoError(t, err)
		mod := mods["editor"].(*ChainedEvaluatorModule)
		require.Error(t, mod.ValidateStages(answer), name)
		mod.SetInterceptors([]core.ModuleInterceptor{
			func(context.Context, map[string]any, *core.ModuleInfo, core.ModuleHandler, ...core.Option) (map[string]any, error) {
				return answer, nil
			},
		})
		_, err = mod.Process(context.Background(), map[string]any{})
		require.Error(t, err, name)
		assert.False(t, backend.called, name)
	}
}

func TestStagedEvaluator_rejectsBadDefinitions(t *testing.T) {
	t.Parallel()
	good := EvaluatorStage{Name: "zib", Holds: "What it found.", Task: "Find."}
	for name, tc := range map[string]struct {
		stages []EvaluatorStage
		want   string
	}{
		"twice":         {[]EvaluatorStage{good, good}, "already used"},
		"reserved":      {[]EvaluatorStage{{Name: FieldFeedback, Holds: "x", Task: "x"}}, "already used"},
		"an input":      {[]EvaluatorStage{{Name: FieldGeneratorInput, Holds: "x", Task: "x"}}, "already used"},
		"spaces":        {[]EvaluatorStage{{Name: "Look here", Holds: "x", Task: "x"}}, "snake case"},
		"no task":       {[]EvaluatorStage{{Name: "zib", Holds: "x"}}, "needs both"},
		"read as map":   {[]EvaluatorStage{{Name: "zib", Holds: "A map of people.", Task: "x"}}, "list or a map"},
		"read as list":  {[]EvaluatorStage{{Name: "zib", Holds: "A list of people.", Task: "x"}}, "list or a map"},
		"judge, no stg": {nil, "fault judges need"},
	} {
		_, err := CreateChainedModulesFromConfig(stagedConfig(tc.stages, []faults.Judge{dropJudge{}}, &recordingScoreBackend{}), nil)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}
