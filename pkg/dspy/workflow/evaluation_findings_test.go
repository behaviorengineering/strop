package workflow

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	stropdspy "github.com/behaviorengineering/strop/pkg/dspy"
	"github.com/behaviorengineering/strop/pkg/dspy/actor"
	"github.com/behaviorengineering/strop/pkg/evaluation"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/faults"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

type fixedModule struct {
	failingModule
	outs map[string]any
	seen map[string]any
}

func (m *fixedModule) Process(_ context.Context, inputs map[string]any, _ ...core.Option) (map[string]any, error) {
	m.seen = inputs
	return m.outs, nil
}

// The record travels to the caller, and the consolidator never sees it.
func TestEvaluate_findingsAreForTheRecordOnly(t *testing.T) {
	findings := &faults.Findings{
		StageNotes: []faults.StageNote{{Stage: "zib", Text: "secret notes"}},
		Dropped:    []faults.Dropped{{Fault: faults.Fault{Quote: "dropped words"}}},
	}
	style := &fixedModule{outs: map[string]any{
		stropdspy.FieldCriterionScores: map[string]any{string(criteria.CriterionIDInstructionCompliance): 2.0},
		stropdspy.FieldFeedback:        "[✓] All criteria met.",
		stropdspy.FieldDirectivesAck:   "ack",
		stropdspy.FieldFindings:        findings,
	}}
	consolidator := &fixedModule{outs: map[string]any{
		stropdspy.FieldConsolidatedFeedback: "[✓] All criteria met.", stropdspy.FieldDirectivesAck: "ack",
	}}
	wf, err := NewParallelEvaluationWorkflow(WorkflowConfig{
		Evaluators:   map[evaluation.EvaluatorKey]actor.Evaluator{"style": {Key: "style", Label: "Style Evaluator", Module: style}},
		RoleInfo:     distinctRoleInfo(),
		Consolidator: actor.Consolidator{Module: consolidator},
		Logger:       noopWorkflowLogger{},
		FieldNames: FieldNames{
			CriterionScores: stropdspy.FieldCriterionScores, Feedback: stropdspy.FieldFeedback,
			IndividualFeedbacks: stropdspy.FieldIndividualFeedbacks, AgentScores: stropdspy.FieldAgentScores,
			WeightedScore: stropdspy.FieldWeightedScore, ConsolidatedFeedback: stropdspy.FieldConsolidatedFeedback,
		},
		RoleToCriterionIDs: map[evaluation.EvaluatorKey][]criteria.CriterionID{"style": {criteria.CriterionIDInstructionCompliance}},
	})
	require.NoError(t, err)

	got, err := wf.Evaluate(context.Background(), map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, map[string]*faults.Findings{"Style Evaluator": findings}, got.AgentFindings)
	seen := fmt.Sprint(consolidator.seen)
	assert.NotContains(t, seen, "secret notes")
	assert.NotContains(t, seen, "dropped words")

	delete(style.outs, stropdspy.FieldFindings)
	got, err = wf.Evaluate(context.Background(), map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, got.AgentFindings)
}
