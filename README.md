# Structured Vibe

A local-first methodology and toolchain for structuring AI-assisted software
development.

Structured Vibe combines durable work definitions, reusable skills, model
capability guidance, and independent verification so AI-assisted development
can be deliberate without becoming ceremony-heavy.

At a high level:

- **Beads say what.** A bead is a coherent unit of work with acceptance
  criteria, constraints, and a specification reference.
- **Skills say how.** A skill is reusable procedural knowledge that composes
  into execution.
- **Structured Vibe prepares and advises.** It resolves project state, derives
  execution requirements, and provides the host with durable workflow
  artifacts.
- **The host executes.** The host loads skills, runs models, executes tools,
  and owns session mechanics.
- **Verification checks the result.** Non-trivial changes are independently
  checked before work is considered complete.

Structured Vibe is **not an agent harness**. It complements one.

See [Product Principles](docs/PRINCIPLES.md) for the durable design philosophy
behind the workflow and [Roadmap](docs/ROADMAP.md) for planned capabilities.

---

## Status

Early development. The supported harnesses are OpenCode and Claude Code.

---

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/mwenkdev/structured-vibe/main/scripts/install.sh | sh
```

The installer verifies the published checksum of the release artifact. A
mismatch is a hard failure with no override.

Manual installation works too: download the archive for your platform from
[releases](https://github.com/mwenkdev/structured-vibe/releases), verify it
against `checksums.txt`, and place the binary on your `PATH` with the managed
payload in your OS configuration directory under `svibe/`.

To update, rerun the installer, then run `svibe admin update` to refresh the
installed harness integrations. Each repository keeps its published copy of the
skills until you run `svibe sync` there.

---

## Getting started

Set up the harness you use. A repository can use both.

### OpenCode

```bash
svibe admin setup opencode           # install the plugin (once per machine)

cd your-repo
svibe init --add-harness opencode    # create the project pack and register it
svibe sync                           # publish the resolved skills
```

Then restart OpenCode. It reads skills once at startup and does not reload
them, so restart it after every later `svibe sync` too.

### Claude Code

```bash
svibe admin setup claude-code        # install the user-level hooks (once per machine)

cd your-repo
svibe init --add-harness claude-code # create the project pack, publish, and register it
```

Run them in this order: `init` publishes the skills, which needs the hooks to
be installed. It registers them through the `claude` command.

Then start a new interactive Claude Code session in the repository and trust
the workspace when asked. Claude Code does not load the skills before that.
They are namespaced, so `sv-plan` is `svibe:sv-plan`, typed as
`/svibe:sv-plan`.

After changing a skill, run `svibe sync`. The next session picks it up, or the
current one after `/reload-plugins`.

### Teammates and other machines

`svibe init` records the choice as `harnesses:` in
`.structured-vibe/structured-vibe.yaml`, which you commit. The published
skills and the Claude Code registration are local to each clone. In a fresh
clone:

1. Run `svibe admin setup <harness>` for every harness listed in `harnesses:`,
   even one you do not use yourself, unless that machine already has it.
   `svibe sync` publishes nothing while one is missing.
2. Run `svibe init`, then `svibe sync`.

### Core skills

The seven core workflow skills become available to your agent:

| Skill | Purpose |
| --- | --- |
| `sv-plan` | Turn an idea and artifacts into a high-level specification |
| `sv-review` | Independently challenge a specification, with a bounded finding budget |
| `sv-beads` | Compile an approved specification into a `bd` dependency graph |
| `sv-finalize` | Prepare one ready bead against current `HEAD` and compute its capability floor |
| `sv-execute` | Implement a finalized bead using the selected skills |
| `sv-verify` | Independently check that the implementation satisfies the bead |
| `sv-progress` | Report deterministic execution progress for a bead subtree |

---

## Commands

`svibe` is infrastructure. It deliberately exposes no workflow commands such as
`plan` or `execute`; the workflow runs in the host through skills.

```text
svibe init                     create the project pack in the current repository
  --add-harness <harness>      use a harness in this repository
  --remove-harness <harness>   stop using a harness in this repository
