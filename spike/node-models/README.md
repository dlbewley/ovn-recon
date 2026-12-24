# Spike: the findings engine and derived models under plain Node

Evidence for the decision bead `ovn-recon-khy.11` (option B: run the plugin's
TypeScript models server-side). It is not the decision and it is not a server.
The findings, the numbers and the two cost lists are in the bead's notes; this
file says how to reproduce them.

Nothing under `src/` or `collector/` is changed, and nothing is added to
`package.json`. Everything here uses Node, the `typescript` and `expect` packages
already in `node_modules`, and, for the bundle only, `esbuild` fetched by `npx`.
No cluster is contacted: every input is a fixture the Jest suites already read.

Run everything from the repository root, after `npm install`.

## What is here

| File | What it does |
|---|---|
| `graph.mjs` | Walks the imports that survive compilation from each entry point (the findings engine and every derived model) and flags React, PatternFly, the console SDK, assets and browser globals, with the import chain that reaches each. |
| `loader.mjs` | Two `module.registerHooks` hooks that let Node load `src/` as it is: add the missing file extension, and transpile `.ts`/`.tsx` one file at a time with `ts.transpileModule`. |
| `run-tests.mjs` | Runs the repository's own `*.test.ts` files for the engine and the models with a thirty-line `describe`/`it` and the standalone `expect` package: no Jest runner, no ts-jest, no jsdom, no `jest.setup.js`. |
| `evaluate.ts` | The server-shaped program: imports the shipped modules, reads fixtures as JSON, evaluates one cluster's worth (physical findings for ten nodes, logical findings for four zones, the network configuration model three times, the address book, the masquerade model), and checks 15 values the Jest suites assert for the same fixtures. Exits 1 on a difference. |
| `build.sh` | Bundles `evaluate.ts` and its imports into `dist/evaluate.cjs` and a minified copy with esbuild. `dist/` is not committed. |
| `measure.mjs` | Cold start, memory and evaluation time, median of 15 fresh processes, for transpile-on-load and for the bundle. |

## Reproduce

```bash
node spike/node-models/graph.mjs
```

```bash
node --import ./spike/node-models/loader.mjs spike/node-models/run-tests.mjs
```

```bash
node --import ./spike/node-models/loader.mjs spike/node-models/evaluate.ts
```

```bash
sh spike/node-models/build.sh
```

```bash
node spike/node-models/measure.mjs
```

To compare the test counts with Jest, run Jest on the files `run-tests.mjs` lists
(`--json` prints them) and compare passed tests per file.

Loader switches, all environment variables:

- `SPIKE_STUB_SDK=1` replaces `@openshift-console/dynamic-plugin-sdk` with an object of
  no-op functions, as the Jest suites' mocks do. With it the modules that reach the
  drawer code load too, bringing React and PatternFly with them.
- `SPIKE_NATIVE=1` leaves `.ts` to Node's own type stripping, to show what that mode
  cannot load (it fails on the first type-only import not written `import type`).
- `SPIKE_TRACE=<file>` writes every module loaded.

## Why this way of running it

`ts.transpileModule` in a load hook was chosen for the comparison because it needs
nothing that is not already installed and compiles the way ts-jest and ts-loader do,
one file at a time with no type check. It is not how a server should start: it holds
the TypeScript compiler in the process. The esbuild bundle is the shape a server
would ship, one CommonJS file with no `node_modules` beside it. `tsx` and `ts-node`
would each have worked and were not needed.

`loader.mjs` needs Node 22.15 or later (`module.registerHooks`). The bundle does not.

## Results on 2026-12-23 (Node 26.13.1, an Apple silicon laptop)

Import graph, compiled imports only:

- Clean, no React, PatternFly, SDK, asset or browser global anywhere in the closure:
  `src/insights/index.ts` (the evaluator, the registry and all 33 rules: 63 files),
  `cnoConfigModel.ts`, `cnoAppliedModel.ts`, `masqueradeIps.ts`, `masqueradeLayoutModel.ts`,
  `bgpModel.ts`, `nodeVisualizationSelectors.ts`, `topology/context.ts`.
- React and react-router through one file: `addressBook.ts` and `clusterSearchModel.ts`
  reach `components/useSelectParam.ts` (three pure string helpers beside a hook), by
  way of `routes.ts`. They load and run under Node as they are.
