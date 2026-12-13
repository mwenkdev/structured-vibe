# Claude Code hook fixtures

Captured from Claude Code 2.1.318 (Anthropic API) on 2026-12-12, in a
throwaway repository registered with `svibe init --add-harness claude-code`,
by project hooks that copied each payload to a file. Session IDs, paths, and
prompt IDs are replaced with placeholders.

- `post_model_switch.json`: real headless runs do not fire this event (E3), so
  it is written by hand from the shape recorded in the sv-bj8.1 probe notes.
- `session_start_interactive.json`: the same, from the interactive
  `SessionStart` shape that carries `model` (E3).
- `post_tool_use_skill.json`, `session_start_headless.json`, and
  `user_prompt_expansion.json`: captured.
- `transcript_post_tool_use.jsonl`: the captured session's transcript, with
  every record kept in order but reduced to its type, identifiers,
  `message.role`/`model`/`type`/`stop_reason`, and each content block's
  `type`, `id`, `name`, `tool_use_id`, and tool input; text is removed. Its
  `Skill` call's `tool_use` id matches `post_tool_use_skill.json`. The file is
  the finished session: when the hook ran, the record holding the call had
  not been written yet (E4).
- `transcript_synthetic.jsonl`: the captured transcript followed by an
  unparseable line and a `<synthetic>` assistant record, as Claude Code writes
  for messages it generates itself (R-09).
