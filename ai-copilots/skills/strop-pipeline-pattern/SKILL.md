---
name: strop-pipeline-pattern
description: >-
  Pipeline layout on strop: JobRunner, per-job clients and modules, typed inputs,
  chained evaluators with criteria, one table per job, XML-first structured output,
  and mandatory execution and data-flow diagrams with data-shape transitions.
  Use when adding a pipeline or job, aligning clients to strop, wiring evaluation
  workflows, or explaining how domain input becomes DSPy output fields.
---

# strop pipeline pattern

**Principle:** Each pipeline has a `clients` package using shared **`strop/dspy/runner.JobRunner`**. Per-job **clients** hold the runner and delegate Generate/Evaluate; per-job **modules** hold signatures and prompts. Typed **inputs** implement `GeneratorInput` (`ToMap`, `GetVersion`) and `EvaluationInput` (`EvaluationMap`).

**Outbound HTTP:** `LLMFactory` wraps the shared `*http.Client` Transport with retry on 429/5xx (failsafe-go). That is separate from `RetryModuleInterceptor` (module validation) and from orchestration `transient_infra` step backoff.

**Related:** `.cursor/skills/strop-orchestration/SKILL.md`, `.cursor/skills/dspy-xml-structured-output/SKILL.md`, `.cursor/skills/dspy-prompt-engineering/SKILL.md`, `.cursor/skills/dspy-module-patterns/SKILL.md`, `.cursor/skills/dspy-pipeline-isolation/SKILL.md`, `.cursor/skills/golang-quality/SKILL.md` (CONSTRAINT 16 durable AI dumps; CONSTRAINT 17 module isolation). Product-specific overlays (YouTube, sayings paths) may exist as a **project** skill — load both; do not invent a second job pattern.

---

## 1. Layout (per pipeline)

| Piece | Location | Purpose |
|-------|----------|---------|
| **Runner** | Injected `*runner.JobRunner` | `Generate`, `EvaluateWorkflow` |
| **types.go** | `internal/pipelines/<pipeline>/clients/` | Input structs: `ToMap()`, `EvaluationMap()`, `GetVersion()` |
| **{job}_client.go** | Same | Delegates to `r.Generate` / `r.EvaluateWorkflow` |
| **{job}_modules.go** | Same | Signatures, prompts, generator/evaluator config only |
| **signature_helpers.go** | Same | Field helpers for signatures |
| **evaluation_shared.go** | Same | Chained evaluator config, consolidator, shared score prompt |
| **register.go** | Same | Registers generators + evaluation workflows |
| **constants.go** | Same | Job keys, step names, field names |
| **Services** | `internal/pipelines/<pipeline>/services/` | Business logic; uses clients, persists versions |
| **Database** | `internal/pipelines/<pipeline>/database/` | **One versioned table per job** |

**Naming:** Singular job name: `topic_client.go` + `topic_modules.go`, not `topics_*`.

**One job, one table:** Do not merge multiple jobs' outputs into one table.

---

## 2. Add a new job (checklist)

- [ ] `XInput` in `types.go` with `ToMap()`, `EvaluationMap()`, `GetVersion()`.
- [ ] `XClient` with `GenerateX` and **`EvaluateX`** (always both).
- [ ] `{job}_modules.go`: generator config + `ChainedEvaluatorConfig` with `CriterionIDs`.
- [ ] `{job}_modules.go` input fields follow Prefix-cache layers (frozen instruction is not an input).
- [ ] Versioned table + repo with `CreateVersionAndSupersedeOlder`.
- [ ] Register generator **and** evaluation workflow in `register.go`.
- [ ] Service uses typed input; no duplicate runner logic.
- [ ] Refinement jobs: `strop/orchestration` — see `strop-orchestration` skill.
- [ ] Regenerate: explicit options type (`strop/regenerate.RegenerateOptions` or app alias).
- [ ] Full-vertical execution and data-flow diagram tracing domain inputs, model calls, Go parsing, intermediate structs, Go adapter blobs, and DSPy outputs (see §10).

