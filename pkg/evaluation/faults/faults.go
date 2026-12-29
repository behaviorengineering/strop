// Package faults holds what a staged evaluator finds: one record per fault, the
// working notes behind them, and the decisions that keep or drop each one.
package faults

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"

	"github.com/XiaoConstantine/dspy-go/pkg/core"
)

// None is the single line an evaluator writes when it finds no fault.
const None = "NONE"

// AllCriteriaMet is the checklist line for an evaluator with no fault left.
const AllCriteriaMet = "[✓] All criteria met."

// Fault is one problem in the generator output, tied to the rule it breaks.
type Fault struct {
	CriterionID criteria.CriterionID `json:"criterion_id"`
	// Quote holds the words at fault, copied from the generator output.
	Quote   string `json:"quote"`
	Problem string `json:"problem"`
}

// StageNote is what the model wrote in one stage. It is kept for the record only.
type StageNote struct {
	Stage string `json:"stage"`
	Text  string `json:"text"`
}

// Dropped is a fault that a judge decided not to keep.
type Dropped struct {
	Fault
	Judge       string  `json:"judge"`
	Reason      string  `json:"reason,omitempty"`
	Probability float64 `json:"probability"`
}

// Findings is the full record of one staged evaluation. Scoring and
// consolidation never read it; they read the checklist made from Kept.
type Findings struct {
	StageNotes []StageNote `json:"stage_notes"`
	Kept       []Fault     `json:"kept"`
	Dropped    []Dropped   `json:"dropped,omitempty"`
}

// JudgeRequest is what a judge reads. Faults are the ones still standing.
type JudgeRequest struct {
	GeneratorInput  map[string]any
	GeneratorOutput map[string]any
	Faults          []Fault
	ModuleOptions   []core.Option
}

// Verdict is a judge's decision on one fault.
type Verdict struct {
	Keep        bool
	Probability float64
	Reason      string
}

// Judge is one decision call on a list of faults. It returns one verdict per
// fault, in the same order. A judge is shared by every clone of its evaluator,
// so it must be safe for concurrent use.
type Judge interface {
	Name() string
	Judge(ctx context.Context, req JudgeRequest) ([]Verdict, error)
}

// itemMarker matches a list marker a model puts in front of a fault.
var itemMarker = regexp.MustCompile(`^(?:\d+[.)]|[-*])\s+`)

// ParseList reads fault lines of the form: criterion_id | "quoted words" | problem.
// A lone None line means no fault. An empty list, a malformed line or a rule
// outside allowed is an error, so the caller can ask the model again.
func ParseList(lines []string, allowed []criteria.CriterionID) ([]Fault, error) {
	if len(lines) == 0 {
		return nil, fmt.Errorf("faults: list is empty; write %s when there is no fault", None)
	}
	known := make(map[criteria.CriterionID]struct{}, len(allowed))
	for _, id := range allowed {
		known[id] = struct{}{}
	}
	out := make([]Fault, 0, len(lines))
	saidNone := false
	for i, line := range lines {
		text := itemMarker.ReplaceAllString(strings.TrimSpace(line), "")
		if strings.EqualFold(strings.TrimSuffix(text, "."), None) {
			saidNone = true
			continue
		}
		fault, err := parseLine(text)
		if err != nil {
			return nil, fmt.Errorf("faults: item %d: %w", i+1, err)
		}
		if _, ok := known[fault.CriterionID]; !ok {
			return nil, fmt.Errorf("faults: item %d: %q is not one of this evaluator's criteria", i+1, fault.CriterionID)
		}
		out = append(out, fault)
	}
	if saidNone && len(out) > 0 {
		return nil, fmt.Errorf("faults: list holds both %s and %d fault(s)", None, len(out))
	}
	return out, nil
}

// parseLine splits on the first and last bar, so a quote may hold a bar itself.
func parseLine(text string) (Fault, error) {
	first, last := strings.Index(text, "|"), strings.LastIndex(text, "|")
	if first < 0 || first == last {
		return Fault{}, fmt.Errorf("want criterion_id | \"quoted words\" | problem, got %q", text)
	}
	fault := Fault{
		CriterionID: criteria.CriterionID(strings.TrimSpace(text[:first])),
		Quote:       strings.TrimSpace(strings.Trim(strings.TrimSpace(text[first+1:last]), `"“”`)),
		Problem:     strings.TrimSpace(text[last+1:]),
	}
	if fault.CriterionID == "" || fault.Quote == "" || fault.Problem == "" {
		return Fault{}, fmt.Errorf("criterion_id, quoted words and problem must all be filled in, got %q", text)
	}
	return fault, nil
}

// Checklist writes faults as the checklist that scoring and the consolidator
// read, each tagged with the evaluator that found it.
func Checklist(evaluator string, list []Fault) string {
	if len(list) == 0 {
		return AllCriteriaMet
	}
	lines := make([]string, len(list))
	for i, f := range list {
		lines[i] = fmt.Sprintf("- [ ] [%s] %s: \"%s\": %s", evaluator, f.CriterionID, f.Quote, f.Problem)
	}
	return strings.Join(lines, "\n")
}

// Decide runs the judges in order. Each one sees only the faults the ones
// before it kept, and none is called once no fault is left.
func Decide(ctx context.Context, judges []Judge, req JudgeRequest) (kept []Fault, dropped []Dropped, err error) {
	kept = append([]Fault{}, req.Faults...)
	for _, judge := range judges {
		if len(kept) == 0 {
			break
		}
		req.Faults = append([]Fault(nil), kept...)
		verdicts, err := judge.Judge(ctx, req)
		if err != nil {
			return nil, nil, fmt.Errorf("fault judge %q: %w", judge.Name(), err)
		}
		if len(verdicts) != len(kept) {
			return nil, nil, fmt.Errorf("fault judge %q: %d verdict(s) for %d fault(s)", judge.Name(), len(verdicts), len(kept))
		}
		standing := make([]Fault, 0, len(kept))
		for i, verdict := range verdicts {
			if verdict.Keep {
				standing = append(standing, kept[i])
				continue
			}
			dropped = append(dropped, Dropped{
				Fault: kept[i], Judge: judge.Name(), Reason: verdict.Reason, Probability: verdict.Probability,
			})
		}
		kept = standing
	}
	return kept, dropped, nil
}
