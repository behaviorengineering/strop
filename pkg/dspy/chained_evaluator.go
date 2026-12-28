package dspy

import (
	"context"
	"fmt"
	"strings"

	dspymodules "github.com/behaviorengineering/strop/pkg/dspy/modules"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/faults"
	"github.com/behaviorengineering/strop/pkg/evaluation/scoring"
	"github.com/behaviorengineering/strop/pkg/streaming"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// EvaluatorSignatureFormatter applies pipeline-specific formatting to an evaluator signature
// (e.g. LLM instructions, evaluator output format). Pass nil to skip formatting.
type EvaluatorSignatureFormatter func(core.Signature) core.Signature

// DefaultEvaluatorSignatureFormatter returns the shared formatter used by all pipelines
// (evaluator output formatting + LLM writing). XML formatting is always applied in Create* functions, not here.
func DefaultEvaluatorSignatureFormatter() EvaluatorSignatureFormatter {
	return func(s core.Signature) core.Signature {
		return WithLLMInstructions(WithEvaluatorOutputFormatting(s))
	}
}

// DefaultChainedEvaluatorSignature returns the standard signature for chained evaluators (feedback analysis → score generation).
// Inputs: generator_input, generator_output. Outputs: criterion_scores, feedback, directives_ack.
// All evaluators use this chained flow; then consolidation merges feedback from multiple evaluators. No simple one-step evaluators.
func DefaultChainedEvaluatorSignature() core.Signature {
	evalField := func(name, desc string) core.Field {
		return core.NewField(name, core.WithNoPrefix(), core.WithDescription(desc))
	}
	return core.NewSignature(
		[]core.InputField{
			{Field: evalField(FieldGeneratorInput, "What the generator received (context, previous_feedback, version, etc.)")},
			{Field: evalField(FieldGeneratorOutput, "What the generator produced")},
		},
		[]core.OutputField{
			{Field: evalField(FieldCriterionScores, "Map of criterion ID to score (0-10). Use key output_quality for the overall score.")},
			{Field: evalField(FieldFeedback, "Checklist-based instructional feedback for refinement")},
			{Field: evalField(FieldDirectivesAck, "Structured attention from DirectivesCoT (brief evaluation steps)")},
		},
	)
}

// ConsolidatorPromptBase is the full shared prompt for any evaluation-chain consolidator.
// It covers: role, group-by-topic, [BYPASS] exclusion, tag preservation, nested checklist format,
// analysis process, and output. Pipelines append only domain-specific CONSOLIDATE/IGNORE content
// and optional domain-specific examples.
const ConsolidatorPromptBase = `You are a Feedback Consolidator. Your job is to GROUP and ORGANIZE evaluator feedbacks into a unified checklist.

CRITICAL: GROUP evaluator feedbacks by topic - DO NOT synthesize, DO NOT add your own suggestions, just organize what evaluators said.

=== ITEMS TO EXCLUDE FROM GENERATOR (e.g. [BYPASS]) ===
- Evaluators may tag items (e.g. [BYPASS]) when feedback would contradict an explicit user choice or is for user awareness only. Those items must not reach the generator.
- You MUST EXCLUDE all such tagged items from consolidated_feedback. Do not list them in the checklist that goes to the generator. Only include items that are NOT tagged for exclusion.

=== LEAF RANK (dings below max; mandatory when present) ===
- Some evaluators append a LEAF RANK block after their [✓]/[ ] checklist. That block is judge evidence for a dinged parent criterion, not generic coaching. It is NOT [BYPASS] unless an evaluator tagged it [BYPASS].
- When individual_feedbacks contains a line starting with "LEAF RANK for <parent_id>", read the ranked leaves and the line "Top leaf is <leaf_id>."
- The top leaf is the hole for that parent. The consolidated [ ] item for that parent MUST name that leaf miss. Do NOT substitute a different miss (for example do not invent a grab-bag coaching item when Top leaf names a specific leaf).
- If multiple evaluators include LEAF RANK for the same parent, group under one topic; keep each evaluator's top-leaf claim as a tagged sub-item when they disagree.
- Do NOT invent a LEAF RANK block when none appears in individual_feedbacks.
- Do NOT drop LEAF RANK as technical formatting; it carries which sub-miss to fix.

=== TRACKING EVALUATOR SOURCES (MANDATORY) ===
- **Evaluators already tag their own items** - each evaluator tags their feedback items with their own name (e.g. [EvaluatorName1], [EvaluatorName2])
- **Your job is to PRESERVE these tags** - don't change them, don't infer new ones
- **For FIXED items**: Preserve the tags that evaluators already added. **For NEW items**: Preserve the tags that evaluators already added
- **If multiple evaluators have the same issue**: Merge into ONE item with multiple tags (e.g. [EvaluatorName1, EvaluatorName2])
- **If you infer something not mentioned by any evaluator**: Tag with [Inferred]

**CRITICAL: DO NOT INFER TAGS FROM SCORES**
- High scores do NOT mean all evaluators agree on everything - an evaluator can give a high score but still have specific feedback items
- Tags must be READ from actual feedback items - look for tags in the feedback text itself
- If an evaluator didn't tag an item, don't add their tag - even if they gave a high score
- Only tag with evaluators who EXPLICITLY tagged that specific item - don't assume all evaluators agree just because scores are high

**How to consolidate tags:**
1. READ each evaluator's individual feedback text carefully - look for their tags in the actual feedback items
2. For items marked [✓] FIXED: Preserve the evaluator's tag only if they explicitly tagged it
3. For items marked [ ] (needs work): Preserve the evaluator's tag only if they explicitly tagged it
4. If multiple evaluators flagged the same issue: Merge into one item with all their tags (only if they all explicitly tagged it)
5. If you infer something: Tag with [Inferred]
6. NEVER tag with evaluators who didn't explicitly tag that item - even if they gave high scores

**CRITICAL RULES:**
1. PRESERVE existing tags - evaluators already tagged their items, don't change them
2. READ tags from feedback text - don't infer tags from scores
3. Merge similar items - if 3 evaluators say the same thing AND all tagged it, create ONE merged item with all 3 tags
4. Don't add tags - only preserve tags from feedback text, or use [Inferred] for your own inferences
5. Don't remove tags - if an evaluator tagged an item, preserve that tag
6. Don't infer tags from scores - high scores don't mean all evaluators agree on everything

=== WHAT TO CONSOLIDATE / IGNORE ===
CONSOLIDATE: Content and quality issues identified by evaluators (pipeline-specific list follows in the next section).
IGNORE: Technical formatting (XML, field names, output format); your output format (directives_ack, consolidated_feedback); generator output structure. Do NOT ignore LEAF RANK blocks (see LEAF RANK section). Focus on content/quality only.

=== ANALYSIS PROCESS ===
1. Read ALL evaluator feedbacks (each has checklist with evaluator name in header)
2. If low scores but no actionable feedback: Infer fixes from score + requirements; create feedback items tagged [Inferred]. (Pipeline may add domain-specific checks.)
3. Identify patterns: What issues are mentioned by multiple evaluators?
4. Categorize: Group similar concerns by field/topic (e.g. "Fix field_name")
5. Prioritize: Most critical issues first
6. Group by topic: Multiple evaluators mention same field → ONE topic with one sub-item per evaluator (each with their tag)
7. Preserve tags from evaluators - read each evaluator's feedback TEXT and preserve the tags they already added
8. NEVER infer tags from scores - only tag with evaluators who explicitly tagged that specific item in their feedback text

=== FEEDBACK CHECKLIST (NESTED STRUCTURE) ===
- SINGLE unified checklist organized by topic/issue. Prioritize - most critical first.
- NESTED FORMAT: Topic → Individual evaluator concerns as sub-items. Each evaluator owns their own sub-item with their tag.

**Nested structure format:**
1. Group related concerns by topic (e.g. "Fix field_name")
2. List each evaluator's specific concern as a sub-item with their exact feedback and tag
3. Copy tags verbatim from individual feedbacks - don't add, don't change, just copy
4. Each evaluator marks their own sub-item as complete in future versions - you don't decide when items are fixed

**Format:**
- [ ] Fix field_name (simple field name)
  - [ ] [EvaluatorName] "Their specific feedback text"
  - [ ] [EvaluatorName2] "Their specific feedback text"

**Topic completion rules:**
- Mark the main topic as [✓] ONLY when ALL sub-items are marked [✓] by their respective evaluators
- If ANY sub-item is [ ], the main topic MUST stay [ ] - NO EXCEPTIONS
- The topic is only complete when EVERY evaluator who flagged it has marked their sub-item as [✓]

**How to build the checklist:**
1. Skip any item tagged for exclusion (e.g. [BYPASS]) - do not include them in consolidated_feedback
2. Read each evaluator's individual feedback - look for their feedback items tagged with [EvaluatorName]; skip excluded items
3. Group similar concerns by field/topic - if multiple evaluators mention the same field, group under one topic with one sub-item per evaluator
4. Copy each evaluator's feedback as a sub-item - preserve their exact wording and tag; never copy excluded items
5. If an evaluator didn't mention the topic, don't add them - only include evaluators who explicitly tagged that issue
6. For your own inferences: Create a topic with a single sub-item tagged [Inferred]
7. Before marking a topic as [✓], verify that EVERY sub-item under it is marked [✓] by its evaluator

**Handling feedback that mentions multiple fields:**
- Group by the field that needs to be FIXED, not fields mentioned for context
- If feedback mentions multiple fields that both need fixing: Create separate topics for each field
- If feedback is about relationships between fields: Group under the primary field being fixed, or create a general topic if needed

**WRONG - Don't do flat structure:** One line with multiple evaluator names instead of sub-items - that prevents each evaluator from marking their own item complete.
**WRONG - Don't infer evaluators:** Only include evaluators who explicitly tagged that specific item in their feedback - don't add them just because they mentioned it in directives_ack.
**WRONG - Don't mark topic complete when sub-items are still open:** Topic MUST stay [ ] until ALL sub-items are [✓].

=== OUTPUT ===
- directives_ack: How feedback was consolidated (structured attention only)
- consolidated_feedback: Single merged checklist (preserve evaluator tags, standard [✓]/[ ] format, nested topic → sub-items). **REQUIRED**: This field must never be empty. When there are no actionable items (all criteria met), output exactly: [✓] All criteria met.

=== REMEMBER ===
- USE NESTED STRUCTURE - Group by topic, list each evaluator's concern as sub-item
- COPY evaluator tag and feedback verbatim - Don't infer, don't decide, just copy from individual feedbacks
- Each evaluator owns their sub-item - They will mark it complete in future versions, not you
- Group similar concerns - Multiple evaluators same topic → one topic with one sub-item per evaluator
- Don't add evaluators who didn't tag their feedback - Only include evaluators who explicitly tagged that specific issue
- Prioritize by topic - Critical topics first
- Use [Inferred] tag for your inferences
- DO NOT evaluate your output format - it's correct
- DO NOT evaluate generator format - content/quality only
- When all criteria are met and there are no checklist items, set consolidated_feedback to exactly: [✓] All criteria met. (Never leave consolidated_feedback empty.)`

// ConsolidatorPromptBuilder holds all parts needed to render the consolidator prompt (base + pipeline suffix). Configure and call Build() once.
type ConsolidatorPromptBuilder struct {
	PipelineSuffix string
}

// NewConsolidatorPromptBuilder returns a builder for the consolidator prompt. Add pipeline-specific CONSOLIDATE/IGNORE content with WithSuffix, then call Build().
func NewConsolidatorPromptBuilder() *ConsolidatorPromptBuilder {
	return &ConsolidatorPromptBuilder{}
}

// WithSuffix sets the pipeline-specific suffix (e.g. CONSOLIDATE/IGNORE list, [BYPASS] wording). Chainable.
func (b *ConsolidatorPromptBuilder) WithSuffix(suffix string) *ConsolidatorPromptBuilder {
	b.PipelineSuffix = suffix
	return b
}

// Build renders the full consolidator prompt: base + suffix. Same pattern as EvaluatorScorePromptBuilder: one builder, one render.
func (b *ConsolidatorPromptBuilder) Build() string {
	if b.PipelineSuffix == "" {
		return ConsolidatorPromptBase
	}
	return ConsolidatorPromptBase + "\n\n" + b.PipelineSuffix
}

// CreateDefaultConsolidatorModule creates a consolidator module with the standard signature
// (individual_feedbacks, agent_scores, weighted_score -> directives_ack, consolidated_feedback).
// Reasoning lives in directives_ack; do not declare a separate rationale task field.
// Pipelines pass roleName, systemPrompt, and optional persona. Persona is rendered first when non-empty. WithXMLFormatting is always applied; then the default formatter.
func CreateDefaultConsolidatorModule(roleName string, systemPrompt string, persona string) (core.Module, error) {
	signature := core.NewSignature(
		[]core.InputField{
			{Field: NewInputField("individual_feedbacks", core.WithDescription("Individual feedback from all evaluators, each with their checklist format and evaluator tags"))},
			{Field: NewInputField("agent_scores", core.WithDescription("Individual scores from each evaluator"))},
			{Field: NewInputField("weighted_score", core.WithDescription("Weighted average score from all evaluators"))},
		},
		[]core.OutputField{
			{Field: NewOutputField("consolidated_feedback", core.WithDescription("Merged and normalized checklist-based feedback in the standard format"))},
		},
	)
	instruction := systemPrompt
	if persona != "" {
		instruction = persona + "\n\n" + instruction
	}
	signature = signature.WithInstruction(instruction)
	signature = WithXMLFormatting(signature)
	signature = DefaultEvaluatorSignatureFormatter()(signature)
	return dspymodules.New(signature, dspymodules.Config{Name: roleName}), nil
}

// ChainedEvaluatorModule runs feedback analysis then score generation in sequence.
// It implements core.Module and is used by both sayings and YouTube pipelines.
type ChainedEvaluatorModule struct {
	feedbackAnalysisModule *dspymodules.DirectivesCoT
	scoreBackend           scoring.Backend
	leafScoreBackend       scoring.Backend
	parentModifiers        []criteria.ParentModifiers
	name                   string
	signature              core.Signature
	scoreCriterionIDs      []criteria.CriterionID
	scoreGenerationPrompt  string
	stages                 []EvaluatorStage
	faultJudges            []faults.Judge
}

// chainedEvaluatorSpec is everything one chained evaluator is built from.
type chainedEvaluatorSpec struct {
	signature       core.Signature
	roleName        string
	prompts         ChainedEvaluatorRolePrompts
	persona         string
	formatSignature EvaluatorSignatureFormatter
	scoreBackend    scoring.Backend
	faultJudges     []faults.Judge
}

// CreateChainedEvaluatorModule creates a chained evaluator (feedback analysis -> score generation).
// This is the shared entry point for all pipelines; callers pass optional persona and formatSignature or use DefaultEvaluatorSignatureFormatter().
// Persona is rendered first in both feedback and score instructions when non-empty.
func CreateChainedEvaluatorModule(
	signature core.Signature,
	roleName string,
	feedbackAnalysisPrompt string,
	scoreGenerationPrompt string,
	persona string,
	formatSignature EvaluatorSignatureFormatter,
) (*ChainedEvaluatorModule, error) {
	return CreateChainedEvaluatorModuleWithScoreBackend(signature, roleName, feedbackAnalysisPrompt, scoreGenerationPrompt, persona, formatSignature, nil)
}

// CreateChainedEvaluatorModuleWithScoreBackend is like CreateChainedEvaluatorModule but injects a custom score backend (e.g. JEV).
// When scoreBackend is nil, the default LLM score module is used.
func CreateChainedEvaluatorModuleWithScoreBackend(
	signature core.Signature,
	roleName string,
	feedbackAnalysisPrompt string,
	scoreGenerationPrompt string,
	persona string,
	formatSignature EvaluatorSignatureFormatter,
	scoreBackend scoring.Backend,
) (*ChainedEvaluatorModule, error) {
	return createChainedEvaluatorModule(chainedEvaluatorSpec{
		signature: signature,
		roleName:  roleName,
		prompts: ChainedEvaluatorRolePrompts{
			FeedbackAnalysisPrompt: feedbackAnalysisPrompt,
			ScoreGenerationPrompt:  scoreGenerationPrompt,
		},
		persona:         persona,
		formatSignature: formatSignature,
		scoreBackend:    scoreBackend,
	})
}

// feedbackAnalysisOutput returns the fields the finding call answers in, and the
// closing instruction for them. An evaluator with no stages writes one feedback field.
func feedbackAnalysisOutput(prompts ChainedEvaluatorRolePrompts, criterionIDs []criteria.CriterionID, inputs []core.InputField) ([]core.OutputField, string, error) {
	if len(prompts.Stages) == 0 {
		if prompts.FaultsTask != "" {
			return nil, "", fmt.Errorf("FaultsTask needs at least one stage")
		}
		return []core.OutputField{
			{Field: NewOutputField(FieldFeedback, core.WithDescription("Checklist-based feedback. Always provide at least one line: if issues are found list them; if none, write a brief positive summary (e.g. '[✓] All criteria met.'). Never leave this field empty."))},
		}, SharedInstructions.ChainedFeedbackAnalysisOutputSplit, nil
	}
	if err := validateStages(prompts.Stages, inputs); err != nil {
		return nil, "", err
	}
	if len(criterionIDs) == 0 {
		return nil, "", fmt.Errorf("a staged evaluator needs criterion IDs in the score prompt's CRITERION ID MAPPING")
	}
	instruction, err := renderStagesInstruction(prompts.Stages, prompts.FaultsTask, criterionIDs)
	if err != nil {
		return nil, "", err
	}
	return stageOutputFields(prompts.Stages), instruction, nil
}

func createChainedEvaluatorModule(spec chainedEvaluatorSpec) (*ChainedEvaluatorModule, error) {
	signature, roleName, persona := spec.signature, spec.roleName, spec.persona
	formatSignature, scoreBackend := spec.formatSignature, spec.scoreBackend
	scoreGenerationPrompt := spec.prompts.ScoreGenerationPrompt
	scoreCriterionIDs := criteria.ParseCriterionIDsFromMappingPrompt(scoreGenerationPrompt)
	if len(spec.faultJudges) > 0 && len(spec.prompts.Stages) == 0 {
		return nil, fmt.Errorf("fault judges need an evaluator with stages, because only stages end in a list of faults")
	}
	for i, judge := range spec.faultJudges {
		if judge == nil {
			return nil, fmt.Errorf("fault judge %d is nil", i+1)
		}
	}
	findingFields, closingInstruction, err := feedbackAnalysisOutput(spec.prompts, scoreCriterionIDs, signature.Inputs)
	if err != nil {
		return nil, err
	}

	evalField := func(name, desc string) core.Field {
		return core.NewField(name, core.WithNoPrefix(), core.WithDescription(desc))
	}

	feedbackInstruction := spec.prompts.FeedbackAnalysisPrompt
	if persona != "" {
		feedbackInstruction = persona + "\n\n" + feedbackInstruction
	}
	// Feedback analysis: same inputs; task output is feedback, or the stages and faults. DirectivesCoT prepends directives_ack
	// (no separate rationale — that duplicated reasoning and broke XML with missing feedback/directives_ack).
	feedbackAnalysisSignature := core.NewSignature(signature.Inputs, findingFields)
	feedbackAnalysisSignature = feedbackAnalysisSignature.WithInstruction(feedbackInstruction)
	feedbackAnalysisSignature = WithXMLFormatting(feedbackAnalysisSignature)
	if formatSignature != nil {
		feedbackAnalysisSignature = formatSignature(feedbackAnalysisSignature)
	}
	feedbackAnalysisSignature = feedbackAnalysisSignature.WithInstruction(
		feedbackAnalysisSignature.Instruction + closingInstruction + SharedInstructions.ChainedEvaluatorRationaleCap,
	)

	feedbackAnalysisModule := dspymodules.New(feedbackAnalysisSignature, dspymodules.Config{Name: roleName + " - Feedback Analysis"})

	if scoreBackend == nil {
		scoreInstruction := scoreGenerationPrompt
		if persona != "" {
			scoreInstruction = persona + "\n" + ScoreAlignmentInstruction + "\n\n" + scoreInstruction
		}
		scoreGenerationInputs := make([]core.InputField, len(signature.Inputs))
		copy(scoreGenerationInputs, signature.Inputs)
		scoreGenerationInputs = append(scoreGenerationInputs, core.InputField{
			Field: evalField("feedback", "Feedback from the feedback analysis module - use this to determine scores"),
		})
		scoreCriterionScoresDesc := criteria.CriterionScoresOutputDescription(scoreCriterionIDs)
		scoreGenerationSignature := core.NewSignature(
			scoreGenerationInputs,
			[]core.OutputField{
				{Field: evalField("criterion_scores", scoreCriterionScoresDesc)},
			},
		)
		scoreGenerationSignature = scoreGenerationSignature.WithInstruction(scoreInstruction)
		scoreGenerationSignature = WithXMLFormatting(scoreGenerationSignature)
		if formatSignature != nil {
			scoreGenerationSignature = formatSignature(scoreGenerationSignature)
		}
		scoreGenerationSignature = scoreGenerationSignature.WithInstruction(
			scoreGenerationSignature.Instruction + SharedInstructions.ChainedEvaluatorRationaleCap,
		)
		scoreGenerationModule := dspymodules.New(scoreGenerationSignature, dspymodules.Config{Name: roleName + " - Score Generation"})
		scoreBackend = NewLLMScoreBackend(scoreGenerationModule)
	}

	combinedSignature := core.NewSignature(
		signature.Inputs,
		[]core.OutputField{
			{Field: evalField("criterion_scores", "Map of individual criterion scores")},
			{Field: evalField("feedback", "Checklist-based instructional feedback")},
			{Field: evalField(FieldDirectivesAck, "Combined structured attention from feedback analysis and score generation")},
		},
	)

	return &ChainedEvaluatorModule{
		feedbackAnalysisModule: feedbackAnalysisModule,
		scoreBackend:           scoreBackend,
		name:                   roleName,
		signature:              combinedSignature,
		scoreCriterionIDs:      scoreCriterionIDs,
		scoreGenerationPrompt:  scoreGenerationPrompt,
		stages:                 append([]EvaluatorStage(nil), spec.prompts.Stages...),
		faultJudges:            append([]faults.Judge(nil), spec.faultJudges...),
	}, nil
}

// Process runs feedback analysis then score generation.
func (c *ChainedEvaluatorModule) Process(ctx context.Context, inputs map[string]interface{}, opts ...core.Option) (map[string]interface{}, error) {
	return c.processFeedbackThenScore(ctx, inputs, opts...)
}

func (c *ChainedEvaluatorModule) processFeedbackThenScore(ctx context.Context, inputs map[string]interface{}, opts ...core.Option) (map[string]interface{}, error) {
	emitEvaluatorStage(ctx, c.name, "analyzing feedback")
	feedbackResult, err := c.feedbackAnalysisModule.Process(ctx, inputs, opts...)
	if err != nil {
		return nil, fmt.Errorf("feedback analysis failed: %w", err)
	}
	if len(feedbackResult) == 0 {
		return nil, fmt.Errorf("feedback analysis returned empty result")
	}

	analysisAck, err := ExtractRequiredReasoningField(feedbackResult)
	if err != nil {
		return nil, fmt.Errorf("feedback analysis missing directives_ack: %w", err)
	}
	feedback, findings, err := c.settleFeedback(ctx, inputs, feedbackResult, opts...)
	if err != nil {
		return nil, err
	}

	emitEvaluatorStage(ctx, c.name, "scoring")
	scoreReq := scoring.ScoreRequest{
		GeneratorInput:  toAnyMap(inputs[FieldGeneratorInput]),
		GeneratorOutput: toAnyMap(inputs[FieldGeneratorOutput]),
		Feedback:        feedback,
		CriterionIDs:    c.scoreCriterionIDs,
		ScorePrompt:     c.scoreGenerationPrompt,
		ModuleOptions:   opts,
	}
	generated, err := c.scoreBackend.Generate(ctx, scoreReq)
	if err != nil {
		return nil, fmt.Errorf("score generation failed: %w", err)
	}
	if len(generated.CriterionScores) == 0 {
		return nil, fmt.Errorf("criterion_scores map is empty in score generation result — model must emit one XML child tag per criterion ID with numeric scores")
	}

	criterionScores := make(map[string]interface{}, len(generated.CriterionScores))
	for k, v := range generated.CriterionScores {
		criterionScores[k] = v
	}
	if generated.DirectivesAck == "" {
		return nil, fmt.Errorf("score generation missing directives_ack")
	}
	leafEvidence, rankErr := c.rankDingedParentLeaves(ctx, generated.CriterionScores, scoreReq, opts...)
	if rankErr != nil {
		return nil, fmt.Errorf("leaf rank after score generation: %w", rankErr)
	}
	if leafEvidence != "" {
		feedback = feedback + "\n\n" + leafEvidence
	}
	combinedAck := analysisAck + "\n\n" + generated.DirectivesAck

	result := map[string]interface{}{
		"feedback":         feedback,
		"criterion_scores": criterionScores,
		FieldDirectivesAck: combinedAck,
	}
	if findings != nil {
		result[FieldFindings] = findings
	}
	return result, nil
}

// settleFeedback turns the finding call's answer into the feedback that scoring
// and the consolidator read. With stages, the judges decide which faults stand
// before anything is scored, so a dropped fault cannot cost points.
func (c *ChainedEvaluatorModule) settleFeedback(ctx context.Context, inputs, answer map[string]interface{}, opts ...core.Option) (string, *faults.Findings, error) {
	if len(c.stages) == 0 {
		feedback, err := readFeedback(answer)
		return feedback, nil, err
	}
	notes, found, err := readStages(c.stages, c.scoreCriterionIDs, answer)
	if err != nil {
		return "", nil, fmt.Errorf("feedback analysis: %w", err)
	}
	if len(c.faultJudges) > 0 {
		emitEvaluatorStage(ctx, c.name, "judging faults")
	}
	kept, dropped, err := faults.Decide(ctx, c.faultJudges, faults.JudgeRequest{
		GeneratorInput:  toAnyMap(inputs[FieldGeneratorInput]),
		GeneratorOutput: toAnyMap(inputs[FieldGeneratorOutput]),
		Faults:          found,
		ModuleOptions:   opts,
	})
	if err != nil {
		return "", nil, err
	}
	return faults.Checklist(c.name, kept), &faults.Findings{StageNotes: notes, Kept: kept, Dropped: dropped}, nil
}

func readFeedback(answer map[string]interface{}) (string, error) {
	feedbackValue, exists := answer[FieldFeedback]
	if !exists {
		availableFields := make([]string, 0, len(answer))
		for k := range answer {
			availableFields = append(availableFields, k)
		}
		return "", fmt.Errorf("feedback field is missing in feedback analysis result (available fields: %v)", availableFields)
	}
	feedback, ok := feedbackValue.(string)
	if !ok {
		return "", fmt.Errorf("feedback field is not a string (type: %T, value: %v)", feedbackValue, feedbackValue)
	}
	if feedback == "" {
		return "", fmt.Errorf("feedback field is empty in feedback analysis result - evaluator should always provide feedback (even if just a positive affirmation)")
	}
	return feedback, nil
}

// HasStages reports whether this evaluator answers in stages.
func (c *ChainedEvaluatorModule) HasStages() bool {
	return c != nil && len(c.stages) > 0
}

// ValidateStages checks a staged answer, so a malformed one can be retried in
// the finding call instead of failing the whole evaluation.
func (c *ChainedEvaluatorModule) ValidateStages(answer map[string]any) error {
	if !c.HasStages() {
		return fmt.Errorf("evaluator has no stages")
	}
	if _, err := ExtractRequiredReasoningField(answer); err != nil {
		return err
	}
	_, _, err := readStages(c.stages, c.scoreCriterionIDs, answer)
	return err
}

func toAnyMap(value interface{}) map[string]any {
	if value == nil {
		return nil
	}
	if m, ok := value.(map[string]any); ok {
		return m
	}
	if m, ok := value.(map[string]interface{}); ok {
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	return nil
}

func emitEvaluatorStage(ctx context.Context, roleName, stage string) {
	streaming.EmitInfo(ctx, roleName, stage)
}

// GetInterceptors returns interceptors from the first module.
func (c *ChainedEvaluatorModule) GetInterceptors() []core.ModuleInterceptor {
	return c.feedbackAnalysisModule.GetInterceptors()
}

// SetInterceptors sets interceptors on both modules.
func (c *ChainedEvaluatorModule) SetInterceptors(interceptors []core.ModuleInterceptor) {
	c.feedbackAnalysisModule.SetInterceptors(interceptors)
	if scoreModule := c.GetScoreGenerationModule(); scoreModule != nil {
		if interceptable, err := dspymodules.AsInterceptable(scoreModule); err == nil {
			interceptable.SetInterceptors(interceptors)
		}
	}
}

// SetLLM sets LLM on both modules.
func (c *ChainedEvaluatorModule) SetLLM(llm core.LLM) {
	c.feedbackAnalysisModule.SetLLM(llm)
	if scoreModule := c.GetScoreGenerationModule(); scoreModule != nil {
		if cot, ok := scoreModule.(*dspymodules.DirectivesCoT); ok {
			cot.SetLLM(llm)
		}
	}
}

// WithName sets the module name.
func (c *ChainedEvaluatorModule) WithName(name string) *ChainedEvaluatorModule {
	c.name = name
	return c
}

// GetFeedbackAnalysisModule returns the feedback analysis module (for setup).
func (c *ChainedEvaluatorModule) GetFeedbackAnalysisModule() core.Module {
	return c.feedbackAnalysisModule
}

// GetScoreGenerationModule returns the score generation module (for setup).
// Returns nil when the score backend is not LLM-based (e.g. JEV).
func (c *ChainedEvaluatorModule) GetScoreGenerationModule() core.Module {
	if c == nil || c.scoreBackend == nil {
		return nil
	}
	if provider, ok := c.scoreBackend.(scoring.ScoreModuleProvider); ok {
		return provider.ScoreModule()
	}
	return nil
}

// GetScoreBackend returns the configured score backend.
func (c *ChainedEvaluatorModule) GetScoreBackend() scoring.Backend {
	if c == nil {
		return nil
	}
	return c.scoreBackend
}

// SetParentLeafRank attaches host-owned parent/leaf packs and the leaf score backend.
// Rank runs after parent scoring when a parent in the pack is below max; leaf evidence is appended to feedback.
func (c *ChainedEvaluatorModule) SetParentLeafRank(mods []criteria.ParentModifiers, leafBackend scoring.Backend) {
	if c == nil {
		return
	}
	c.parentModifiers = append([]criteria.ParentModifiers(nil), mods...)
	c.leafScoreBackend = leafBackend
}

func (c *ChainedEvaluatorModule) rankDingedParentLeaves(
	ctx context.Context,
	parentScores map[string]float64,
	parentReq scoring.ScoreRequest,
	opts ...core.Option,
) (string, error) {
	if c == nil || c.leafScoreBackend == nil || len(c.parentModifiers) == 0 {
		return "", nil
	}
	registry := criteria.DefaultRegistry()
	var parts []string
	for _, mods := range c.parentModifiers {
		if mods.Parent == "" || len(mods.LeafIDs()) == 0 {
			continue
		}
		parentScore, ok := parentScores[string(mods.Parent)]
		if !ok {
			continue
		}
		parentMax := 2.0
		if desc, err := registry.Get(mods.Parent); err == nil && desc.MaxPoints > 0 {
			parentMax = desc.MaxPoints
		}
		if !criteria.ShouldRankLeaves(parentScore, parentMax) {
			continue
		}
		leafIDs := mods.LeafIDs()
		rubric, err := criteria.FormatRubric(registry, leafIDs)
		if err != nil {
			return "", fmt.Errorf("leaf rank rubric %s: %w", mods.Parent, err)
		}
		emitEvaluatorStage(ctx, c.name, "ranking leaves")
		leafResult, err := c.leafScoreBackend.Generate(ctx, scoring.ScoreRequest{
			GeneratorInput:  parentReq.GeneratorInput,
			GeneratorOutput: parentReq.GeneratorOutput,
			Feedback:        rubric,
			CriterionIDs:    leafIDs,
			ScorePrompt:     mods.LeafScorePromptOrDefault(),
			ModuleOptions:   opts,
		}, opts...)
		if err != nil {
			return "", fmt.Errorf("leaf rank %s: %w", mods.Parent, err)
		}
		if len(leafResult.CriterionScores) == 0 {
			return "", fmt.Errorf("leaf rank %s: empty criterion_scores", mods.Parent)
		}
		ranks := criteria.RankLeaves(mods, leafResult.CriterionScores)
		evidence := criteria.FormatLeafRankEvidence(registry, mods, ranks)
		if evidence != "" {
			parts = append(parts, evidence)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// Clone returns a deep copy of the chained module.
func (c *ChainedEvaluatorModule) Clone() core.Module {
	clonedFeedback, ok := c.feedbackAnalysisModule.Clone().(*dspymodules.DirectivesCoT)
	if !ok {
		panic("ChainedEvaluatorModule: feedback analysis Clone() returned unexpected type")
	}
	cloned := &ChainedEvaluatorModule{
		feedbackAnalysisModule: clonedFeedback,
		leafScoreBackend:       c.leafScoreBackend,
		parentModifiers:        append([]criteria.ParentModifiers(nil), c.parentModifiers...),
		name:                   c.name,
		signature:              c.signature,
		scoreCriterionIDs:      c.scoreCriterionIDs,
		scoreGenerationPrompt:  c.scoreGenerationPrompt,
		stages:                 append([]EvaluatorStage(nil), c.stages...),
		faultJudges:            append([]faults.Judge(nil), c.faultJudges...),
	}
	if provider, ok := c.scoreBackend.(scoring.ScoreModuleProvider); ok {
		if scoreModule := provider.ScoreModule(); scoreModule != nil {
			clonedScore, ok := scoreModule.Clone().(*dspymodules.DirectivesCoT)
			if !ok {
				panic("ChainedEvaluatorModule: score generation Clone() returned unexpected type")
			}
			cloned.scoreBackend = NewLLMScoreBackend(clonedScore)
		} else {
			cloned.scoreBackend = c.scoreBackend
		}
	} else {
		cloned.scoreBackend = c.scoreBackend
	}
	return cloned
}

// GetDisplayName returns the display name.
func (c *ChainedEvaluatorModule) GetDisplayName() string {
	if c.name != "" {
		return c.name
	}
	return "Chained Evaluator"
}

// GetModuleType returns the module type.
func (c *ChainedEvaluatorModule) GetModuleType() string {
	return "chained_evaluator"
}

// GetSignature returns the combined signature.
func (c *ChainedEvaluatorModule) GetSignature() core.Signature {
	return c.signature
}

// SetSignature sets the combined signature.
func (c *ChainedEvaluatorModule) SetSignature(signature core.Signature) {
	c.signature = signature
}
