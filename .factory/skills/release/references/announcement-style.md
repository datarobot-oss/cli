# Slack release announcement style — #dr-cli

The shape below is distilled from the release announcements actually posted in #dr-cli. Author
voice: first person, direct, no marketing tone.

## Structure of the main post

- Opener states the version is out and leads with the **single biggest user-facing change** in
  *bold*. A user-supplied quip may open instead; the bold biggest-change sentence follows
  immediately either way. The opener may also lead with the command a user types, then the
  bold behavior change.
- One or two sentences explaining the problem the change solves, so the value is obvious
  without reading the release notes.
- A short `Example` code block (1-2 commands with inline comments) when the release adds a
  command or flag. A bugfix-only patch can get one too when the fix changes an outcome you
  can show (the fixed behavior demonstrated in one line); "nothing to demo" means no new
  capability, not no new commit.
- Short "Notes:" bullets for behavior changes, security caveats, and compat notes.
- Ends with `Release: <link to the GitHub release>` — the link goes last.
- Keep it 5-12 lines. Long-form detail lives on the GitHub release; deep walkthroughs go in the
  thread.

## Thread patterns

- Breaking changes can go in a **thread reply** instead of the main post: end the main post with
  "Breaking-change note in :thread:", then post the :warning: details as the first thread reply.
  When posting programmatically, pass the thread timestamp explicitly or the reply lands as a
  standalone channel message.
- Sibling commands, operational notes, and bugfixes can go in 2-3 thread replies.
- Reserve thread replies for changes that break existing invocations outright. A script-facing
  change documented as compatible (stdout and exit codes unchanged) stays as a one-line
  "One script note:" in the main post.
- A bugfix-only patch posted **late** (days after the previous announcement) can be announced as
  a simplified thread reply under the previous release's main post: one short paragraph leading
  with the biggest fix in *bold*, no example block, Release link last. Same-day patches get a
  standalone main post.
- A patch that ships **before** the previous release is announced (the announcement was
  deferred) goes in the last reply of that release's thread as one line, not in a second post.

## Feature walkthrough threads

A headline feature can carry a longer thread: a main post plus one reply per real-life use case.
The v0.8.0 and v0.20.0 auth-profile threads are the references.

- **Plan before drafting.** Show the maintainer the main post plus a one-line summary of each
  reply, then agree on the use cases and on the example names (profile, environment, PR) before
  writing anything. Real situations beat generic ones: an agent misreading "the default
  profile", checking which environment you're pointed at before `dr workload up`, cleaning up
  after a pre-merge deployment.
- **One use case per reply**, each with a short code block of commands or real output. Put
  script and JSON notes in their own reply instead of the main post.
- End the main post with "Real-life use cases and a hands-on tour in :thread:" before the
  Release link.
- **Link demo docs by tag**, e.g. `https://github.com/datarobot-oss/cli/blob/vX.Y.Z/docs/demos/<page>.md`,
  even when the page isn't in the docs navigation. A tag link doesn't move.
- Use profile and environment **names** in examples, never internal hostnames or URLs. Use
  placeholders such as `<URL from the bot comment>` or `https://datarobot.acme.example` instead.

## Feature gates

- Default to **not** writing "Nothing is behind a feature gate this release." when nothing is
  gated — the line has been dropped from the final post twice (kept twice in an earlier run).
  Don't re-add it after draft edits, and don't pad the gate note with reassurance.
- When exactly one command is gated, a single "One gate note: `dr enclave` still needs
  `DATAROBOT_CLI_FEATURE_ENCLAVE=true`." sentence replaces the line.
- When a release **lifts** a gate, call out that behavior shipped earlier but opt-in now reaches
  every user. It belongs in the release notes and as a :warning: thread reply even though the
  commits predate the stable-to-stable range.
- Verify gate claims empirically before writing either phrasing: run `go run . --help` with and
  without the env var. `features.SetGate` is an annotation, not a runtime call, so grepping for
  the env var finds nothing — the `CommandAdder` filtering hides the command from `--help`,
  completion and dispatch.

## Attribution: `## Brought to you by`

- The release notes section lists the humans who wrote the release. Build it from **two**
  sources, deduped:
  1. Commit **authors** — the compare API:
     `gh api repos/datarobot-oss/cli/compare/<old>...<new> --jq '[.commits[].author.login] | map(select(. != null)) | unique | .[]'`
  2. **Co-authors** — the API does not see `Co-authored-by:` trailers. Check them explicitly:
     `git log <old>..<new> --format='%(trailers:only=true,valueonly=false,separator=%x3B)'` and
     pull every `Co-authored-by:` line, mapping name+email to a GH login. A maintainer has
     explicitly asked that co-authors be credited; an author-only list is wrong by omission.
  - **Fallback when the compare API returns HTTP 422** ("Sorry, this diff is taking too long
    to generate"): ranges that delete big binaries trip it (v0.27.0 pruned ~1.5 GB of plugin
    tarballs). Build the author list locally instead — `git log <old>..<new> --format='%h|%an|%ae'`
    plus per-commit `gh api repos/<repo>/commits/<sha> --jq .author.login` — and keep checking
    trailers locally as above.
- Exclude bots and coding agents in both lists: `dependabot[bot]`, `github-actions[bot]`,
  `datarobot-devinfragit7`, `factory-droid[bot]`. Commits co-authored by an agent still carry
  the human's login, so the filter usually leaves the human untouched.
- Thank people in the announcement by the same names. No self-thanks. A "cc: @<first-name>" on
  the line touching a plugin owner's plugin is the pattern for flagging owners; resolve cc
  targets by asking, not by guessing handles.

## Mentions and rendering (Factory Connector)

