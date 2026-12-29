// Package jev implements scoring.Backend using dspy-go experimental TypeSafe System One (decide + typesafe).
//
// Only this package and the ones under it may import github.com/XiaoConstantine/dspy-go/pkg/experimental.
// Hosts opt in via ChainedEvaluatorConfig.ScoreBackendFactory and pass connection fields on Options.
//
// To score with a chat model instead of a decision model, pass NewBackend a client from the facade package.
//
// Scores are mapped to each criterion's registry MaxPoints using discrete decide.Score anchors (0..max for typical 0-2 rubrics).
package jev
