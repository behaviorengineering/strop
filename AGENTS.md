# Agents

This module is a Go library for tempering LLM outputs (evaluate, refine, gate). Humans read [README.md](README.md).

**Load these skills before you wire pipelines, orchestration loops, or human review on strop:**

1. [.agents/skills/README.md](.agents/skills/README.md) (index)
2. [.agents/skills/strop-pipeline-pattern/SKILL.md](.agents/skills/strop-pipeline-pattern/SKILL.md) (JobRunner, clients, modules, evaluators)
3. [.agents/skills/strop-orchestration/SKILL.md](.agents/skills/strop-orchestration/SKILL.md) (refinement and composition loops)
4. [.agents/skills/strop-human-review/SKILL.md](.agents/skills/strop-human-review/SKILL.md) (Gate, reviewflow ports)
5. [.agents/skills/openai-batch/SKILL.md](.agents/skills/openai-batch/SKILL.md) (RLM `QueryBatched` → OpenAI Batch, PreferBatch defaults)

Cross-product DSPy-Go practice (`dspy-*` skills) lives in the host's shared cursor-packs, not in this module.

## Where agents find the skills

Skills live in [.agents/skills/](.agents/skills/). Cursor and Codex read that folder themselves, and Claude Code finds each skill through a link in `.claude/skills/` that each computer makes for itself. Git doesn't track those links. A project that uses strop as a dependency links them once with [.agents/BOOTSTRAP.md](.agents/BOOTSTRAP.md).

Resolve the module root when strop is only a Go dependency:

```bash
go list -m -f '{{.Dir}}' github.com/behaviorengineering/strop
```

## Package layout

- Public API lives under `pkg/<domain>` (dspy, orchestration, humanreview, …).
- MUST NOT scatter new public packages at the module root.


MUST keep host links pointing at this module's `.agents/skills/` tree. MUST NOT copy skill bodies into the host unless links fail and the user approves.

## SonarCloud

This repository is scanned by SonarCloud. The SonarCloud organization is `behaviorengineering`. The project key is `behaviorengineering_strop`.

SonarCloud uses Autoscan (automatic analysis) on `main` and on pull requests. The quality gate requires new-code security rating A.

This repository has no `providers/switchyard` submodule, so the Switchyard `sonar.exclusions` entry does not apply.