- A text-form `<@U…>` in `post_message` text renders as literal text — it never pings. Real
  pings need a rich_text block edit: post with `parse: none`, then `slack__update_message`
  replacing the literal text with a `{"type": "user", "user_id": "U…"}` element. Using plain
  names instead of mentions sidesteps the limitation entirely and is the default.
  - **Exception, verified twice (v0.22.1, v0.23.0):** with `parse` left unset, `<@U…>` in
    `post_message` text DOES arrive as a real `{"type": "user"}` mention element. Always
    verify the send response's blocks carry `type: user` before considering it done.
- Send `markdown_text` only — `post_message` rejects a call that carries both `text` and
  `markdown_text` (verified v0.24.0). `markdown_text` with `parse` unset is the default path.
- A code span inside `*…*` does NOT render bold: Slack mrkdwn falls back to italic
  (`*\`dr doctor\` — phrase*` produced `{italic: true, code: true}`, v0.24.0). Either keep
  code spans out of the emphasis markers, or plan a post-then-edit: `slack__update_message`
  with explicit rich_text blocks carrying `{"bold": true}` (and `{"code": true}` where wanted).
- Markdown `[text](url)` links are NOT converted — they arrive as literal text. Convert to
  `<url|text>` or a bare URL when composing the post (bare links, `<url|text>`, bold, inline
  code, fenced blocks, and numbered lists all render correctly as plain mrkdwn).
- Angle-bracket placeholders (`<group-id>`) render correctly inside code spans and preformatted
  blocks; only the plain-text fallback shows `&lt;…&gt;`.
- `*bold*` in `markdown_text` renders as **italic, not bold, even around a non-code span** —
  the Factory Connector's markdown converter treats single-asterisk emphasis as markdown
  italic (v0.27.0; supersedes the v0.24.0 observation that non-code spans render bold). The
  bold biggest-change lead therefore needs a post-then-edit: `slack__update_message` with the
  full message as explicit rich_text blocks, the lead phrase carrying `{"bold": true}`.
  `` `code` ``, fenced blocks, and bare links all render correctly as plain mrkdwn text.
- `slack__update_message` rejects `markdown_text`-only edits ("Slack edits require text or
  blocks") — the fix-up edit must pass the complete rich_text block array.

## Slack posting mechanics for Claude Code

Claude Code posts through the Claude.ai Slack connector (`slack_send_message`), as the connected
user. It is a different path from the Factory Connector above: none of the `markdown_text`,
`parse` or `slack__update_message` rules apply. Verified on v0.28.0 by reading the posted thread
back with `slack_read_thread`.

- **Send only a reviewed draft.** Send directly once the maintainer has approved the draft file
  in `tmp/`. For anything they have not reviewed, use `slack_send_message_draft` instead.
- **Markdown goes in as standard markdown.** `**bold**` around plain text arrived as real Slack
  bold, so the bold biggest-change lead needs no post-then-edit here. Fenced blocks and inline
  code render, and a bare URL is rewritten to a short `<url|text>` link. Don't hand-convert.
- **Thread replies.** Post the main post first and take `message_ts` from the response's
  `message_context`. Send each reply with that value as `thread_ts`, **one at a time**, so they
  keep their order. Without `thread_ts` a reply lands as a standalone channel message.
- **A footer is appended.** Every message carries a "Sent using Claude" footer. Tell the
  maintainer before the first post.
- **Read it back.** After posting, run `slack_read_thread` on the main post's `message_ts` and
  check the bold lead, the code blocks and both links before calling it done.
- **Mentions work.** `<@U…>` in the message text becomes a real mention through this connector:
  a test reply read back as `<@U…|Display Name>` for both users. Plain names remain the default.
  Look user IDs up in the people directory, never guess them.

## Draft-file coordination

- Compose the announcement draft (and the release-notes draft) as files in the repo's `tmp/`
  (`tmp/announcement-vX.Y.Z.md`, `tmp/release-notes-vX.Y.Z.md`). They are the coordination
  surface: aj may edit the draft before posting.
- **Re-read the draft file immediately before posting.** Sync a meaningful aj edit across
  surfaces when it touches content that also appears in the GitHub release body (a trimmed
  gate note); leave pure-opener edits alone.
- Publish release notes **after** `promote-release` succeeds, not between publish and
  promotion (see `pipeline.md` for the race).

## Tone

- First person, direct, no marketing tone. Moderate snark is welcome.
- Thank the person whose work shipped, tied to the actual commits — by name by default; see
  Mentions and rendering for when a real @-mention is wanted.
- Post the day the release ships, and **only after** `promote-release` succeeds.

## Verification checklist before posting

- Verify every flag and command example against the release notes or docs.
- For quoted terminal output, build the released tag (`git archive vX.Y.Z | tar -x -C <scratch>`,
  then `go build`) and run each command against an offline scratch config with `.invalid`
  endpoints (`HOME`, `XDG_CONFIG_HOME`, and `DATAROBOT_CLI_CONFIG` all pointing into the
  scratch directory). Keep the scratch file's name different from `drconfig.yaml`, because
  local agent hooks may block commands that mention it. If you edit an output for the post
  (renaming a profile or URL), tell the maintainer.
- Test interactive-only commands (confirmations, prompts) with and without `--yes` and
  `</dev/null`. Gaps found this way become bugs under the feature's epic, not caveats in the post.
- Cross-check every thanked person against the **author and co-author list** (see Attribution
  above). Do not invent a thanks.
- Proofread the bolded headline hardest — it is the one line everyone reads.
- Watch for wording drift between the announcement and the release notes.
- When drafting markdown to paste, avoid nesting triple backticks; paste code blocks separately.