---

## Prefix-cache layers

When providers bill cache reads, they reuse an unchanged prompt prefix from the first token forward. Order every `NewSignature` input slice by volatility, including extractors. JobRunner generators MUST declare `retrieved_guides` (empty when unused) and `version` (`1` when the job has no refinement).

1. Job-stable: form, locale, catalog, `content_type`.
2. Piece-stable: notes, transcript, `original_text`, `section_text`, then other piece context.
3. Walk-stable: `focus_section` / `composition_phase` / phase instructions / `locked_output`.
4. Call-volatile: `retrieved_guides`, then `previous_feedback` / `previous_output` / extractor `raw_feedback`.
5. `version` last.

Do not put timestamps, piece ids, notes, feedback, or version in the instruction. SetDemos stay after the instruction because dspy-go formatPrompt puts them there. Do not patch dspy-go. Persona, job rules, XML, and human-writing instructions belong in `CreateGeneratorModule`, not in per-call inputs.

---

## 3. Evaluators (chained + consolidation)

**Requirement:** Every generator job MUST have **chained** evaluators (feedback analysis → score generation) with **criteria**, then **consolidation**. No simple one-step evaluators.

**Shared signature:** `dspy.DefaultChainedEvaluatorSignature()` — do not redefine the envelope.

**Flow:** Chained evaluators → consolidation merges feedback from multiple evaluators.

**Criteria alignment:** The criterion set for a job = **union of `CriterionIDs`** from in-loop evaluators. Use the same set for generator guidance (if any), evaluators, and human review. Do not add review-only criteria that no evaluator scores.

**Empty `feedback`:** Contract violation — mandatory-field validation MUST fail so `RetryModuleInterceptor` re-runs; never inject synthetic checklist lines.

**Stages (optional):** An evaluator MAY work through named steps before it reports. Set `Stages` on its `ChainedEvaluatorRolePrompts`; the model writes one field per stage, in order, in one call, and then `faults`, one item per fault (`criterion_id | "quoted words" | problem`). Strop turns the faults into the `feedback` checklist, so scoring and consolidation do not change. No `Stages` keeps the single `feedback` field.

- MUST keep everything about a stage (`Name`, `Holds`, `Task`) in the evaluator's definition. MUST NOT branch on a stage or evaluator name in code.
- MUST NOT describe a stage field with words the parser reads as a list or a map ("list of", "array", "map", "dictionary"). Strop rejects it when the module is built.
- `FaultJudgeFactory` MAY add decision calls that keep or drop each fault. They run in order, before scoring, so a dropped fault cannot lower a score.
- Stage notes and dropped faults come back in `AggregatedEvaluation.AgentFindings`, for the record only. MUST NOT feed them to a generator or the consolidator.

CORRECT:
```go
Stages: []dspy.EvaluatorStage{
	{Name: "collect", Holds: "Sentences that may break a rule.", Task: "Copy and number each one. Judge nothing yet."},
	{Name: "dig", Holds: "What is wrong with each, and why.", Task: "Take each sentence in collect and give a verdict."},
},
```

PROHIBITED:
```go
if stage.Name == "dig" { feedback = notes[stage.Name] }
```

**A chat model as the decision model (optional):** Code that asks a decision model takes a `decide.SystemOneClient`. `facade.New(llm, facade.Options{})` is one with a chat model behind it, so a host MAY swap or compare models without changing the caller. `facade.Handler` serves the same thing over HTTP.

- MUST keep questions, criteria and cut-offs in the caller. The facade holds none.
- MUST pick the cut-off again for each model. A chat model writes its percentage down; it does not measure it.
- MUST NOT serve `facade.Handler` to callers the host does not trust. It checks no credentials.

CORRECT:
```go
client, err := facade.New(llm, facade.Options{})
backend, err := jev.NewBackend(client, criterionIDs, jev.Options{})
```

