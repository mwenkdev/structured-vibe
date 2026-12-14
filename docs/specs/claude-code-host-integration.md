# Specification: Claude Code Host Integration

Bead: `sv-bj8` (spec task `sv-bj8.2`; probe evidence in `sv-bj8.1`)
Status: revision 5 — review rounds 1, 3 and 4 (R-01..R-18) and human rounds (H-01..H-08) addressed; approved by the human 2026-12-11; ready for sv-beads
Roadmap: `docs/ROADMAP.md` "Additional host integrations" (`sv-sc7`)

## Purpose

Make Claude Code a supported Structured Vibe host alongside OpenCode.

A developer working in Claude Code should get the same two things an OpenCode
user gets today:

- the resolved skill set loads through the host's native skill mechanism;
- loading a skill under a model below its `minimum_driver_tier`, or under an
  unknown model, produces a human-visible, non-blocking warning.

Structured Vibe still resolves, validates, materializes, and advises; Claude
Code still loads skills, runs models, and executes tools (`architecture.md`
section 1). This is a second adapter, not a change in what svibe is.

**Terminology.** This spec and `architecture.md` keep the word *host* for
what svibe integrates with. User-facing configuration names that same thing
from the user's point of view: the external agent *harness* being integrated
(H-01). Hence the manifest field `harnesses:` and the init flags
`--add-harness` and `--remove-harness`. svibe itself is not a harness
(`PRINCIPLES.md`), and nothing outside these user-facing names is renamed.

## Scope

### Included

- A per-project `harnesses:` declaration selecting which host snapshots
  `svibe sync` publishes and verifies, edited with `svibe init --add-harness`
  and `--remove-harness`.
- Explicit deactivation of a harness for a project (`--remove-harness`) and
  of a machine-level integration (`svibe admin remove <host>`).
- A Claude Code snapshot published by `svibe sync` as a local Claude Code
  plugin inside the repository's generated output.
- Per-machine registration of that plugin by `svibe init`, through the
  `claude` CLI.
- User-level Claude Code hooks installed by `svibe admin setup claude-code`
  and refreshed by `svibe admin update`.
- A `svibe hook claude-code` subcommand that the hooks invoke, which observes
  skill loads and the active model and emits capability warnings.
- A multi-host sync that is all-or-nothing up to publication and atomic per
  host at publication.
- Claude Code model identifier spellings in the canonical registry.
- `svibe status` reporting per declared host.
- Amendments to `architecture.md` (see Architecture amendments).

### Explicitly excluded

- **Host workflow commands on Claude Code.** `sv-e85` stays OpenCode-scoped
  and withheld. Claude Code documents literal, non-re-expanded `$ARGUMENTS`
  substitution, which may make it the first host that satisfies `sv-e85` D5;
  evaluating that is separate work.
- **Claude Code outside a Git repository.** Plugin registration is anchored
  to a project; outside Git, sync behaves exactly as today (OpenCode
  fallback snapshot only).
- **Adapter-contributed model aliases** (`sv-7mk`). Claude Code spellings go
  into the central registry under the existing exact-match rule.
- **Collision scanning for Claude Code.** Plugin skills are namespaced
  (`svibe:<skill>`) and cannot collide with user or project skills, so the
  OpenCode-specific `internal/hostskills` scan is not extended.
- **Automatic cleanup when a repository is moved or deleted.** Re-running
  `svibe init` repairs a moved repository. A stale global marketplace entry
  left by a deleted repository is harmless and removable with `claude plugin
  marketplace remove`. Deliberate removal is in scope (D12).
- **Release pipeline changes.** No new shipped artifact is introduced (see
  D7), so `release.yml`, the managed manifest, and `docs/specs/releasing.md`
  are untouched.
- **Codex or any other host.**

## Probe evidence this spec relies on

From `sv-bj8.1` and the review follow-up probe (Claude Code 2.1.318,
Anthropic API). Each item is cited by the decisions below.

- **E1** Model-invoked skill loads fire `PreToolUse`/`PostToolUse` with
  `tool_name: "Skill"` and `tool_input.skill`; plugin skills arrive as
  `svibe:<skill>`. A user-typed `/skill` fires only `UserPromptExpansion`
  (`expansion_type: "slash_command"`, `command_name`, `command_args`,
  `command_source`). A user-typed plugin skill reports
  `command_name: "svibe:<skill>"` and `command_source: "plugin"`.
- **E2** A hook's `systemMessage` is shown to the human and is not seen by
  the model. This was confirmed in three places:
  - headless `PreToolUse`;
  - an interactive TUI session for `PostToolUse(Skill)`, rendered as
    "PostToolUse:Skill says: …";
  - an interactive TUI session for `UserPromptExpansion`, rendered as
    "UserPromptExpansion says: …".

  In both interactive cases the model, asked to quote the canary text,
  answered that none existed.
- **E3** Interactive `SessionStart` carries `model`; `/model` fires
  `PreModelSwitch`/`PostModelSwitch` with `from_model`/`to_model`. Headless
  `-p` omits `SessionStart.model`, and `--resume --model` fires no switch
  hook.
- **E4** The transcript's last assistant `message.model` is stale at
  `PreToolUse` (it reflects the previous turn). It is stale at `PostToolUse`
  too: probed again on 2026-12-12 (sv-bj8.10, 5 of 5 runs), the assistant
  record holding the `Skill` call was not yet in the transcript when the hook
  started and appeared 57–104 ms later. In a resumed session under sonnet the
  last record at hook time was the previous turn's haiku. The record carrying
  the call is identified by the `tool_use` block whose `id` equals the
  payload's `tool_use_id`.
- **E5** A plugin from a local `directory` marketplace with a relative
  `./plugin` source loads in place: edits are visible in the next session
  without `claude plugin update`.
- **E6** Project settings alone do not load the plugin; `claude plugin
  marketplace add` + `claude plugin install` is required per machine, and the
  CLI stores an absolute path. Install state lives in
  `~/.claude/plugins/installed_plugins.json`, keyed by project path.
- **E7** Interactive sessions run project plugins and hooks only after
  workspace trust.
- **E8** Claude Code reports bare model IDs (`claude-sonnet-5-5`); the
  registry contains only `provider/id` aliases and no 5.5 identities.
