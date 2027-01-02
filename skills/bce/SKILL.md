---
name: bce
description: Codebase retrieval with Better Context Everywhere (BCE). Searches the current project with hybrid lexical + structural + semantic retrieval and returns the relevant files, line ranges and snippets. Use when you need to locate where something lives, trace a call chain, or understand unfamiliar code before editing — prefer it over grep for natural-language, cross-file or cross-language questions. Also rewrites a rough prompt into a precise one grounded in the codebase, loads the development rules for a task, and on request deletes the index of a finished branch.
compatibility: Requires Node.js (npx) and network access to a BCE service. Environment variables BCE_BASE_URL and BCE_TOKEN must be set. Local searches require a Git repository (not needed when passing --project-id).
metadata:
  author: better-context-engine
  client: bce-tool (npm)
---

# BCE codebase retrieval

BCE is a hosted context engine. The `bce-tool` CLI indexes the working
directory incrementally (content-addressed, unchanged files are skipped), asks
the service, and prints the retrieval to stdout. Logs go to stderr, so stdout
is the answer and nothing else.

## One-time setup

The user sets two environment variables in their shell profile:

```bash
export BCE_BASE_URL="https://bce.wxnext.top"   # your BCE service
export BCE_TOKEN="bce_..."                      # personal token: console → Account → BCE token
```

PowerShell: `$env:BCE_BASE_URL` / `$env:BCE_TOKEN`.

If either is missing, stop and ask the user for them; do not guess a token.

## Search

Always run from the project root (the command indexes the current directory):

```bash
cd <project-root> && npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" --search "<question>"
```

- The first run uploads the whole project; expect it to take a while on large
  repos. Later runs only upload changed files.
- Output shape:

  ```xml
  Note: ...                                   <!-- optional, see below -->
  <codebase_context>
    <file path="internal/auth/login.go" start_line="40" end_line="88"><![CDATA[...]]></file>
    ...
  </codebase_context>
  <related_symbols hint="...">               <!-- optional grep leads -->
    <symbol name="VerifyPassword" kind="func" path="internal/auth/password.go"/>
  </related_symbols>
  <more_candidates note="truncated by output budget; read locally or narrow with path_prefix">
    <candidate path="internal/httpapi/bce.go" lines="380-460" symbol="bceSearch"/>
  </more_candidates>
  ```

  Read the `<file>` hits, then open the cited paths at the cited lines with
  your own tools. `<related_symbols>` are definitions referenced by the hits
  but not shown — grep for them if you need to go deeper. `<more_candidates>`
  lists high-scoring hits omitted due to the output token budget — open those
  files locally or re-run with `--path-prefix` / `--exclude-path` to inspect them.
- Leading `Note:` lines change how to read the result:
  - "no strongly matching code was found" — low confidence; rephrase, or the
    feature may live in another repository. Do not treat the fragments as
    the implementation.
  - "semantic index did not participate" — keyword-only results this time;
    retry later for concept-level questions.
  - "exploratory query" — broad mode; excerpts are trimmed skeletons, read
    the cited ranges for full detail.
  - "never uploaded to the server" — the local cache is out of sync: delete
    `.bce-tool/index.bin` in the project root and run again.

### Optional search flags

Keep the default command above for normal searches; add these only when needed:

- `--path-prefix <dir>` — restrict retrieval to a relative directory or file prefix (e.g. `internal/httpapi`, `ui/src`).
- `--exclude-path <path>` — exclude a relative file or directory you have already read (repeatable, up to 100 entries).
- `--max-tokens <n>` — override the output token budget for this search (capped by account settings).
- `--project-id <id>` — search a hosted cloud project directly without local indexing or a Git repo (also works with restricted `bcek_` tokens).

```bash
# Narrow to one subtree and skip an already-read file
cd <project-root> && npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" \
  --search "<question>" --path-prefix "internal/httpapi" --exclude-path "internal/httpapi/server.go"

# Query a hosted cloud project directly (no local clone needed)
npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" \
  --project-id "<project-id>" --search "<question>"
```