PROHIBITED:
```go
cutoff := 0.85 // set for a decision model, reused for a chat model
```

**AI cadence (reader-facing prose):** Jobs that emit human-readable explanatory prose (essay composition/polish, claims thoughts, video TL;DW, newsletter-like jobs) MUST attach `strop/evaluation/aicadence` via `dspy.AppendAICadenceEvaluator` and prefer a **cheap** model for that role through `CreateChainedEvaluatorsFromConfig` `roleProviders` — the same class of MUST as wiring `RetryModuleInterceptor`. Score only `no_aphorism_stack`. Do **not** copy cadence prompts into each `{job}_modules.go`. Do **not** attach on vernacular-aphorism jobs (sayings fluff/ideation) or structural extractors (chapters/speakers). Optional Go belt: `aicadence.HeuristicFeedback` plus product phrase banks.

**CONSTRAINT:** A check that decides what generated prose means MUST be a criterion on the chained evaluator. A check that counts words, matches an id, or requires a label MUST stay in Go. MUST NOT abort a job or cap its score from a substring or regex over generated prose before `Evaluate`. The optional AI cadence Go belt in this section is the only Go prose heuristic this skill allows.

- Enforcement: before adding a Go reject or score cap, name the sentence meaning it reads. If it reads meaning, add or reuse a `CriterionID` on that job's evaluator and do not add the Go gate.
- Violation: STOP, move the judgment onto a criterion, delete the prose substring gate, leave shape checks in Go.

CORRECT:
```text
Exclude line "any claim that the topic has already been shown" is scored by a criterion that asks whether the line drops the selected topic.
A candidate id outside the catalog is rejected in Go.
```

PROHIBITED:
```text
strings.Contains(excludeLine, topicTitle) returns an error before Evaluate.
The evaluator is asked whether a candidate id string equals a catalog id.
```

**Envelope vs inner keys:** `EvaluateWorkflow` builds `generator_input` / `generator_output` containers. Inner keys are **per job** — prompts and Go maps MUST agree.

| Item | Location (strop) |
|------|------------------|
| `DefaultChainedEvaluatorSignature` | `strop/dspy/chained_evaluator.go` |
| `ChainedEvaluatorConfig` | `strop/dspy/chained_evaluator_config.go` |
| `EvaluatorStage` | `strop/dspy/evaluator_stages.go` |
| `Fault`, `Judge`, `Findings` | `strop/evaluation/faults` |
| `facade.New`, `facade.Handler` | `strop/evaluation/scoring/jev/facade` |
| `CreateChainedEvaluatorsFromConfig` | `strop/dspy/factory/evaluator_factory.go` |
| `AppendAICadenceEvaluator` / `aicadence` | `strop/dspy/aicadence_append.go`, `strop/evaluation/aicadence` |
| `ConsolidatorPromptBuilder` | `strop/dspy/chained_evaluator.go` |
| Criterion prompt builders | `strop/evaluation/criteria/prompt_builder.go` |

Register product rubrics at container startup; strop ships portable process/quality rubrics only.

---

## 4. WithXMLFormatting in Create*

**Rule:** Apply **`dspy.WithXMLFormatting`** inside Create* functions, not at call sites.

| Module kind | Where |
|-------------|--------|
| Generators | `CreateGeneratorModule` (+ `SharedInstructions.GeneratorObjectiveRecitation`) |
| Chained evaluator | `CreateChainedEvaluatorModule` |
| Consolidator | `CreateDefaultConsolidatorModule` |

Optional **Persona** renders first in the instruction when non-empty.

---

## 5. Structured output (XML-first)

**Enforce:** Do not describe generator output as JSON inside XML tags. Use nested XML or repeated `<item>` for lists.

