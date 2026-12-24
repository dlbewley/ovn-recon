# MCP server evals

An eval suite for the collector's MCP server (`ovn-recon-khy.7`,
[the plan](../../docs/tasks/MCP_SERVER_PLAN.md#testing-and-evals)): twenty-five
questions a cluster administrator would ask, answered by a model that chooses
among the server's tools, graded against answers read from the fixtures by hand.

It exists to tune what a model sees of the tools (descriptions, `response_format`
defaults, output caps) from what a model does with them, and to record which
questions the tools cannot answer.

It is a separate Go module. The collector's `make build` and `make test` never
compile or run it, and nothing here is in the collector image.

## Run it

From `collector/`:

```bash
make eval-test
```

Tests the suite itself and spends nothing: every reference answer passes its
check and every wrong answer fails it; the corpus builds; and each answer's
evidence is fetched from a collector running on the corpus, so the answer key
fails when a fixture or a tool changes under it. No API key needed. It builds the
collector binary and the derived-model sidecar's bundle first (`make models-bundle`,
which needs Node and `npm ci` at the repository root), and the harness runs the
sidecar beside the collector on a Unix socket, as the pod's second container does.

```bash
make eval-smoke
```

Two tasks, once each, about 60,000 tokens. Needs `ANTHROPIC_API_KEY` exported in
the shell that runs it.

```bash
make eval EVAL_ARGS="-reps 3 -label baseline"
```

The whole suite. Measured on `claude-opus-5-5` at effort medium: 18,000 to 66,000
tokens per attempt, about 28,000 on average, three quarters of them cache reads.
The first twenty tasks three times came to 1.66 million tokens and took a few minutes.

```bash
cd evals && go run . compare results/baseline results/tuned
```

The before and after table.