### When to use

- Exploratory questions: "where is X handled", "how does Y flow work", "what
  calls Z", "which config controls W".
- Anything spanning several files or layers (router → service → model).
- Questions in a language other than the code's (Chinese, Japanese, ...) —
  the engine expands the terms.
- Before editing code you have not read yet.

Do not use it for exact-string lookups you can grep, or for reading a file you
already know the path of.

### Writing good queries

- Describe the behaviour, not the identifier: "where are login failures rate
  limited" beats "loginFailCount".
- One intent per query; run several searches rather than one compound one.
- Include the framework or layer if it disambiguates ("Spring controller for
  order refunds").
- Keep it under ~30 words.

## Load the development rules

The user's company, team and project may have written rules for development.
Before you change code, load those for the task and follow them:

```bash
cd <project-root> && npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" \
  --load-rules "<what you are about to do>" --file "<file you will change>"
```

- `--file` can be repeated and left out. Without a task it prints only the
  rules that always apply.
- Rules also come with a search, but only those for the files it found. Load
  them for the files you will change all the same.
- Project memories that go with the task are printed as well.
- Where a rule or memory is listed by its ID only, add `--rule-id <id>` to read
  it.
- No output means there is nothing for this task.
- With `--project-id <id>` it works without a local clone.
- Needs bce-tool newer than 0.0.13. If the option is unknown, go on without.

## Project memories

Memories are what people and agents wrote down about a project: decisions,
conventions, pitfalls and processes. Those that go with a question come at the
end of the search result, in `<project_memory>`. They are for reference: where
one disagrees with the current code, trust the code.

Saving, updating and removing rules and memories needs the bce-tool MCP server
(`save_rule`, `save_memory`). Without it, tell the user to do it in the BCE
console. These two commands ask questions, so the user has to run them in a
terminal themselves. Tell them the command when they ask for it:

- `--organize-memory` — a model looks for duplicates, contradictions and what
  is out of date, and the user decides about each suggestion. Add `--team` for
  the memories of the project's team.
- `--import-memory` — takes over what Claude Code has noted about the project
  on this computer. The user picks the notes and confirms them in the console.

## Enhance a prompt

Turn a rough request into a prompt that already names the right files and
lines (uses the latest indexed state of this project):

```bash
cd <project-root> && npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" --enhance-prompt "<rough request>"
```

Use the printed text as the task statement before you start working.

## Delete a finished branch's index

Every branch you search from keeps its own index in BCE. When the user asks to
clean up a merged or abandoned branch, run this from a checkout that stays
(usually the main one):

```bash
cd <project-root> && npx -y bce-tool --base-url "$BCE_BASE_URL" --token "$BCE_TOKEN" --delete-branch "<branch>" --project-name "<repository folder name>"
```

- Only the index on the BCE server is deleted; local files, Git branches and
  worktrees stay as they are.
- Only do this when the user asks. A branch still in use is uploaded again in
  full on its next search.
- `main`, `master`, `develop`, `dev`, `test`, `staging`, `prod`, `release` and
  similar branches, the default branch, the checked-out branch, a project's only
  branch and any project the user protected in the console are refused. Do not
  work around it: tell the user what the refusal says.
- Needs the personal `bce_` token and bce-tool newer than 0.0.12.

## Notes

- Non-Git directories are refused by default for local indexing (guards against
  indexing Downloads-style folders). Add `--allow-non-git` only if the user
  confirms; cloud queries with `--project-id` do not require a local Git repo.
- Projects over 250 MB of indexable source are refused.
- `.gitignore`, `.bceignore` and common build/vendor directories are excluded
  automatically.
- The same `.bce-tool/index.bin` cache is shared with the bce-tool MCP server,
  so mixing the Skill and MCP in one project is fine.