| Pattern | Rule |
|---------|------|
| Scalar | One XML tag per field; text content directly in tag |
| List | Description includes **"list of"** or **"array"**; repeated `<item>` children |
| Map | Description includes **"map"** or **"dictionary"** — NEVER **"object"** for maps |
| Robustness | Split into explicit top-level fields — no monolithic catch-all blob |

Parser details: `.cursor/skills/dspy-xml-structured-output/SKILL.md`.

---

## 6. Generator rationale (centralized)

**Single source:** `strop/dspy/signature_helpers.go`, `strop/dspy/constants.go` — do not paste long duplicate rationale prose into each `{job}_modules.go`.

| Helper | When |
|--------|------|
| `SharedInstructions.GeneratorObjectiveRecitation` | Appended by `CreateGeneratorModule` |
| `RationaleDescriptionWithContext(taskFocus)` | Default `rationale` field description |
| `RationaleDescriptionWithExtra(taskFocus, extra)` | Module-specific emit-order or length rules |

Contract: VOICE/MUST/ANTI_PATTERN first, then action-chain bullets (~5 lines unless job defines longer plan). Plain text only inside rationale.

Evaluators use `DefaultChainedEvaluatorSignature()` — they do **not** get generator objective recitation.

---

## 7. EvaluateWorkflow contract

```go
// Generate
r.Generate(ctx, jobKey, config, input.ToMap(), eventChan)

// Evaluate — always use EvaluationMap for evaluator envelope
r.EvaluateWorkflow(ctx, job, genInput, generatorOutput, eventChan)
```

Do not hand-build `generator_input` maps in services.

---

## 8. Durable TraceDir, module traces, and runreport (AI testing)

**CONSTRAINT:** When wiring `RLMConfig.TraceDir`, `dspy.AttachModuleTrace`, or `runreport.Config.Dir`, MUST point them at a durable work-story root that survives process exit. MUST NOT nest the only dump under an analysis/cache `MkdirTemp` that `defer os.RemoveAll` deletes.

- Enforcement: Pair every TraceDir / module-trace dir / runreport Dir with the cleanup path of its parent tree; confirm dumps outlive that cleanup; log or return the durable root.
- Violation: STOP, retarget dumps (or copy before cleanup), expose the path, re-check.

`InterceptorSetup` always attaches dspy-go `TracingInterceptor`. It is a no-op until the host calls `dspy.AttachModuleTrace` (puts a TraceSession on ctx). That dump is the CoT/Predict I/O story (inputs + outputs JSONL), sibling to RLM `TraceDir`.

CORRECT:
```go
workStory := opts.WorkStoryDir // durable; not teaching branch
rlmCfg.TraceDir = filepath.Join(workStory, "rlm-traces", task)
runReport.Dir = filepath.Join(workStory, "logs", "runs")
ctx, closeTrace, err := dspy.AttachModuleTrace(ctx, filepath.Join(workStory, "module-traces"), map[string]any{"job": "digest"})
defer func() { _ = closeTrace() }()
```

PROHIBITED:
```go
defer os.RemoveAll(analysisDir)
rlmCfg.TraceDir = filepath.Join(analysisDir, "rlm-traces", task)
```

OTEL / OpenInference spans remain required (golang-quality C15). They do not replace on-disk JSONL/JSON for local AI debugging (golang-quality C16).

When `RLMComplete` runs with TraceDir set, strop also appends `rlm_inputs.jsonl` in that directory with the **full** context and query (and later the final answer). Prefer that sidecar for fixtures: dspy-go's session metadata still truncates context to ~500 chars for display.

---

## 9. Isolate generators and evaluators before the chain

**CONSTRAINT:** When adding or changing a pipeline generator or evaluator, MUST capture Process inputs from `AttachModuleTrace` / TraceDir dumps and exercise that module alone (offline zip gates + env-gated live opt-in) before relying on a full JobRunner reseed. Discrete machine contracts MUST stay on structured signature fields.

- Enforcement: Host has `testdata` fixture + `LIVE_*` replay test (or documented offline-only rationale) for touched tasks.
- Violation: STOP, extract a module-trace span, add replay, re-check.

