# Using Helios alongside grep

[English home](../README.md) · [Русский](agent-examples.ru.md) · [MCP setup](mcp.md)

Try these prompts on **Helios itself**. The blockquotes are for an agent.
The JSON blocks are example MCP arguments, not instructions to run every
tool. The same JSON works on stdin for `helios vector --repo "$repo"` or
`helios lsp --repo "$repo"`, where `repo` is the Git root.

Examples follow commit `f513561`. By default queries and the grep examples
below use `HEAD`. If the code has moved, use current positions or pin all
searches to the same revision. Navigation needs [gopls and Drey](lsp.en.md);
[Voyage AI](voyage.md) needs an approved index and may charge for a query.
The answers below come from the source, not a promised search ranking.

## Exact error

> The CLI says `question is required`. Does passing just spaces count as
> a question? Show me the check. Don't send a request to a provider.

```sh
git grep -nF 'question is required' HEAD -- '*.go' ':!*_test.go'
```

Read [the condition above the error](../internal/research/search.go#L35-L38):
`strings.TrimSpace` runs before the empty-string check. Spaces don't count.
One literal match and two lines of context are enough. No Helios call needed.

## A symptom without a name

> I know there are dozens of relevant files, but the agent never gets more
> than six suggestions. Where does that limit come from? Does it apply to
> both CLI and MCP?

If the index covers `internal/`, a useful `vector_search` question is:

```json
{"question":"Where do we limit how many matching code snippets we return to the caller?"}
```

Read promising hits, not every file mentioning “search”. If the user already
knows the setting, skip the paid request. Follow its JSON and Go names:

```sh
git grep -nF 'candidate_limit' HEAD -- '*.go' ':!*_test.go'
git grep -nF 'CandidateLimit' HEAD -- '*.go' ':!*_test.go'
```

To trace which entry points share this behavior, ask `lsp_search`:

```json
{
  "requests": [
    {"op": "incoming", "path": "internal/research/semantic.go", "symbol": "semanticCandidates"},
    {"op": "incoming", "path": "internal/research/search.go", "symbol": "Vector"}
  ]
}
```

**What a good answer explains:** [the candidate pool](../internal/research/semantic.go#L57-L60)
can be larger than the output. [Voyage's request](../internal/semantic/voyage.go#L113-L123)
asks for at most six. [The output loop](../internal/research/semantic.go#L113-L125)
also stops at six and skips hits that push the serialized list past 3,000
characters. So even six is not guaranteed. [Both entry points](../cmd/helios/main.go#L158-L169)
use the same [`Vector` function](../internal/research/search.go#L35-L48).
Read the callback wiring: a list of direct callers alone doesn't tell you
which commands use that callback.

## Same name, different functions

> We want to change the `Open` call used to read the search catalog.
> Identify its declaration and callers. Does opening the project itself
> use the same function?

A text search for `Open(` finds several packages. At the [use site](../internal/research/semantic.go#L51),
`lsp_search` can resolve the exact declaration. Once known, ask for its
references. Both requests are shown together for this checkout:

```json
{
  "requests": [
    {"op": "definition", "path": "internal/research/semantic.go", "line": 51, "column": 21},
    {"op": "references", "path": "internal/catalog/catalog.go", "symbol": "Open"}
  ]
}
```

[`catalog.Open`](../internal/catalog/catalog.go#L142) has four direct calls
outside tests: [search](../internal/research/semantic.go#L51),
[preparation](../internal/index/prepare.go#L86),
[observation](../internal/index/observation.go#L41) and
[maintenance](../internal/index/maintenance.go#L56).
[`index.Open`](../internal/index/store.go#L51) opens the project store and
is a different function. Read each reference before counting it as a call.
Positions start at one; the leading tab here counts as one UTF-16 code unit.

## Review a saved edit

> Compare production callers of `index.Open` before and after my edits.
> Which call sites changed? List paths and lines, and flag gaps in coverage.

Make two separate `lsp_search` calls, first for `HEAD`, then for the
saved working tree:

```json
{"requests":[{"op":"incoming","path":"internal/index/store.go","symbol":"Open"}]}
```

```json
{"worktree":true,"requests":[{"op":"incoming","path":"internal/index/store.go","symbol":"Open"}]}
```

On the example commit, look for two calls in [the CLI](../cmd/helios/main.go#L121-L131).
Compare call sites, not just function names: both occur in `run`. Check the
diff to separate moved lines from new callers. Read `state`, skipped files
and result statuses before concluding that a call disappeared. If the server
can't resolve calls, check `references` and search the relevant imports.