- The drawer's React and PatternFly, and the console SDK: `networkPageModel.ts`,
  `networkScopeModel.ts` and `insights/links.ts` import one function from
  `topology/registry.ts`, which imports `baseFacts` from `topology/facts.tsx`;
  `nodeVisualizationModel.ts` imports `NODE_TYPES` from `topology/descriptors.tsx`.
  These do not load under plain Node: the SDK ships ES modules with directory imports
  that only a bundler resolves.

Tests, against Jest on the same 68 files (887 tests, all passing):

| Mode | Files that load | Tests passing | Same count per file as Jest |
|---|---|---|---|
| Plain Node, `src/` unchanged | 54 | 616 | all 54 |
| `SPIKE_STUB_SDK=1`, `src/` unchanged | 66 | 801 | all 66 |
| Plain Node, a scratch copy of `src/` with two moves (below) | 65 | 798 | all 65 |

No test that loaded failed in any mode. The two files that never load call `jest.fn`
or `jest.spyOn`, which this harness does not provide.

The two moves, tried on a copy outside the repository and not made here: `baseFacts`
out of `topology/facts.tsx` into a `.ts` file of its own, and the pure half of
`components/useSelectParam.ts` into a `.ts` file that `routes.ts` imports. With them
`networkPageModel.ts`, `topology/registry.ts` (the drawer facts), `insights/links.ts`
and `addressBook.ts` load with no React and no stub.

`evaluate.ts`: 15 of 15 checks equal what the Jest suites assert.

| | Wall, spawn to exit | RSS | Heap used |
|---|---|---|---|
| `node -e 0` | 97 ms | | |
| Bundle (`dist/evaluate.cjs`, 367 KB) | 143 ms | 45 MB | 17 MB |
| Bundle minified (162 KB, 53 KB gzipped) | 138 ms | 37 MB | 11 MB |
| Transpile on load | 595 ms | 226 MB | 40 MB |

Each row reads 2.5 MB of fixtures and evaluates once. The first evaluation takes
about 30 ms; a warm one 11 ms (median of 20, over freshly parsed inputs, so nothing
is served from the evaluator's cache). Repeating the ten NodeNetworkStates to 100 and
500 nodes gives 12 ms and 20 ms. After 20 evaluations in one process RSS was 170 to
185 MB with V8's default heap limits and 38 MB of heap in use.

The same bundle built with `--target=node18` gave the same answers on Node 18.20.8,
20.20.2 and 22.24.0.

## After the two moves were made (`ovn-recon-khy.10.3`, 2026-12-24, Node 26.13.1)

`baseFacts` is now in `src/topology/baseFacts.ts` and the pure half of the `select`
parameter in `src/components/selectParam.ts`. Re-run on `src/` as it is, no scratch copy:

- `graph.mjs`: every entry point is clean except `nodeVisualizationModel.ts`, which
  still reaches `topology/descriptors.tsx` (React and `@patternfly/react-icons`) and
  nothing else. The union of all entry points fell from 100 files to 86;
  `networkPageModel.ts` from 52 files to 26.
- `run-tests.mjs`, plain Node, no stub: 65 of 68 files load and 798 tests pass, none
  fail (before the moves, measured the same day: 54 files and 616 tests). The three
  that do not load: `nodeVisualizationLayout.test.ts` and `topology/facts.test.ts`
  call `jest.fn` or `jest.spyOn`, and `topology/drawerIdentity.test.ts` imports the
  drawer's React code and with it the console SDK.
- `evaluate.ts`: 15 of 15 checks.

The list of modules that must stay loadable is `src/nodeSafeModules.json`, checked
under Jest by `src/nodeSafeModules.guard.test.ts`. `ENTRY_POINTS` in `graph.mjs` is
the spike's own, older list and is not read by the guard.

## What this does not show

- The fixtures are small. The ten NodeNetworkStates are trimmed to about 1 KB each and
  the full-size one has 22 interfaces; a real node's is far larger. The zone snapshots
  (2.4 MB for four zones, one of them a stub) are the realistic part. The scaling
  figures are a lower bound, not a prediction for a large cluster.
- `networkPageModel.ts` and the graph model were loaded (with the stub, and in the
  scratch copy) and their tests pass, but `evaluate.ts` does not call them.
- Nothing here fetches inputs. Watching or listing the Kubernetes kinds and calling
  the collector's REST routes, which is most of a server, is not built or measured.
- Memory was read from `process.memoryUsage()` on macOS, not in a container with a limit.
- Node's own type stripping (no compiler at all) was not made to work: a type check
  with `verbatimModuleSyntax` counts 215 imports in 50 files that would need the
  `type` keyword, and `.tsx` is not supported by it.