Full practice: `.cursor/skills/dspy-pipeline-isolation/SKILL.md` (golang-quality C17). Module-trace dumps from §8 are the fixture source for CoT; RLM fixtures prefer TraceDir/`rlm_inputs.jsonl`.

---

## 10. Pipeline execution and data-flow diagrams

**CONSTRAINT:** When implementing, changing, or explaining a strop pipeline, generator, or adapter, explanations and documentation MUST provide a vertical execution and data-flow diagram that traces every data-shape transition from domain input to DSPy output fields.

- Enforcement: Scan pipeline docs, PR descriptions, and explain passes; verify domain input, typed DSPy input (`GeneratorInput` / `ToMap`), `JobRunner.Generate`, adapter seam (`core.LLM` or equivalent), each upstream model call with raw response shape, Go parse or map step, intermediate domain struct, Go-constructed adapter text or XML payload, and DSPy-parsed signature fields are all named with their representation (struct, LLM blob, Go blob, `map[string]any`).
- Violation: STOP, list every intermediate representation, render the full vertical diagram, re-verify before claiming completion.

### Required diagram stages (in order)

1. **Domain input** — raw entity or message the job consumes.
2. **Typed DSPy input** — struct implementing `GeneratorInput` (`ToMap`, `GetVersion`).
3. **JobRunner boundary** — `runner.JobRunner` `Generate` with job key and `GenerationConfig`.
4. **Adapter seam** — custom `core.LLM.Generate` (or runner hook) that may ignore the DSPy prompt and call domain logic.
5. **Upstream model invocations** — one branch per model or service role:
   - raw response format (plain text, JSON string, score map, XML);
   - Go parsing step (`json.Unmarshal`, regex, mapper);
   - typed Go value produced.
6. **Intermediate domain result** — aggregated struct before adapter formatting.
7. **Go adapter payload** — key/value or XML text the adapter returns in `LLMResponse.Content` (label as **Go-produced**, not LLM-produced).
8. **DSPy output parsing** — signature fields extracted into the generator output map.

### Standard ASCII template

```text
Domain Input (e.g. raw message / entity)
  |
  v
Go creates typed DSPy input (GeneratorInput)
  field_1: <value>
  field_2: <value>
  |
  v
DSPy JobRunner
  |
  v
Go adapter: <AdapterName>.Generate(...) (core.LLM)
  |
  v
Underlying engine / service call
  |
  +--> Model 1 (e.g. judge / scorer)
  |      raw response (e.g. noul / choice text)
  |        |
  |        v
  |      Go parses / maps into:
  |        typed score / decision struct
  |
  +--> Model 2 (e.g. author / generator)
         raw response (e.g. JSON string blob)
           |
           v
         Go parses / unmarshals into:
           typed draft / entity struct
  |
  v
Go receives structured domain result (e.g. Result struct)
  |
  v
Go creates adapter text payload (Go-produced key/value or XML):
  key_1:
  <value>
  key_2:
  <value>
  |
  v
DSPy parses that blob into fixed signature output fields
  output_field_1
  output_field_2
```

CORRECT:

```text
Author LLM returns JSON text -> Go unmarshals into DraftOut -> Go formatOperateContent writes term_id:/label: lines -> DSPy maps to signature fields.
```

PROHIBITED:

```text
Raw message -> classify -> term_id=scheduling
# black-box: no JobRunner, no adapter, no LLM vs Go blob distinction, no intermediate struct
```

**CONSTRAINT:** Diagrams MUST NOT collapse multiple model calls into one box, MUST NOT omit whether a blob was LLM-produced or Go-produced, and MUST NOT jump from domain input to DSPy output fields without intermediate structs when an adapter or parser exists.

- Enforcement: Count model branches and representation changes; each MUST appear on the diagram.
- Violation: STOP, expand the diagram, re-check.
