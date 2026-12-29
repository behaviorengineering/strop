package faults

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/behaviorengineering/strop/pkg/evaluation/criteria"
)

var rules = []criteria.CriterionID{"rule_a", "rule_b"}

func TestParseList(t *testing.T) {
	t.Parallel()
	got, err := ParseList([]string{
		`1. rule_a | "the plan | wants" | A plan cannot want.`,
		`- rule_b | “again” | It repeats the line before.`,
	}, rules)
	require.NoError(t, err)
	assert.Equal(t, []Fault{
		{CriterionID: "rule_a", Quote: "the plan | wants", Problem: "A plan cannot want."},
		{CriterionID: "rule_b", Quote: "again", Problem: "It repeats the line before."},
	}, got)

	for _, none := range []string{"NONE", "none.", " None "} {
		got, err = ParseList([]string{none}, rules)
		require.NoError(t, err, none)
		assert.Empty(t, got, none)
	}
}

func TestParseList_rejects(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"nothing":        {nil, "list is empty"},
		"no quote":       {[]string{"rule_a | it is wrong"}, "want criterion_id"},
		"empty quote":    {[]string{`rule_a | "" | it is wrong`}, "must all be filled in"},
		"another's rule": {[]string{`rule_z | "words" | it is wrong`}, "not one of this evaluator's criteria"},
		"none and fault": {[]string{"NONE", `rule_a | "words" | it is wrong`}, "holds both"},
	} {
		_, err := ParseList(tc.lines, rules)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), tc.want, name)
	}
}

func TestChecklist(t *testing.T) {
	t.Parallel()
	assert.Equal(t, AllCriteriaMet, Checklist("editor", nil))
	assert.Equal(t, `- [ ] [editor] rule_a: "words": it is wrong`,
		Checklist("editor", []Fault{{CriterionID: "rule_a", Quote: "words", Problem: "it is wrong"}}))
}

type stubJudge struct {
	name string
	seen [][]Fault
	drop string
	give []Verdict
	err  error
}

func (j *stubJudge) Name() string { return j.name }

func (j *stubJudge) Judge(_ context.Context, req JudgeRequest) ([]Verdict, error) {
	j.seen = append(j.seen, req.Faults)
	if j.err != nil || j.give != nil {
		return j.give, j.err
	}
	out := make([]Verdict, len(req.Faults))
	for i, f := range req.Faults {
		out[i] = Verdict{Keep: f.Quote != j.drop, Probability: 0.9, Reason: "checked"}
	}
	return out, nil
}

func TestDecide_eachJudgeSeesOnlyWhatStands(t *testing.T) {
	t.Parallel()
	one, two, three := &stubJudge{name: "one", drop: "x"}, &stubJudge{name: "two", drop: "y"}, &stubJudge{name: "three"}
	x, y := Fault{CriterionID: "rule_a", Quote: "x", Problem: "p"}, Fault{CriterionID: "rule_b", Quote: "y", Problem: "p"}
	kept, dropped, err := Decide(context.Background(), []Judge{one, two, three}, JudgeRequest{Faults: []Fault{x, y}})
	require.NoError(t, err)
	assert.Empty(t, kept)
	assert.Equal(t, [][]Fault{{x, y}}, one.seen)
	assert.Equal(t, [][]Fault{{y}}, two.seen)
	assert.Empty(t, three.seen, "no call when nothing is left to judge")
	require.Len(t, dropped, 2)
	assert.Equal(t, Dropped{Fault: x, Judge: "one", Reason: "checked", Probability: 0.9}, dropped[0])
}

func TestDecide_failsClosed(t *testing.T) {
	t.Parallel()
	req := JudgeRequest{Faults: []Fault{{Quote: "x"}, {Quote: "y"}}}
	_, _, err := Decide(context.Background(), []Judge{&stubJudge{name: "short", give: []Verdict{{Keep: true}}}}, req)
	require.ErrorContains(t, err, "1 verdict(s) for 2 fault(s)")
	cause := errors.New("offline")
	_, _, err = Decide(context.Background(), []Judge{&stubJudge{name: "down", err: cause}}, req)
	require.ErrorIs(t, err, cause)
}