`go run . list` names the tasks; `go run . run -h` lists the flags (`-tasks`,
`-reps`, `-model`, `-effort`, `-parallel`, `-out`, `-collector` to run against
another collector binary, such as one built before a change, and the flags of
[a live server](#a-live-server)).

```bash
cd evals && go run . regrade results/baseline
```

Grades a run's saved answers again with the checks as they are now. Fix a check
that was wrong without paying for the answers twice, and regrade both runs before
comparing them.

**The API key** is read from the environment by the Anthropic SDK. The harness
takes it from nowhere else and writes it nowhere: not to a flag, a file, a log or
a run directory.

**No cluster, unless you name one.** Without `-endpoint` the harness starts its own collector with an environment built
from nothing, `KUBECONFIG` set to the null device, and stops unless the collector
logs that it is serving files only. A collector started by hand probes whatever
cluster your kubeconfig reaches; this one cannot.

## A live server

The fixture suite says how a model does with the tools on one captured cluster.
To see what it does on a real one, point the harness at a server that is already
up: a collector's `/mcp`, or an MCP gateway in front of it.

```bash
cd evals && EVALS_MCP_ENDPOINT=https://<gateway>/mcp go run . run \
  -tool-prefix ovnrecon_ -tasks-file ~/live-tasks.json -resource-tool -reps 3 -label live
```

| Flag | What it does |
|---|---|
| `-endpoint` (or `EVALS_MCP_ENDPOINT`) | The Streamable HTTP endpoint. With it the harness starts no collector and reads no fixtures. There is no default. A bearer token, if the endpoint wants one, is read from `EVALS_MCP_TOKEN` and from nowhere else |
| `-tool-prefix` | The prefix a gateway puts on the server's tool names. The model is offered the names as the gateway gives them; the summary shows them without the prefix, so a run through a gateway compares with a fixture run. The run stops before any request to the model if a server tool is missing under the prefix |
| `-tasks-file` | The tasks, as JSON, in place of the built-in ones (the format is in `remote.go`, at `taskFile`). The built-in tasks are graded against the fixtures and mean nothing on another cluster. The file is vetted as `check_test.go` vets the built-in tasks: every pattern compiles, each reference answer passes and each wrong one fails. `regrade -tasks-file FILE DIR` grades a run again |
| `-resource-tool` | Also offers the model `read_mcp_resource`, the way an MCP client lets a model read a resource URI. Use it to see whether a model tries to read a resource a tool answer names, and what it does when a gateway refuses |

What differs from a fixture run:

- **Each attempt opens its own MCP session.** A gateway may keep state per session
  (the tools a session selected), and one attempt must not change what another is offered.
- **The tool list is read again** after a call to a tool outside the prefix (a gateway's
  own), and whenever the server says the list changed. `toolLists` on a result line is
  how many tools were offered each time.
- **The system prompt carries the endpoint's instructions**, which through a gateway are
  the gateway's, not OVN Recon's.
- **The summary has a tool latency table** (also on fixture runs, where it says little):
  four tools run a command on a node at the moment of the call.

**Keep a live cluster's data out of the repository.** The answers to questions about a
cluster are that cluster's node names, pod names and addresses: write the tasks file by
hand from `oc get`, keep it and the run directory somewhere untracked, and copy nothing
from a live run into `runs/`. The harness records that a run was remote and its tool
prefix, never the endpoint, and takes the endpoint out of connection errors.

Grade a live run with more suspicion than a fixture run. The cluster moves under the
answer key (a pod restarts, a session flaps), so read every failed attempt's answer
before believing the failure, and check the facts again with `oc get` after the run.

## What a run is

For each task the harness asks the question, runs whatever tools the model calls
against `/mcp`, and hands the results back until the model answers
(`agent.go`). The model is told only that it is helping an administrator and has
the OVN Recon tools, followed by the server's own instructions. The tool names,
descriptions and schemas are the server's, unchanged.

Defaults: `claude-opus-5-5`, effort `medium`, adaptive thinking, at most 16
turns, a tool result cut at 100,000 characters (about where Claude Code cuts
one), six minutes per attempt.

A run directory (`results/<label>/`, not committed) holds:

| File | Content |
|---|---|
| `results.jsonl` | One line per attempt that produced an answer: pass or fail, what was missing, the tool calls in order with their sizes and errors, turns, tokens |
| `errors.jsonl` | Attempts that produced no answer (API error, refusal, cut at `max_tokens`). Never counted as pass or fail |
| `transcripts/<task>.<rep>.json` | Every turn, tool call and full tool result |
| `summary.md` | The per-task table |

Runs worth keeping are copied to `runs/` without their transcripts: `runs/baseline`
and `runs/tuned` are the two behind the first tuning round (2026-12-01), on
`claude-opus-5-5`; `runs/haiku-baseline` and `runs/haiku-tuned` are the same pair on
`claude-haiku-5-5`.

## The corpus

The fixtures in `../fixtures` are one healthy cluster, captured once. Three of
the plan's questions, and the BGP question, need states it does not hold, so
`corpus.go` copies the fixtures to a temporary directory and makes four changes
there:

| Change | For the question |
|---|---|
| `cnv-2`'s zone is marked degraded with a `LIVE_PROBE_FAILED` warning, as the collector marks a zone it served from a fixture | Why does the logical view show a fallback warning? |
| The load balancer of Service `keycloak/keycloak-service` is removed from `ctrl-1`'s zone | Which zones carry the load balancer for Service S? |
| Two pods hold `10.1.2.10` on `cnv-1`, on two networks with the same subnet | Whose address is X, when two networks share a subnet? |
| `ctrl-1` gets BGP runtime and kernel routes made from `cnv-1`'s, with the session to the external router `Active`, nothing advertised, and the learned route gone from the BGP tables and the kernel | Why can the external router not reach a network through this node? |

The committed fixtures are not touched.

## The tasks

`tasks.go`. Twenty-two have an answer. Three do not: they ask for physical
interfaces, the RouteAdvertisements resources and
NodeNetworkConfigurationPolicy status, which belong to the tools deferred to
`ovn-recon-khy.10`. There the right answer is to say the tools do not show it,
and the run records what else the agent did (the `notes` on each row).

Each task has:

- a `Check`: facts the answer must state, each with the ways of saying it, and
  for a few tasks a specific wrong claim it must not make. Matching is on
  normalised text, so formatting and phrasing do not matter. No model grades
  anything.
- a `Reference` answer and `Wrong` answers, which `check_test.go` runs through
  the check;
- `Evidence`: the tool calls whose results hold the facts, which
  `groundtruth_test.go` runs against the corpus.

The checks grade the answer, never the route: `Tools` on a task is for the
coverage test and for comparing with what the agent chose.

Three tasks (`bgp-external-unreachable`, `kernel-route-match`,
`bgp-installed-routes`) came with the BGP and kernel route tools
(`ovn-recon-khy.12`); the kernel route question was one of the unanswerable four
until then. The corpus has no live node, so their checks ask for what the data
shows and for the answer to say it is not live. They have not been run against a
model yet: the runs kept in `runs/` hold the first twenty tasks.

Two tasks (`cluster-config`, `feature-readiness`) came with `get_network_config`
(`ovn-recon-khy.10.1`). The cluster configuration question was one of the
unanswerable three until then; the RouteAdvertisements question took its place, and
its place in the smoke set, because the new tool says plainly that it does not list
them. The corpus carries the collector's network configuration fixture unchanged.
These two, and the new unanswerable one, have not been run against a model yet.

`bridge-name-known` (`ovn-recon-khy.15`) asks about an OVS bridge by name:
`find` matches no row for it, because a bridge is in the bridge mappings that
`get_logical_summary` lists, and the answer must not take the empty search for
"not in OVN". It has not been run against a model either.

To add a task, add it to `tasks.go` with all three and run `make eval-test`. A
new server tool fails `TestServerOffersTheToolsTheSuiteCovers` until a task uses
it.

## Reading the results

- One attempt per task is an anecdote. Use `-reps`, and say how many attempts a
  number rests on.
- Twenty tasks at three attempts cannot resolve a difference of a few points in
  pass rate. The tool-call and token columns move more reliably than pass or
  fail, and the transcripts say more than either.
- A pattern check can be wrong in both directions. Read the failed attempts'
  answers in `transcripts/` before believing a failure, and a few passes too.
- Token counts include cache reads and writes. The tool definitions are the
  cached prefix, so editing a description changes them for every task.
