package dspy

import (
	"fmt"
	"regexp"
	"strings"
	"text/template"

	"github.com/behaviorengineering/strop/pkg/dspy/structured_output/xml"
	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
	"github.com/behaviorengineering/strop/pkg/evaluation/faults"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// EvaluatorStage is one step of an evaluator's thinking. The model writes each
// stage in its own output field, in order, in one call, so a stage can build on
// the ones before it. Everything about a stage is here: the code that runs an
// evaluator never looks at which stage it has.
type EvaluatorStage struct {
	// Name is the output field, in lower snake case.
	Name string
	// Holds says what the field contains, in one sentence.
	Holds string
	// Task tells the model what to do in this stage.
	Task string
}

const defaultFaultsTask = "Take each problem the stages above settled on and name the criterion it breaks. When none fits, leave it out: another evaluator has it."

const faultsFieldDescription = "A list of every fault found, one per item, with nothing about how to repair it. Write NONE as the only item when there is no fault."

var stageNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// stagesInstruction comes last in the prompt, after the shared formatting
// rules, because some of those name a feedback field that a staged evaluator
// does not have.
var stagesInstruction = template.Must(template.New("evaluator stages").Funcs(template.FuncMap{
	"add": func(a, b int) int { return a + b },
}).Parse(`

=== HOW TO ANSWER: STAGES (MANDATORY) ===
Write one output field per stage, in this order, then the list of faults. Finish a stage before you start the next. Each stage works on what the ones before it wrote. Another step does the repairs and another sets the scores.
{{range $i, $stage := .Stages}}
Stage {{add $i 1}}, {{$stage.Name}}. {{$stage.Task}}
{{end}}
Last, {{.FaultsField}}. {{.FaultsTask}}
Write one item per fault, in exactly this form:
criterion_id | "the words at fault, copied exactly" | what is wrong with them, in one plain sentence
criterion_id is one of: {{range $i, $id := .CriterionIDs}}{{if $i}}, {{end}}{{$id}}{{end}}

=== BEFORE YOU SEND ===
- Every field holds text. Write {{.None}} in a field with nothing to report.
- Every fault rests on what the stages wrote.
- No fault says how to repair it, and no field gives a score, points or a rating.
- This answer has no feedback field. Where an instruction above names feedback or a checklist, write {{.FaultsField}} instead, in the form given here.`))

func renderStagesInstruction(stages []EvaluatorStage, faultsTask string, criterionIDs []criteria.CriterionID) (string, error) {
	if strings.TrimSpace(faultsTask) == "" {
		faultsTask = defaultFaultsTask
	}
	var out strings.Builder
	err := stagesInstruction.Execute(&out, struct {
		Stages                        []EvaluatorStage
		FaultsField, FaultsTask, None string
		CriterionIDs                  []criteria.CriterionID
	}{stages, FieldFaults, strings.TrimSpace(faultsTask), faults.None, criterionIDs})
	if err != nil {
		return "", fmt.Errorf("render evaluator stages: %w", err)
	}
	return out.String(), nil
}

// stageOutputFields declares one text field per stage and the list of faults last.
func stageOutputFields(stages []EvaluatorStage) []core.OutputField {
	fields := make([]core.OutputField, 0, len(stages)+1)
	for _, stage := range stages {
		fields = append(fields, core.OutputField{Field: NewOutputField(stage.Name, core.WithDescription(stage.Holds))})
	}
	return append(fields, core.OutputField{Field: NewOutputField(FieldFaults, core.WithDescription(faultsFieldDescription))})
}

// validateStages rejects a stage the model or the answer parser would misread.
func validateStages(stages []EvaluatorStage, inputs []core.InputField) error {
	taken := map[string]struct{}{
		FieldFaults: {}, FieldFeedback: {}, FieldCriterionScores: {}, FieldDirectivesAck: {}, FieldRationale: {}, "response": {},
	}
	for _, input := range inputs {
		taken[input.Name] = struct{}{}
	}
	for i, stage := range stages {
		if !stageNamePattern.MatchString(stage.Name) {
			return fmt.Errorf("stage %d: name %q must be lower snake case", i+1, stage.Name)
		}
		if _, dup := taken[stage.Name]; dup {
			return fmt.Errorf("stage %d: name %q is already used", i+1, stage.Name)
		}
		taken[stage.Name] = struct{}{}
		if strings.TrimSpace(stage.Holds) == "" || strings.TrimSpace(stage.Task) == "" {
			return fmt.Errorf("stage %q needs both Holds and Task", stage.Name)
		}
		field := core.OutputField{Field: NewOutputField(stage.Name, core.WithDescription(stage.Holds))}
		if !xml.IsTextField(field) {
			return fmt.Errorf("stage %q would be read as a list or a map; reword its name or Holds without words such as list of, array, map or dictionary", stage.Name)
		}
	}
	return nil
}

// readStages takes the stage notes and the faults out of the model's answer.
func readStages(stages []EvaluatorStage, criterionIDs []criteria.CriterionID, outputs map[string]any) ([]faults.StageNote, []faults.Fault, error) {
	notes := make([]faults.StageNote, len(stages))
	for i, stage := range stages {
		text, ok := outputs[stage.Name].(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, nil, fmt.Errorf("stage %q is missing or empty", stage.Name)
		}
		notes[i] = faults.StageNote{Stage: stage.Name, Text: text}
	}
	lines, err := faultLines(outputs[FieldFaults])
	if err != nil {
		return nil, nil, err
	}
	found, err := faults.ParseList(lines, criterionIDs)
	if err != nil {
		return nil, nil, err
	}
	return notes, found, nil
}

// faultLines accepts the parsed list, or plain text with one fault a line.
func faultLines(value any) ([]string, error) {
	var raw []string
	switch v := value.(type) {
	case []any:
		for i, item := range v {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s item %d is %T, not text", FieldFaults, i+1, item)
			}
			raw = append(raw, text)
		}
	case string:
		raw = strings.Split(v, "\n")
	default:
		return nil, fmt.Errorf("%s field is missing or is not a list (type %T)", FieldFaults, value)
	}
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}
