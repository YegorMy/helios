# Search code with Voyage AI

[Home](../README.md) · [Русский](voyage.ru.md) · [Complete example](../examples/voyage.json)

For a question like “Where do we retry failed deliveries?”, Helios embeds
the question, finds nearby code in a local index and asks Voyage AI to
rerank those candidates. You get up to six source ranges, not a call graph.
No language server is required. For navigation without this setup use
[local LSP](lsp.en.md). To search without Voyage AI, use the
[offline word profile](#without-voyage-ai-offline-word-search).

## What leaves the machine?

| Operation | Data sent to Voyage AI |
| --- | --- |
| `prepare` | Selected code chunks and their context for embedding |
| `vector` or MCP `vector_search` | Question for embedding; question, instructions, selected chunks and metadata such as relative paths for reranking |
| Optional `watch` service | Code to build a missing index and update it, including **uncommitted** edits in connected folders and in other worktrees of the same projects that the service picked up itself |

All three can cost money. Use only code and questions you may share.
Do not rely on file selection to detect secrets. This describes Helios,
not the separate data policy of your AI client.

## 1. Install the code splitter

After [building Helios](../README.md#install-from-source), run this from the
**Helios checkout** with Node.js and npm. This can download dependencies.
Keep the same shell for the next steps. For Markdown and YAML only, skip
this step and omit `--code-chunk "$chunk"` below.

```sh
chunk="$PWD/tools/code-chunk/index.mjs"
(cd tools/code-chunk && npm ci --ignore-scripts --no-audit --no-fund)
```

## 2. Select the project and files

Change to the **target Git repository**. The last command shows the full
branch ref when you are on a branch. If detached, choose an existing branch.

```sh
repo=$(git rev-parse --show-toplevel)
cfg=$(helios config-path --repo "$repo")
mkdir -p "$(dirname "$cfg")"
printf '%s\n' "$cfg"
git symbolic-ref HEAD
```

Open the path printed by `config-path`. For a new project, start with
[examples/voyage.json](../examples/voyage.json). For an existing project,
merge fields into the same JSON object and preserve `lsp` and any exclusions.
Linked worktrees share this file.

- Set `base_ref` to the branch you want to index, not necessarily your
  current branch. `prepare` reads its commit; queries default to `HEAD`.
- Replace `src` with a small, approved directory. `exclude` takes literal
  paths from the Git root, not globs. These settings and `max_file_bytes`
  also limit LSP: excluding manifests can break import resolution.
- Set `storage.directory` to an absolute path outside working trees and
  the LSP cache. This is where Helios stores its SQLite index.
- The example pairs [`voyage-code-4`, 1024 dimensions](https://docs.voyageai.com/docs/embeddings)
  with [`rerank-2.5`](https://docs.voyageai.com/docs/reranker). Adapt both
  to your account. `deployment_revision` is your local label for embedding
  compatibility, not an API key. Changing it or the embedding model
  invalidates reuse; changing only the reranker does not.
- `candidate_limit` controls the reranking pool (1–1000), not the number
  of hits returned. `max_tokens` and `batch_tokens` use **estimates** for
  new embedding inputs. They are not spending caps.

## 3. Authorize and prepare

Review [Voyage pricing](https://docs.voyageai.com/docs/pricing) and
[get an API key](https://docs.voyageai.com/docs/api-key-and-installation).
Leave `semantic.allow_voyage` false until you have reviewed the selection.
To proceed, set it to `true` and provide a key. Copy it, then store it in the
system keyring (Keychain on macOS, Secret Service on Linux):

```sh
pbpaste | helios key   # macOS; on Linux pipe it from your secret manager
```

The CLI, [MCP server](mcp.md#verify) and watch service read it there.
**`VOYAGEAI_API_KEY`**, when set in a process environment, takes precedence.
Never put a key in this file, a tool call or a committed script. Restart MCP
after editing settings.

```sh
helios prepare --repo "$repo" --code-chunk "$chunk"
```

Compare `revision` in the response with the commit you chose. `new`
counts new inputs; `embedding_tokens` reports known provider usage.
Repeat after the base branch changes. A search never builds the index.

## 4. Ask one question

For a project with delivery retries, on the indexed commit:

```sh
printf '%s\n' '{"question":"Where do we retry failed deliveries?"}' |
  helios vector --repo "$repo"
```

Or pass the same JSON to MCP `vector_search` **instead**. If the base
branch is not checked out, include its full `ref` in the request. Check
`semantic.status`, `semantic.revision` and `semantic.reason`. If a provider
step fails, Helios does not substitute local results. An empty candidate set
skips reranking.

* `exact`: every selected file of the requested version was searched. This says nothing about relevance.
* `base_only`: this worktree or commit has no index of its own, and some of its files differ from the shared base that Helios searched.
* `stale`: it has an index, but some files have changed since.
* `unavailable`: the search could not be completed. Check `semantic.reason`.

With `base_only` and `stale`, selected files of the requested version that differ from the index are left out entirely, including their old functions. `semantic.not_searched` gives their number and up to 20 paths. Read those files directly or use `lsp_search`: vector search can't find code that first appeared in a patch without its own index.

Read `path` from `line` through `end_line` in each promising hit. If you
now need callers, use `lsp_search` on that version. For cost tracking use
`usage.embedding_tokens` and `usage.rerank_tokens`. Missing usage on an
error does not imply zero cost.

## Optional: keep saved edits searchable

Only if sending edits is acceptable. One background service watches every
connected folder. Install it with `./install.sh --watch`, then connect a
working tree:

```sh
helios watch --folder "$repo"
helios watch --list
helios watch --remove "$repo"
```

Without the installed service, run `helios watch --serve --code-chunk "$chunk"`
in a terminal and stop it with Ctrl+C. Query with `"worktree":true` and compare
the indexed and current digests in `semantic`.

- The service builds a missing index and updates it itself. The `max_tokens`
  ceiling does not apply to it, and it does not wait for confirmation.
- Connected folders are listed in `helios/watch.json`, next to the `projects/`
  directory shown by `config-path`. `interval` there sets the pause between
  passes (default `"1m"`); the service rereads the file on every pass.
- A project without settings gets them from the `project` template in that
  file: `semantic` and `storage`, plus `base_ref` from the default branch of
  `origin` or `--base-ref refs/...`. With `allow_voyage: true` in the
  template, the code of every newly connected folder is sent to Voyage in
  full, as selected, including uncommitted edits. To limit the selection,
  create the project settings first (the `config-path` file with `source_root`,
  `exclude`, `base_ref`, `semantic` and `storage`), then connect the folder:
  `--folder` does not change an existing file.
- Connecting one worktree of a project is enough. The service picks up its
  other worktrees itself once they are created or their `HEAD` moves, and lets
  them go after 24 hours without changes. Their code goes to Voyage as
  selected, including uncommitted edits. The first pickup pays only for chunks
  the project index does not have yet. For a worktree on an old commit that is
  everything the project has changed since, and no ceiling applies. There is
  no switch: if that must not be sent, do not connect the project.
- After a failed paid update the service retries on its own, with a pause that
  grows from one to ten minutes. Paid batches are saved immediately, so one
  attempt can charge again for the last batch only, but if saving keeps failing
  that happens on every attempt. The pause is held in memory: restarting the
  service or changing the project's settings or connected folders starts over.
- `embedding_tokens` in `--list` counts tokens received from Voyage since
  `tokens_since`. It is not a bill.
- `usage` in `--list` is what the service spent on embeddings: the total of
  the listed projects and `days`, the days with any spending among the last
  30 local calendar days, which also count projects disconnected since. Days
  are collected from the first run of a service that has this field.
- To see dollars, add prices to `watch.json`, in US dollars per million tokens
  by embedder model: `"usd_per_million_tokens": {"voyage-code-4": 0.12}`. Take
  the number from your provider's price list. `--list` then shows `cost_usd`
  per project, per day and in total: an estimate at that price that ignores
  free allowances and discounts. Models without a price are left out of it.
  A project's `cost_usd` prices all its tokens at its current model, so it
  changes when you switch models; `days` keep each model's tokens apart.

`helios cleanup --repo "$repo"` previews cache removal without applying it.

## Without Voyage AI: offline word search

If you can't or don't want to send code to Voyage AI, use the offline
profile. It turns words into vectors on your machine: no network, no key,
no charges. It is not a neural model, so it matches words, not meaning.

Do steps 1 and 2, but put this `semantic` block in the project settings.
It has no `reranker` and no `allow_voyage`:

```json
{
  "base_ref": "refs/heads/main",
  "storage": {"directory": "/absolute/path/outside/repo/helios-data"},
  "semantic": {
    "embedder": {"provider": "local", "dimensions": 64}
  }
}
```

Skip the key in step 3, run the same `helios prepare` and ask as in step 4.
`embedding_tokens` stays 0 and the response has no `usage`.

- A fragment is returned only when its text, path or scope shares a word
  with the question. Words are runs of letters and digits, compared without
  case. `apply_discount_rate` gives three words, `totalPriceWithTax` one:
  ask for the whole identifier, not `tax`.
- A paraphrase with no shared words returns `exact` and no hits. `exact`
  describes coverage, not relevance.
- A `reranker` block brings Voyage AI back: reranking sends the question and
  candidate chunks, and needs `allow_voyage` and a key.
- After switching between `voyageai` and `local`, or changing `dimensions`,
  run `prepare` again. Until then the search returns `unavailable` with
  `semantic_index_not_found`.
- This version of Helios does not connect to other embedding or reranking
  servers, including local model servers such as Infinity or oMLX.