- **E9** `marketplace add --scope local` writes `extraKnownMarketplaces` and
  `enabledPlugins` to `<repo>/.claude/settings.local.json`, but marketplace
  *names* are machine-global in `~/.claude/plugins/known_marketplaces.json`.
  When a second repository added a marketplace with the same name, the CLI
  repointed it, and the first repository's sessions then silently loaded the
  second repository's skills. Distinct per-repository marketplace names, each
  containing a plugin named `svibe`, stayed isolated, and both kept the
  `svibe:<skill>` namespace.
- **E10** Claude Code does not add `.claude/settings.local.json` to a
  repository's `.gitignore`. On the probe machine it was ignored only through
  a user-global git ignore file.
- **E11** In the round-2 follow-up probe, `claude plugin uninstall
  svibe@<name> --scope local` removed the `enabledPlugins` entry from
  `.claude/settings.local.json` and the machine install record. `claude
  plugin marketplace remove <name>` without `--scope` ("omit to remove it
  from every scope") then removed both the local `extraKnownMarketplaces`
  entry and the machine-global `known_marketplaces.json` entry. Unrelated
  keys in `settings.local.json` were preserved; only empty `{}` objects
  remained.

## Decisions

### D1 — Harnesses are declared per project

The project pack manifest `.structured-vibe/structured-vibe.yaml` gains an
optional `harnesses:` list. Valid entries: `opencode`, `claude-code`.

```yaml
name: my-project
version: 0.1.0
harnesses: [opencode, claude-code]
```

**Effective harnesses (H-08).** Inside a Git repository, a project's
effective harness list is:

1. the `harnesses:` list, when present; `[]` means none and suppresses
   legacy detection;
2. otherwise `[opencode]`, when there is **legacy OpenCode evidence**:
   - `opencode.json` lists the svibe snapshot path in `skills.paths`, or
   - a published OpenCode snapshot exists, meaning its swap unit `skills/`
     exists (R-11);
3. otherwise **none**. Every project command fails with the error
   `harness.none-configured`: "no harness configured; run `svibe init
   --add-harness <name>`". This covers `sync`, `status`, `resolve`,
   `validate`, and `advise`. The same rule applies when the repository has no
   project pack at all, so a Git repository that never ran `svibe init` gets
   this error from `sync` instead of an implicit OpenCode publish.

Commands that do not act on a project's harnesses are exempt and always run:

- `init`, because it is how a harness gets configured;
- `admin`, `version`, and help;
- `svibe hook claude-code`, which must always exit 0 silently (D5).

Outside Git there is no project, and the existing user-level fallback is
unchanged.

`svibe sync` publishes and hard-verifies exactly the effective harnesses
(`architecture.md` 13.4 applies per host; publication per D10). Every
existing OpenCode repository has the evidence, so it keeps working exactly
as today.

**`svibe init` flags (H-02, H-03).**

- `--add-harness <name>` and `--remove-harness <name>` are repeatable and
  edit the declared list.
- **Legacy migration (H-06).** Every `svibe init` run, with or without
  flags, first checks for a legacy OpenCode project: there is no
  `harnesses:` line, because the manifest lacks it or does not exist yet,
  and there is legacy OpenCode evidence. This includes a first `init` in a
  repository whose committed `opencode.json` already lists the svibe
  snapshot path (R-13).
  - For such a project, init writes `harnesses: [opencode]` before applying
    any flags, using the same byte-preserving edit.
  - Init reports the migration in its output (`migrated: true` in JSON).
  - The migration is idempotent: once the line exists, it never runs again.

  As a result, `svibe init --add-harness claude-code` on an existing OpenCode
  project yields `[opencode, claude-code]`. Nothing that was in use is
  silently dropped.
- **No list and no legacy integration.** Editing starts from an empty list.
  On a new project, `svibe init --add-harness claude-code` yields
  `[claude-code]`.
- **Only init migrates; sync and status detect (H-07).** `sync` and `status`
  never write the manifest. Both run the same legacy check as init, and when
  it matches they emit a warning diagnostic (`harness.migration-needed`)
  telling the human to run `svibe init` to record `harnesses: [opencode]`.
  The warning never fails the command: sync still publishes under the
  evidence-based `[opencode]` default, so an unmigrated project keeps
  working.
- Naming a harness in both flags is a usage error.
- Removing a harness deactivates it (D12); it does not just delete it from
  the list.
- **Removing the last harness (sv-5t7)** writes `harnesses: []` and attempts
  deactivation. This is the explicit off state: leftover OpenCode registration
  or snapshot files cannot trigger legacy migration or publication, even if
  cleanup fails. No-flag init leaves the empty list alone. Project commands
  return `harness.none-configured` until `svibe init --add-harness` runs.

**Initialization with no flag.**

- If the project has a `harnesses:` line, after any legacy migration, init
  edits nothing.
- Otherwise init picks one and writes it explicitly:
  - `opencode`, if the `opencode` executable is on `PATH`;
  - else `claude-code`, if the `claude` executable is on `PATH`;
  - else no line. Init still creates the pack, but warns that no supported
    harness was found and to re-run with `--add-harness`. Until then, other
    commands fail with `harness.none-configured`.

The no-flag case writes the detected harness into the manifest rather than
leaving it implicit. This makes the choice visible and stops it from
depending on the machine where `sync` later runs.

**Manifest editing (R-10).** Init edits only the `harnesses:` field, by
replacing it or inserting it inside the YAML document, and preserves every
other byte of the file. If init cannot make the edit in place, it refuses
and tells the human the line to write.

**Validation.**

- `harnesses:` is valid only in the project pack. In core or user pack
  manifests it is a validation error, so it cannot become a hidden user-wide
  setting.
- Duplicate or unknown entries are validation errors.
- An empty list explicitly disables all harnesses. A null value is invalid.

**Fingerprint.** `harnesses:` does not enter the resolution fingerprint: it
changes where output goes, not which skills win. The fingerprint hashes pack
identity rather than manifest bytes, so adding the field does not mark
existing snapshots stale. Each host snapshot keeps its own state file, so
freshness stays per host.

**Outside Git** there is no project manifest; sync publishes the OpenCode
fallback snapshot as today.

**Alternatives considered.** *Auto-detect registrations* — rejected: what
sync publishes and fails on would depend on ambient host files. *Always
publish every host* — rejected: drops the 13.4 guarantee that a declared host
is actually usable. *A separate project config file* — rejected as a new
surface; the project manifest is already the project's single svibe file.

**Cost.** This adds the first non-metadata field to a pack manifest, amending
`architecture.md` 7.3. PATH detection in the no-flag case is a one-time
convenience at init. Sync never auto-detects. Older svibe releases ignore unknown manifest fields
(`yaml.Unmarshal` without strict field checking), so a newer manifest does not
break an older CLI; it just publishes OpenCode only.

### D2 — The Claude Code snapshot is a local plugin marketplace

For `claude-code`, sync publishes:

```text
<git-root>/.structured-vibe/generated/claude-code/
├── .svibe-sync.json                    # sync state (outside the swap unit)
└── marketplace/                        # swap unit (D10)
    ├── .claude-plugin/marketplace.json # marketplace <name> (D3)
    └── plugin/
        ├── .claude-plugin/plugin.json  # plugin "svibe", version = svibe version
        └── skills/<skill>/...          # complete winning skill directories
```

- The marketplace lists one plugin with relative source `./plugin`, which
  loads in place (E5). Re-running sync is visible to the next Claude Code
  session, or to the current one after `/reload-plugins`.
- Skills surface as `svibe:<skill>`, e.g. `/svibe:sv-plan`.
- `marketplace/` is the unit swapped into place (D10). The state file stays
  beside it, as it does for OpenCode today.
- `.gitignore` already excludes `.structured-vibe/generated/`.
- The generated `plugin.json` description notes that the skills are invoked
  as `svibe:<name>`, because core skills cross-reference each other by bare
  name (Q2). Skill text is never rewritten per host.

**Alternatives considered.** *Write skills into `.claude/skills/`* —
rejected: that directory is user-owned (this repository already keeps
`roadmap-sync` there), and OpenCode also scans it, so OpenCode users would
load every skill twice. *Commit the plugin registration to
`.claude/settings.json`* — rejected: the CLI stores an absolute path and
install state is per machine (E6).

### D3 — `svibe init` registers the plugin through the `claude` CLI

When the project declares `claude-code`, `svibe init` registers the plugin
for this machine at Claude Code's **local** scope (E9):

```text
claude plugin marketplace add <abs snapshot dir>/marketplace --scope local
claude plugin install svibe@<name> --scope local
```

- **Per-repository marketplace name (R-02, E9).** The name is
  `structured-vibe-<pack-name>-<h>`, where `<h>` is the first 8 hex digits of
  SHA-256 over the absolute marketplace directory path. Marketplace names are
  machine-global, so a shared name would let one repository silently load
  another's skills. The path hash also separates two clones of the same
  project, which share a pack name. The plugin name stays `svibe`, so the
  skill namespace is unchanged. Moving a repository changes the name, and
  re-running init registers the new one.
- svibe uses the host's supported CLI and never writes
  `~/.claude/plugins/*` or Claude settings files for registration.
- **Gitignore (E10).** If `git check-ignore` does not already report
  `.claude/settings.local.json` as ignored, init adds it to the repository's
  `.gitignore`, the same way it already adds `generated/`. The file holds
  machine-specific absolute paths.
- **Ordering.** Registration needs the marketplace directory to exist. If the
  Claude Code snapshot has not been published yet, `init` runs the normal sync
  transaction first. If that sync fails, init still succeeds at pack creation.
  It reports registration as pending, names the integration or step that
  blocked it (typically a missing `svibe admin setup <host>`), and prints the
  follow-up. The documented first-run order is `svibe admin setup
  claude-code` → `svibe init --add-harness claude-code` (Q4).
- Re-running `svibe init` repairs registration, matching how it already
  repairs OpenCode's `skills.paths` today.
- If `claude` is not on `PATH`, or either command fails, init emits a warning
  containing the exact commands for the human to run. It does not fail pack
  creation.
- **Host-specific init steps run only for declared hosts (R-01).** For
  OpenCode these are `RegisterSnapshotPath` and
  `CheckGlobalSkillsPathsShadowed`; for Claude Code, plugin registration. A
  Claude-Code-only project gets no `opencode.json`.
- **Ownership rule (R-15).** A marketplace entry in this repository's
  `.claude/settings.local.json` is svibe-owned when:
  - its name has the prefix `structured-vibe-`, and
  - its `source.path` ends with
    `.structured-vibe/generated/claude-code/marketplace`, under any parent
    directory and with any hash.

  The parent directory is deliberately not checked. The file is local to
  this repository, so its entries are this repository's registrations, and
  after a repository move they still name the old absolute path (human
  decision 2026-12-12, sv-bj8.9).

  A plugin entry is svibe-owned when its key is `svibe@<such a name>`. Status,
  drift detection, and D12 removal all use this one rule. That includes
  entries with a stale hash from before a repository move, which removal
  therefore also cleans up.
- `svibe status` checks registration by reading `.claude/settings.local.json`
  and querying `claude plugin list --json`. The *current* name must point at
  this repository's marketplace directory, `enabledPlugins["svibe@<name>"]`
  must be true, and the CLI must list a local-scope installation for this
  repository. Init makes the same check before skipping installation, so it
  can repair an install record that was lost while local settings survived.
  Other svibe-owned entries are reported as stale registrations. Missing,
  mismatched, unverifiable, or stale registration is a status warning, not a
  sync failure, mirroring OpenCode's `skills.paths` registration.
- svibe tells the human that a new interactive session must trust the
  workspace before the plugin loads (E7).

**Alternatives considered.** *Print the commands only* — rejected by the
human (2026-12-11) in favor of doing the supported step automatically.
*Register at the end of `svibe sync`* — rejected: sync would then mutate host
configuration, which 13.4 reserves for one-time setup. *A fixed marketplace
name* — rejected by E9.

### D4 — Hooks are user-level and installed by `svibe admin setup claude-code`

This mirrors 12.2 for OpenCode: the integration is generic user-scope
infrastructure, and per-project behavior comes from the repository.

`svibe admin setup claude-code` merges svibe-owned hook entries into
`~/.claude/settings.json` for these events:

| Event | Matcher | Purpose |
|---|---|---|
| `SessionStart` | (all) | seed the session's model (E3) |
| `PostModelSwitch` | (all) | track `/model` changes (E3) |
| `UserPromptExpansion` | (all) | user-typed `/svibe:<skill>` (E1, E2) |
| `PostToolUse` | `Skill` | model-invoked skill loads (E1, E2, E4) |

- **Command form (R-07).** Each entry's command is
  `"<absolute path of svibe>" hook claude-code`. The executable path is
  double-quoted with shell metacharacters escaped and uses forward slashes
  on Windows, so the default Bash shell passes it literally.
- **Ownership (R-07).** An entry is svibe-owned when its command parses as a
  double-quoted (or bare) first token whose basename is `svibe` or
  `svibe.exe`, followed by exactly `hook claude-code`. Setup and update add,
  replace, or remove only svibe-owned entries. Every other key and hook entry
  in the file is preserved.
- **Safety.** The file is read, merged in memory, and written through a
  temporary file and rename, so it is never left half-written. If it does not
  parse as JSON, svibe refuses to edit it and prints the entries to add by
  hand, the same stance `RegisterSnapshotPath` takes for `opencode.json`.
  Key order may change on rewrite. Comments are not a concern because the
  file is strict JSON.
- **Location and executable (sv-bj8.11).** The file is
  `$CLAUDE_CONFIG_DIR/settings.json` when Claude Code's `CLAUDE_CONFIG_DIR`
  is set, since that is where Claude Code reads it, and
  `~/.claude/settings.json` otherwise. A settings file that is a symlink is
  written through to its target, so a dotfiles link survives. A missing
  target file is created, but not a missing directory leading to it: that is
  an error, and the link stays (sv-bj8.17). Setup refuses to run from an
  executable whose basename is not `svibe` or `svibe.exe`, because it could
  not recognize the entries it wrote as its own.
- **Update.** `svibe admin update` (all hosts, or `claude-code`) rewrites
  svibe-owned entries to the current binary path and event set. "Installed
  and current" means the svibe-owned entries exactly equal the desired set.
  For every host, named or not, update skips an integration that is not
  installed and points to `svibe admin setup <host>`; it never installs one
  (sv-bj8.15). An integration svibe cannot check is an error, not reported as
  not installed; a settings file it cannot read or parse is refused as under
  Safety.
- **Verification.** Sync hard-fails for a project declaring `claude-code`
  when the svibe-owned entries are missing (13.4). Status warns when they are
  missing or not current.
- **Removal (H-04).** `svibe admin remove claude-code` deletes exactly the
  svibe-owned entries, using the same ownership rule and the same safe-write
  path, and leaves everything else in the file untouched. `svibe admin remove
  opencode` deletes the installed `svibe.js` plugin file and nothing else.
  Removal is machine-wide: every repository on the machine loses capability
  warnings for that host until `admin setup` is re-run, and the command says
  so. It does not touch any project's registration or snapshot; that is D12's
  job. Removing an integration that is not installed is a no-op success.

**Why `PostToolUse`, not `PreToolUse`.** The warning is advisory and never
blocks (11.4), so emitting it as the skill finishes loading costs nothing.
`PostToolUse` carries the `tool_use_id` of the call, so the hook can wait
briefly for the transcript record of the model that actually issued it (E4,
D5.5).

**Alternatives considered.** *Ship the hooks inside the snapshot plugin* —
rejected by the human (2026-12-11) in favor of the established user-scope
integration model. That choice keeps the hooks out of per-repo generated
output, at the cost of svibe editing the user's Claude settings file.

### D5 — `svibe hook claude-code` is the integration's only logic

A single subcommand reads one hook payload from stdin and dispatches on
`hook_event_name`. Claude Code event parsing lives in `internal/hostint`.
Advice reuses the existing `advise` decision logic in process, so
canonicalization, tier lookup, and warning text stay owned exactly where
they are today (12.4).

Behavior:

1. **Never disrupt the host.** Always exit 0. Write nothing to stdout except
   a single `{"systemMessage": "..."}` object when warning. Swallow every
   error; svibe being misconfigured must never break a Claude Code session.
2. **Stay cheap and silent elsewhere.** The hooks fire in every Claude Code
   session on the machine. If `cwd` is not in a Git project whose manifest
   declares `claude-code`, return immediately without writing state.
3. **Model tracking.** `SessionStart.model` and `PostModelSwitch.to_model`
   are recorded in per-session state (D6).
4. **Skill identification (Q1, E1).** Act on a skill from either source:
   - `PostToolUse` with `tool_name == "Skill"`: take `tool_input.skill`
     when it starts with `svibe:`;
   - `UserPromptExpansion` with `expansion_type == "slash_command"`: take
     `command_name` when it starts with `svibe:` and `command_source` is
     `plugin`.

   Strip the `svibe:` prefix before advising. Other skills are not
   svibe-managed and are ignored.
5. **Model source, by event.**
   - `PostToolUse`: the `message.model` of the assistant record whose
     `tool_use` block has the payload's `tool_use_id`, polling the transcript
     for at most 1 second because the record is written just after the hook
     starts (E4); then session state; then unknown. A record from an earlier
     turn is never used, because after a model change it names the wrong
     model.
   - `UserPromptExpansion`: session state, then the transcript's last
     assistant model, then unknown. The prompt has not run yet, so the
     transcript can only reflect the previous turn.
   - **Synthetic records (R-09).** When walking the transcript back, skip
     assistant records whose model is empty or `<synthetic>`.
   - Unknown produces the standard unknown-model warning (11.4).
6. **Dedupe.** Warn at most once per `(skill, model)` per `session_id` (11.4),
   recorded in session state. Non-warning results are cached too, as the
   OpenCode plugin does.

**Transcript caveat.** The transcript format is undocumented. The reader
takes only `type == "assistant"` records, their `message.model`, and the
`id` of their `message.content` blocks of type `tool_use`; it tolerates
unparseable lines, and is pinned by a test fixture captured from a real
session. If the shape changes, the fallback is session state, then unknown,
which warns rather than silently passing.

**Alternatives considered.** *A shipped shell or Node script* — rejected
(2026-12-11): it needs a runtime, has a weaker Windows story, and would
duplicate the advise call path. *A `PreToolUse` warning* — rejected because
the model is wrong there after a model change (E4).

### D6 — Per-session hook state is ephemeral and bounded

The OpenCode plugin keeps per-session model and dedupe state in process
memory. Claude Code hooks are separate processes, so the equivalent state
lives on disk:

```text
<os user cache dir>/svibe/claude-code/sessions/<sha256(session_id)>.json
```

- **Filename (R-08).** The filename is the hex SHA-256 of `session_id`, so a
  host-supplied value can never name a path outside the directory.
- It holds only the current model and the `(skill, model)` keys already
  handled.
- It is cache, not authoritative data: deleting it at any time is safe, and
  the only effect is a possible repeated warning.
- Writes go through a temporary file and rename. Files older than 7 days are
  pruned opportunistically on write.
- A missing or corrupt state file is treated as empty.
- **Concurrent hooks (sv-bj8.16).** Hooks overlap when the model loads several
  skills in one turn. Each change is applied to freshly read state under one
  advisory lock file in the sessions directory. A hook waits at most 500 ms
  for it and then proceeds without it. The transcript wait (D5.5) happens
  outside the lock.

`architecture.md` 2.4 and 20 limit persistent state. This spec amends both
to state that ephemeral, deletable, per-session host integration state is
not authoritative state or a persistent cache in their sense.

### D7 — No new shipped artifact; the release payload is unchanged

The hook logic is in the `svibe` binary (D5), and the plugin is generated by
sync (D2). Nothing new needs building or installing from the release
archive, so `make plugin`, `internal/managed/gen`, the managed manifest, and
`release.yml` do not change. `svibe admin setup claude-code` installs no
file; it only edits Claude settings (D4).

### D8 — Registry gains exact Claude Code spellings

`config/models.yaml` gains:

- canonical identities for the current Claude 5.5 family under the existing
  ladder (opus = A, sonnet = B, haiku = C), and
- exact bare aliases (`claude-opus-5-5`, `claude-sonnet-5`, ...) for each
  Anthropic identity already in the registry, which is how Claude Code
  reports them (E8).

`Registry.Lookup` matches aliases only, not canonical IDs, so the bare
spellings are added as aliases even where they equal the canonical ID.
Bedrock and Vertex spellings are added only once probed (Q3). Matching stays
exact (11.2); no prefix stripping or normalization happens in svibe or the
hook.

### D9 — Shared host plumbing is a minimal internal interface

`internal/hostint` grows from one OpenCode file into one file per host behind
a small internal interface covering exactly what both hosts need now:

- snapshot directory and swap unit;
- publish layout;
- integration verification;
- admin install/update/remove;
- init registration and deactivation;
- registration check, including detection of undeclared registration;
- status lines.

`admin.go`'s `hostTargets`, `sync`, `status`, and `init` iterate the declared
hosts through it. With two concrete hosts this is extraction rather than
speculation (`AGENTS.md`).

### D10 — Multi-host sync: all-or-nothing until publication, atomic per host at publication (R-03, H-05)

Today `sync.Run` holds one lock inside one snapshot root, verifies one
integration, stages one `skills/` tree, swaps it in with `swapDir`, and then
renames the state file into place.

**Why not all-or-nothing across hosts.** Revision 2 tried to roll back
already-published hosts when a later swap failed. That cannot be made sound:

- A rename cannot replace a non-empty directory. "Rename the retired tree
  back" first needs the new tree moved aside, and each of those extra renames
  can fail.
- When rollback itself fails, the outcome is undefined, and rollback is
  needed precisely when the filesystem is misbehaving.
- A crash mid-publish leaves no process alive to roll back.
- Claude Code loads the plugin in place, so a session that started mid-sync
  has already read the new tree. A rollback cannot be invisible.

The guarantee hosts actually need is that each host's tree and state file
agree. They are independent consumers that never read each other's
snapshots.

**The transaction:**

1. **Lock.** Acquire every declared host's existing lock, at
   `<snapshot root>/.svibe-sync.lock`, in sorted host-name order. If any is
   held, release the ones already acquired and fail immediately (13.6: no
   wait, retry, or breaking). Each lock stays where it is today, so a
   concurrent older svibe syncing OpenCode is still excluded. With every lock
   held, sync re-reads the effective harnesses (D1). If they are no longer the
   ones it is about to publish, it fails with nothing published and asks for
   another `svibe sync` (sv-bj8.18). Otherwise it could republish a harness
   that `--remove-harness` removed after sync had read the list (D12).
2. **Preconditions.** Validate, resolve, and run every declared host's
   integration verification. Any failure aborts with nothing staged.
3. **Stage.** Build every host's swap unit and state file in a staging
   directory beside its destination:
   - OpenCode: `skills/`;
   - Claude Code: `marketplace/`.

   Any failure removes every staging directory and aborts. **Up to this point
   a failure changes nothing for any host.** That covers the common failures:
   a missing integration, a validation error, or a copy error.
4. **Publish, one host at a time, in sorted order.** For each host, run
   today's per-host publication unchanged: `swapDir` for the swap unit, then
   rename the state file into place.
   - If host *k* fails, hosts before *k* are fully published, with tree and
     state matching.
   - What host *k* is left with depends on which step failed (R-18):
     - If `swapDir` fails, host *k* keeps its previous snapshot, because
       `swapDir` restores it.
     - If `swapDir` reports that the previous snapshot could not be
       restored, host *k* has no live swap unit. The previous tree survives
       under `.retired-*`, and host *k*'s outcome names that path.
     - If the state-file rename fails after a successful swap, host *k* has
       the new tree with its older state file. That reads as stale, exactly
       like the crash window below, and re-running sync repairs it. svibe
       does not roll the swap back.

     In every case host *k*'s outcome is `failed`.
   - Hosts after *k* are not attempted.
   - Sync exits non-zero and reports each host's outcome: published,
     failed, or not attempted.

   Re-running sync completes the rest.
5. **Release** all locks.

**Crash behavior** is per host and identical to today. A crash between a
host's swap and its state rename leaves a newer tree with an older state
file. That reads as stale and is repaired by re-running sync. A crash also
leaves `.staging-*` or `.retired-*` debris, as today. Cleanup is split so that
it never destroys a recoverable tree (R-14):

- `.staging-*` never held a published tree. It is removed right after the
  host's lock is acquired.
- `.retired-*` can hold the only surviving copy of a snapshot, after
  `swapDir`'s documented "could not be restored" failure. It is removed only
  after that host's publication in this sync succeeds.

For an OpenCode-only project this is exactly today's transaction, plus
debris cleanup.

### D11 — Machine output is additive (R-06)

`sync --json`, `status --json`, and `init --json` (the section 15 machine
contract) gain a `harnesses` array with one object per declared harness.
Each object carries that host's outcome, including the D10 per-host publish
result. When OpenCode is an effective harness, the existing top-level fields
stay populated with its values and keep their meaning. A legacy OpenCode
project therefore produces the same top-level output as today, plus the
additive array.

When OpenCode is not an effective harness, the existing OpenCode-specific
top-level fields are omitted (R-16). They do not hold misleading defaults
such as `state: "missing"`. These fields are `state`, `snapshot_root`,
`skills_dir`, `snapshot_registered`, `integration_installed`, and
`restart_required`. Consumers read the per-harness objects instead.

Human output gains one block per harness. For an OpenCode-only project,
human output keeps today's lines.

### D12 — Removing a harness deactivates it for the project (H-02)

`svibe init --remove-harness <name>` removes the entry from `harnesses:` and
deactivates that host for this repository:

- **Claude Code.** For every svibe-owned registration under the D3
  ownership rule, not just the current name, run:

  ```text
  claude plugin uninstall svibe@<name> --scope local
  claude plugin marketplace remove <name>
  ```

  `marketplace remove` runs without `--scope` on purpose: that removes the
  declaration from every scope. The name is svibe-owned, so this cannot
  touch anything that is not svibe's. Probe E11 shows these two commands
  leave no svibe entry anywhere, so svibe never edits Claude settings files
  itself (R-12).
- **OpenCode.** Remove only the svibe snapshot entry from `skills.paths` in
  the project's `opencode.json`. This is the inverse of
  `RegisterSnapshotPath`: it preserves every other entry and key, and refuses
  to edit a file it cannot parse.
- **Snapshot (R-11).** Under that host's sync lock, delete the swap unit
  (`skills/` or `marketplace/`) and `.svibe-sync.json`. The snapshot root
  and its lock file stay in place. They are inert and gitignored, and
  `lock.Release` already leaves lock files behind today. Deleting the root
  would unlink the held lock, letting a concurrent sync lock a new inode on
  Unix or fail on Windows. Throughout the spec, "a published snapshot exists"
  means its swap unit exists.

Rules:

- **Locks first (sv-bj8.14).** Init takes the sync lock of every removed
  harness, in sorted host-name order, before it writes anything, and holds
  them until deactivation ends. If one is held, init releases the others and
  fails with the project unchanged, as in D10 step 1. Otherwise the manifest
  line could be gone while the published snapshot, which is legacy evidence
  (D1), stays and later migrates the project back to `[opencode]`. If the
  project uses the harness, a missing snapshot root is created so that it can
  be locked, which keeps out a first sync (sv-bj8.18). For a harness the
  project does not use, it is not created.
- Every step is idempotent. A step with nothing to undo succeeds.
- **Partial failure.** If a host-side step fails, for example because
  `claude` is not on `PATH`, init still updates the manifest and removes the
  snapshot. It then warns with the exact commands to finish by hand, matching
  D3's stance. The manifest is the source of truth, and status keeps
  reporting the leftover registration until it is gone.
- **Hand edits.** `--remove-harness` also works for a harness that is no
  longer declared. That makes it the cleanup path after someone edits the
  manifest by hand.
- **Machine-level integration is untouched.** The user-level hooks or the
  OpenCode plugin may serve other repositories. They are removed with `svibe
  admin remove <host>` (D4).

**Drift detection.** `svibe status` warns when this repository has a
registration for a host that `harnesses:` does not declare:

- an OpenCode `skills.paths` snapshot entry, or
- a svibe-owned marketplace in `.claude/settings.local.json`, under the D3
  ownership rule.

It also warns about a leftover undeclared published snapshot, meaning its
swap unit exists. Status still emits these warnings when it fails with
`harness.none-configured`. A root holding only a lock file is not drift. The warning
names
`svibe init --remove-harness <name>` as the fix. Sync never deletes anything
for an undeclared host. Removal is always an explicit act.

## Constraints

- svibe does not become an agent harness and does not run models or tools
  (`AGENTS.md`, architecture 1).
- Local-first: no network or hosted dependency. The `claude` CLI calls in D3
  are local operations on a local directory marketplace.
- Hooks never block, never fail a host session, and never inject text into
  model context (11.4, E2).
- No host ever sees a snapshot whose tree and state file disagree, except
  the stale-reading window that exists today: a crash, or a failed
  state-file rename, between a host's swap and its state rename (D10, R-18).
  Failures before publication change nothing for any host (D10, 13.5, 13.6).
- svibe never writes host-internal plugin state directly (D3, D12). The host
  files it edits are `~/.claude/settings.json` (only its own entries, D4) and
  the project `opencode.json` (only its own `skills.paths` entry, as today
  and D12).
- Existing OpenCode repositories, meaning those with legacy evidence, behave
  as before. The only intended behavior change is that a Git repository with
  no harness and no evidence now gets `harness.none-configured` from project
  commands (H-08).

## Milestones

### M1 — Multi-host groundwork (no user-visible change for OpenCode)

Extract the host interface (D9), add `harnesses:` parsing, validation, and
`init --add-harness`/`--remove-harness` manifest editing with no-flag
detection (D1), implement the multi-host sync (D10) and the additive output
(D11), condition host-specific init steps on declared harnesses, and
implement OpenCode deactivation, `admin remove opencode`, and drift detection
(D12, D4). Amend `architecture.md` (see Architecture amendments).

*Done when:*
- The existing test suite passes. The only updates allowed are to tests that
  run project commands in a Git repository with no harness and no evidence,
  which now expect `harness.none-configured`.
- New tests cover effective-harness resolution: an explicit line, legacy
  evidence giving `[opencode]`, and none giving `harness.none-configured`
  from `sync`, `status`, `resolve`, `validate`, and `advise`.
- New tests cover the exempt commands (`init`, `admin`, `version`, and
  `hook`), which still run when no harness is configured.
- New tests cover `harnesses:` validation, including rejection in core and
  user packs and rejection of duplicate or unknown entries.
- New tests cover legacy migration:
  - a project with an `opencode.json` registration or a published OpenCode
    snapshot, and no `harnesses:` line, gains `harnesses: [opencode]` on any
    init, byte-preserving and idempotent;
  - `--add-harness claude-code` on such a project yields
    `[opencode, claude-code]`;
  - on a project without legacy integration, `--add-harness claude-code`
    yields `[claude-code]`;
  - `sync` and `status` never write the manifest. On an unmigrated legacy
    project, both emit the `harness.migration-needed` warning, and sync
    still succeeds and publishes OpenCode.
- New tests cover no-flag detection order (opencode, then claude-code, then
  a warning) and byte-preserving manifest editing.
- A Claude-Code-only manifest produces no `opencode.json`.
- Sync failure tests:
  - a failure injected before publication leaves every host untouched;
  - a failure injected at host *k*'s publication leaves earlier hosts
    published with matching state and host *k* on its previous snapshot;
  - a held lock on any host fails without touching any host.
- Sync debris tests: `.staging-*` is removed at lock time, and a
  `.retired-*` tree survives a sync that fails preconditions (R-14).
- `--remove-harness opencode` removes only the svibe `skills.paths` entry,
  the swap unit, and the state file, keeps the root and lock file, and is
  idempotent (R-11).
- Removing the last harness records `harnesses: []`, and later project
  commands return `harness.none-configured` rather than migrating back to
  `[opencode]`, even after incomplete cleanup (sv-5t7).
- Status reports an undeclared OpenCode registration. A root holding only a
  lock file is not drift.
- With OpenCode not an effective harness, JSON output omits the
  OpenCode-specific top-level fields (R-16).

### M2 — Claude Code skill delivery (depends on M1)

Sync publishes the plugin snapshot (D2). `svibe init --add-harness
claude-code` registers it under a per-repository marketplace name and ensures
the gitignore entry (D3). `--remove-harness claude-code` deactivates it
(D12). Status reports per-host snapshot, registration, and Claude Code drift.

*Done when:*
- In a fresh repository, `svibe init --add-harness claude-code` (which runs
  sync) declares `[claude-code]` and makes `svibe:sv-plan` appear in a Claude
  Code session's skill list, and loading it works.
- `svibe init --remove-harness claude-code` removes the skills from the next
  session and leaves no svibe entry in `.claude/settings.local.json` or the
  machine-global marketplace list.
- Two repositories registered on one machine each load only their own
  skills.
- A second sync after a skill edit is visible in the next session without
  any `claude plugin` command.
- With `claude` absent from `PATH`, init prints the manual commands and still
  succeeds.

### M3 — Capability warnings (depends on M2)

`svibe hook claude-code` (D5), session state (D6), `admin setup`, `admin
update`, and `admin remove` hook editing (D4), and the sync and status
integration checks.

*Done when:*
- Loading `svibe:sv-plan` (tier A) under haiku shows one human-visible
  warning, through both the Skill tool and a typed `/svibe:sv-plan`.
- A second load in the same session under the same model shows none.
- After `/model opus`, a load is re-evaluated.
- The model does not see the warning.
- In a repository without `claude-code` in `harnesses:`, the hooks write no
  state and print nothing.
- Admin setup preserves unrelated content in `~/.claude/settings.json`,
  including a path with spaces, as shown by a golden-file test.
- `admin remove claude-code` removes exactly the svibe-owned entries, with
  unrelated content preserved byte-equivalently in the same golden test.
- Admin setup refuses to edit an unparseable settings file.
- A `session_id` containing path separators cannot escape the state
  directory.
- A transcript fixture ending in a `<synthetic>` record still resolves the
  real model.

### M4 — Registry and documentation (D8 can land any time after M1)

Registry spellings (D8). README host setup, documenting the first-run order
`svibe admin setup claude-code` → `svibe init --add-harness claude-code`,
workspace trust, and removal (`--remove-harness`, `admin remove`). The roadmap/`sv-sc7` note that Claude Code is supported.

*Done when:* `svibe advise --skill sv-plan --model claude-haiku-5-5` resolves
a known tier rather than unknown, and the README documents both hosts' setup.

## Architecture amendments

Landed with M1, so the authoritative document never lags the code (R-05):

- **1, 3, 12.1:** OpenCode is no longer the only host. Section 3's component
  list and diagram name host integrations generically. 12 becomes "Host
  integrations", with 12.x OpenCode (unchanged text) and 12.y Claude Code
  (D2–D6 summarized, linking here).
- **2.5 (R-17):** "`svibe sync` is transactional" is narrowed with the same
  per-host wording as 13.5. Failures before publication change nothing;
  publication is atomic per host (D10).
- **6 / 13 (H-08):** inside Git, a project's effective harnesses are its
  `harnesses:` line, else `[opencode]` on legacy evidence, else none, in
  which case project commands error. Outside Git is unchanged.
- **2.4:** ephemeral per-session host integration state (D6) is not
  authoritative persistent state.
- **4:** the command list adds:
  - `svibe init --add-harness|--remove-harness`;
  - `svibe admin setup|update|remove <host>`;
  - `svibe hook claude-code`, as host-invoked integration plumbing rather
    than a workflow command.

  Add a terminology note: user-facing configuration says *harness* for the
  external tool being integrated, while the architecture says *host*.
- **5 / 6:** the generated layout shows `generated/<host>/`.
- **7.3:** the optional, project-only `harnesses:` field (D1).
- **11.3 / 11.4:** host-neutral wording: "the host integration observes the
  actual model"; warnings are visible in the active host session and
  deduplicated per host session.
- **13.2 / 13.4 / 13.5 / 13.6:** snapshot and verification are per declared
  host. Locks are acquired for all declared hosts up front. 13.5's "must not
  change the live generated state if synchronization fails" holds for
  failures before publication and per host at publication (D10).
- **12.3:** `svibe admin remove <host>` joins setup and update (D4).
- **14:** status reports per-host snapshot state, per-host registration,
  undeclared-registration drift (D12), and the legacy-migration warning (D1),
  which sync also emits.
- **20:** remove "Claude Code/Codex host adapters" (leave Codex). Clarify
  that ephemeral host-integration session state is not a persistent cache
  (D6).

## Open questions

- **Q1 — resolved.** A typed plugin skill reports `command_name:
  "svibe:<skill>"` with `command_source: "plugin"` (E1). D5.4 matches on
  that.
- **Q2 (M2):** Core skills refer to each other by bare name ("hand to
  `sv-review`"). Does the model reliably map those to `svibe:sv-review`? D2
  adds a one-line note to the plugin description. Confirm by probe in M2.
  Skill text is not rewritten per host.
- **Q3 (M4):** Exact Bedrock (`us.anthropic.…`) and Vertex spellings, and
  whether model fields ever carry suffixes such as `[1m]`. Needs a probe with
  those providers. Until then, those models resolve unknown and warn, which
  is correct v1 behavior.
- **Q4 — resolved.** Init runs sync when needed (D3). The documented
  first-run order puts `admin setup` first, and init names whichever
  integration blocked registration.

## Assumptions

- Hook events and payload fields behave as probed on Claude Code 2.1.318.
  A future version that renames them degrades to no warning or an unknown
  warning, never a broken session (D5.1).
- Recording the absolute svibe path in hook commands is acceptable. A user
  who moves the binary re-runs `svibe admin update`.
- Users accept workspace trust as a Claude Code prerequisite (E7).
- A Claude Code user who also uses OpenCode in the same repository declares
  both harnesses. The two snapshots are independent and do not see each
  other.
- "Is OpenCode / Claude Code available" in no-flag init means the `opencode` /
  `claude` executable is on `PATH` (D1). A harness launched only from a GUI
  without a CLI on `PATH` is not detected; `--add-harness` covers that case.

## Review log

Round 1 (`sv-review`, Fable 5.1, against revision 1). All findings accepted
by the human on 2026-12-11.

| Finding | Severity | Resolution |
|---|---|---|
| R-01 `init --host` list semantics; OpenCode init steps unconditional | Blocking | D1 flag semantics (revised again by H-02/H-03); D3 host-specific steps only for declared harnesses |
| R-02 marketplace scope and name unprobed | Blocking | Probed (E9, E10); D3 per-repository name and gitignore entry |
| R-03 cross-host transactionality and lock placement | Major | Revision 2's cross-host rollback replaced by D10 per-host atomic publication (H-05) |
| R-04 E2 overstated for interactive sessions | Major | Probed interactive PostToolUse and UserPromptExpansion; E2 updated |
| R-05 architecture amendment list incomplete | Major | Added 2.4, 3, 4, 11.3, 11.4, 13.5, 13.6, 14 |
| R-06 multi-host machine output shape | Minor | D11 additive `harnesses` array |
| R-07 hook command quoting and ownership parse | Minor | D4 quoted path, parsed first token |
| R-08 `session_id` as a filename | Minor | D6 hashed filename |
| R-09 synthetic transcript records | Minor | D5.5 skip `<synthetic>` and empty |
| R-10 manifest editing by init | Minor | D1 edit only the `harnesses:` line, byte-preserving |

Round 2 (human review of revision 2, 2026-12-11).

| Item | Resolution |
|---|---|
| H-01 "host" vs "harness" | User-facing field and flags say *harness* (`harnesses:`, `--add-harness`, `--remove-harness`), in the context of the external harness being integrated. The architecture and code keep *host*; there is no repository-wide rename. |
| H-02 removing a host from the manifest does not deactivate it | `--add-harness`/`--remove-harness` replace `--host`; D12 deactivation, idempotent, with drift detection in status |
| H-03 default harness selection | `--add-harness` starts from an empty list when no line exists and there is no legacy integration; no-flag init detects `opencode`, then `claude-code`, on `PATH` and writes the choice |
| H-06 a legacy OpenCode project needs migration, not a warning | Every `svibe init` writes `harnesses: [opencode]` for a project with an OpenCode integration and no line, before applying flags. This replaces the guard warning. `sync` and `status` never write the manifest. |
| H-07 sync should flag a needed migration | `sync` and `status` both run the legacy check and emit a non-fatal `harness.migration-needed` warning pointing at `svibe init` (D1) |
| H-08 no harness and no evidence | Every project command except `init` fails with `harness.none-configured`. `admin`, `version`, help, and `hook` are exempt. The legacy `[opencode]` default applies only with evidence. This replaces the idea of an explicit `harnesses: []`. |

Round 3 (`sv-review`, Fable 5.1, fresh context, against revision 3). No
blocking findings. All findings accepted by the human on 2026-12-11; R-11
and R-12 were applied as recommended, without objection.

| Finding | Severity | Resolution |
|---|---|---|
| R-11 D12 deletes the root holding the held lock | Major | D12 deletes only the swap unit and state under lock, keeping the root and lock; "published snapshot exists" means the swap unit exists |
| R-12 removal commands unprobed | Major | Probed (E11): `uninstall --scope local` plus scope-less `marketplace remove` leave no svibe entry, so svibe never edits Claude settings |
| R-13 last-harness dead end; legacy check with no manifest | Minor | H-08: removing the last harness deletes the line, and no evidence means project commands error; the legacy check covers a missing manifest |
| R-14 debris cleanup could delete the only surviving tree | Minor | `.staging-*` removed at lock time; `.retired-*` removed only after that host publishes |
| R-15 no ownership rule for registrations | Minor | D3 ownership rule (prefix plus a path ending in the generated marketplace directory, any parent and hash; amended 2026-12-12 so moved repositories match), used by status, drift, and removal |
| R-16 top-level JSON undefined without OpenCode | Minor | D11 omits the OpenCode-specific top-level fields when OpenCode is not effective |
| R-17 architecture 2.5 not amended | Minor | Added to the amendment list |
| H-04 machine-level removal | `svibe admin remove <host>` (D4) |
| H-05 D10 algorithm doubted | Confirmed unsound: the rollback could not rename over a non-empty tree, rollback failure was undefined, a crash defeated it, and in-place loading made it visible. Replaced with locks on all hosts, all-or-nothing preconditions and staging, then per-host atomic publication. Per-host locks stay in place for compatibility with older svibe. |

Round 4 (`sv-review` of bead `sv-bj8.3`, Opus 5.5, against revision 4). The
bead-level findings were resolved in the bead's notes; the one finding that
reached this spec is recorded here. Accepted by the human on 2026-12-11.

| Finding | Severity | Resolution |
|---|---|---|
| R-18 D10 said host *k* always keeps its previous snapshot, but a state-rename failure leaves the new tree with an older state file | Major | D10 step 4 distinguishes swap failure, unrestorable swap, and state-rename failure, all reported `failed` with no rollback; the tree/state constraint allows the state-rename stale window |

Execution finding (`sv-bj8.10`, 2026-12-12). Decided by the human on
2026-12-12.

| Finding | Resolution |
|---|---|
| E4 was wrong for `PostToolUse`: the call's assistant record is written 57–104 ms after the hook starts, so "the last assistant record" is the previous turn's model | D5.5 matches the record by `tool_use_id`, polling for at most 1 second, then falls back to session state, then unknown; E4 corrected |
