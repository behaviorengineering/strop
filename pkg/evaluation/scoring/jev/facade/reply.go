package facade

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/XiaoConstantine/dspy-go/pkg/experimental/typesafe"
)

// sumSlack is how far a set of percentages may be from 100 and still be read as
// rounding. The set is then scaled to add up to exactly 1.
const sumSlack = 5

// parseReply reads one answer for every question, and nothing else.
func parseReply(content string, questions []question) (map[string]typesafe.Answer, error) {
	start, end := strings.Index(content, "{"), strings.LastIndex(content, "}")
	if start < 0 || end < start {
		return nil, errors.New("it holds no JSON object")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content[start:end+1]), &raw); err != nil {
		return nil, fmt.Errorf("it is not one valid JSON object (%w)", err)
	}
	answers := make(map[string]typesafe.Answer, len(questions))
	for _, q := range questions {
		value, ok := raw[q.name]
		if !ok {
			return nil, fmt.Errorf("%q has no answer", q.name)
		}
		answer, err := parseAnswer(value, q)
		if err != nil {
			return nil, fmt.Errorf("the answer to %q %w", q.name, err)
		}
		answers[q.name] = answer
	}
	if len(raw) != len(questions) {
		return nil, fmt.Errorf("it holds %d answers to %d questions", len(raw), len(questions))
	}
	return answers, nil
}

func parseAnswer(raw json.RawMessage, q question) (typesafe.Answer, error) {
	if q.kind == typesafe.QuestionTypeNoul {
		percent, err := parsePercent(raw)
		if err != nil {
			return nil, err
		}
		return typesafe.NoulAnswer{Probability: percent / 100}, nil
	}

	shares, err := parseShares(raw, q.options)
	if err != nil {
		return nil, err
	}
	best := 0
	for i, share := range shares {
		if share > shares[best] {
			best = i
		}
	}
	if q.kind == typesafe.QuestionTypeChoice {
		probabilities := make(map[string]float64, len(shares))
		for i, share := range shares {
			probabilities[q.options[i].label] = share
		}
		return typesafe.ChoiceAnswer{Choice: q.options[best].label, Confidence: shares[best], Probabilities: probabilities}, nil
	}

	answer := typesafe.ScoreAnswer{
		Confidence:    shares[best],
		Legend:        make(map[int]any, len(shares)),
		Probabilities: make(map[int]float64, len(shares)),
	}
	for level, share := range shares {
		answer.Score += float64(level) * share
		answer.Legend[level] = q.options[level].meaning
		answer.Probabilities[level] = share
	}
	// Adding fractions can land a hair above the top level.
	answer.Score = math.Min(answer.Score, float64(len(shares)-1))
	return answer, nil
}

// parseShares reads one percentage for each option, in option order, and scales
// them to add up to 1.
func parseShares(raw json.RawMessage, options []option) ([]float64, error) {
	var given map[string]json.RawMessage
	if err := json.Unmarshal(raw, &given); err != nil || given == nil {
		return nil, errors.New("must give a number for every option")
	}
	shares := make([]float64, len(options))
	var sum float64
	for i, o := range options {
		value, ok := given[o.label]
		if !ok {
			return nil, fmt.Errorf("leaves out the option %q", o.label)
		}
		percent, err := parsePercent(value)
		if err != nil {
			return nil, fmt.Errorf("for the option %q %w", o.label, err)
		}
		shares[i] = percent
		sum += percent
	}
	if len(given) != len(options) {
		return nil, errors.New("holds an option that was not offered")
	}
	if math.Abs(sum-100) > sumSlack {
		return nil, fmt.Errorf("adds up to %g, not 100", sum)
	}
	for i := range shares {
		shares[i] = math.Min(shares[i]/sum, 1)
	}
	return shares, nil
}

// parsePercent takes whole numbers only, so a fraction such as 0.87 is asked
// for again instead of being read as less than one percent.
func parsePercent(raw json.RawMessage) (float64, error) {
	var percent *float64
	if err := json.Unmarshal(raw, &percent); err != nil || percent == nil {
		return 0, errors.New("must be a number")
	}
	if *percent < 0 || *percent > 100 || *percent != math.Trunc(*percent) {
		return 0, fmt.Errorf("must be a whole number from 0 to 100, not %g", *percent)
	}
	return *percent, nil
}