svibe validate [<pack-path>]   validate the active environment, or one pack
svibe resolve                  show the resolved skill set and its provenance
svibe sync                     publish the resolved snapshot for each harness
svibe status                   report whether generated output is current
svibe progress <bead-id>       report execution progress for a bead subtree
svibe advise --skill --model   compare a skill's capability recommendation to a model
svibe admin setup <harness>    install a harness integration on this machine
svibe admin update [<harness>] update installed harness integrations
svibe admin remove <harness>   remove a harness integration from this machine
svibe version                  print the svibe version
```

`<harness>` is `opencode` or `claude-code`.

Every command accepts `--json`, which emits a stable envelope on stdout:

```json
{ "ok": true, "warnings": [], "errors": [], "result": {} }
```

Human-readable diagnostics go to stderr, so `--json` output stays parseable.

---

## How skills resolve

Skills come from packs, which occupy ordered scopes:

```text
core < user < project
```

A higher scope **replaces** a lower definition of the same skill ID
completely. There is no inheritance and no merging. Two definitions of the
same skill ID in the same scope is a hard error: Structured Vibe never
resolves that by filesystem order, alphabetical order, or last-write-wins.

```text
<os-config-dir>/svibe/         core pack, user packs, model registry
<git-root>/.structured-vibe/   project pack and generated output
```

`svibe sync` copies the winning skill directories into a snapshot the host
loads natively. The snapshot is disposable build output; do not edit it.

---

## Capability tiers

Skills may declare a minimum driver tier:

```yaml
---
name: kubernetes-change
description: Use when changing production Kubernetes resources.
minimum_driver_tier: B
---
```

| Tier | Use for |
| --- | --- |
| A | Ambiguous product design, architecture, difficult tradeoffs, adversarial review |
| B | Decomposition, finalization, complex implementation, difficult debugging |
| C | Well-specified implementation, mechanical refactors, test scaffolding |

Tiers are **advisory**. When a loaded skill recommends more capability than the
active model provides, the harness integration shows you a warning and
continues. It never blocks execution and never injects the warning into model
context.

A model the registry cannot map is `unknown`, which is a state rather than a
tier, and it also warns.

---

## Removing a harness

To stop using a harness in one repository:

```bash
svibe init --remove-harness claude-code
```

This removes it from `harnesses:` and cleans up its registration and published
skills. Removing the last harness leaves `harnesses: []`, so the repository
stays off until you explicitly add a harness again. Other repositories are
unaffected.

To remove the integration from the machine:

```bash
svibe admin remove claude-code
```

This affects every repository: none of them shows capability warnings for that
harness, and `svibe sync` fails where it is still declared, until you run
`svibe admin setup` again. Both commands work the same way for `opencode`.

---

## Troubleshooting

Start with `svibe status`. It reports each harness's snapshot, integration, and
registration, and most of its warnings name the command that fixes them.

| Message or symptom | What to do |
| --- | --- |
| `no harness configured` (`harness.none-configured`) | The repository declares no harness. Run `svibe init --add-harness <harness>`. |
| `this project uses OpenCode but does not record it` (`harness.migration-needed`) | The project predates `harnesses:`. It keeps working; run `svibe init` to record `harnesses: [opencode]`. |
| `integration is not installed` (`hostint.missing`) | Run `svibe admin setup <harness>`, then the failed command again. |
| `the Claude Code plugin is not registered because its snapshot is not published` | Run `svibe sync`, then `svibe init`. |
| `hooks are not current` (`status.claude-code.hooks-stale`) | The `svibe` binary moved, or a new release changed the hooks. Run `svibe admin update`. |
| `cannot edit Claude Code settings` or `cannot read Claude Code settings` | svibe cannot read or parse your user-level `~/.claude/settings.json` and left it unchanged. The message says why; fix the file, then run the same command again. |
| Claude Code does not list the `svibe:` skills | Start a new session and trust the workspace. If `svibe status` shows `registered: false`, run `svibe init`. |
| OpenCode does not show new or changed skills | Run `svibe sync`, then restart OpenCode. |

The exact rules are in
[Claude Code host integration](docs/specs/claude-code-host-integration.md)
(harness selection and migration in D1, removal in D4 and D12) and
[Architecture](docs/specs/architecture.md) section 12.

---

## Documentation

- [`docs/ROADMAP.md`](docs/ROADMAP.md) — planned product capabilities; roadmap items are
  candidates for Beads epics, not release commitments
- [`docs/PRINCIPLES.md`](docs/PRINCIPLES.md) — durable product and workflow
  principles
- [`docs/specs/structured-vibe-spec.md`](docs/specs/structured-vibe-spec.md) —
  product and workflow intent
- [`docs/specs/architecture.md`](docs/specs/architecture.md) — architectural
  constraints and invariants
- [`docs/specs/claude-code-host-integration.md`](docs/specs/claude-code-host-integration.md) —
  multiple harnesses per project and the Claude Code integration
- [`docs/specs/releasing.md`](docs/specs/releasing.md) — release mechanics

---

## Development

Requires Go and Node. Node builds the OpenCode integration, which is part of
the managed runtime payload.

```bash
make check          # gofmt, vet, lint, test
make plugin         # build the OpenCode integration
make install-dev    # build a complete local installation under .dev/
make dist VERSION=x # build release archives
```

Run the development binary against its local payload:

```bash
SVIBE_CONFIG_HOME="$PWD/.dev/svibe" ./bin/svibe status
```

**Editing `core/` does not affect your own session.** The core pack is managed
runtime payload owned by the installed release, so `svibe` resolves it from
your config root, not from this working tree. Changes to `core/skills/` ship in
the next release. To exercise them locally, run `make install-dev` and point
`SVIBE_CONFIG_HOME` at `.dev/svibe` as above.

Generated files must not be hand-edited. `make generate-check` fails if
generated output has drifted.

---

## License

[MIT](LICENSE)
