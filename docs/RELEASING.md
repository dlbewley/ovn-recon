# Releasing OVN Recon

This is the one procedure for cutting a release, prerelease or stable. Follow the steps
in order and run each command exactly as written. Every step says what you should see;
if you see something else, **stop and report it** rather than improvising. The section
[When something goes wrong](#when-something-goes-wrong) covers the known failures.

One tag releases everything together: the plugin, the collector, the collector's models
sidecar, the operator, its bundle and the catalog. There is no way to release one
component alone.

## Rules that are never broken

1. **Never reuse a version.** If a release went wrong after the tag was pushed, cut the
   next version. Re-tagging overwrites images that clusters may already run.
2. **Never run `git push --tags` or `git push --follow-tags`.** They can push old tags
   sitting in your clone and re-release an old version. Push the one tag by name (step 7).
3. **Never pass `--allow-downgrade`** to the catalog tooling. If it refuses your version,
   the version is wrong (see step 2).
4. **Commit exactly three files** (step 6). Nothing else belongs in a release commit.
5. **Do not release with unmerged work in mind.** A release is whatever `origin/main`
   holds when you start. Merging pull requests is the maintainer's job, not this
   procedure's.

## Before you start

You need `git`, `gh` (logged in, with push access), `npm`, `make`, `python3`, `jq` and
`oc`, plus network access to quay.io and github.com. Run everything from the root of the
repository, in a normal clone or in a git worktree; the steps work in both.

### Check that every image repository exists

A release pushes to six repositories on quay.io. If one is missing, the release is cut
before anyone finds out. Check before you start:

```bash
for img in ovn-recon ovn-collector ovn-collector-models ovn-recon-operator ovn-recon-operator-bundle bewley-operator-catalog; do echo "$(curl -s -o /dev/null -w '%{http_code}' "https://quay.io/api/v1/repository/dbewley/${img}") ${img}"; done
```

Every line must start with `200`. A `401` or `404` means that repository does not exist
or is private: stop and ask the maintainer to create it. This cannot show whether the CI
account may *write* to a repository, so when a pull request since the last release added
a new image, also ask the maintainer to confirm that the CI robot account has **Write**
on it. If the workflows start pushing an image this list does not name, add it here and
to the image check in step 9.

## Step 1. Look at what is already released

```bash
git fetch origin
```

```bash
gh release list --limit 5
```

The first line is the newest release. Write down its tag; step 2 needs it. If the newest
release was published in the last hour, another session may be mid-release: stop and ask.

## Step 2. Choose the version

The version is written **without** a leading `v` in commands (`1.0.9-b0`); the tag is the
same with a `v` in front (`v1.0.9-b0`).

| Newest release | You were asked for | Next version |
|---|---|---|
| a prerelease whose last number is 0 to 8, such as `v1.0.9-a3` or `v1.0.9-b0` | a prerelease | add one to the last number: `1.0.9-a4`, `1.0.9-b1` |
| a prerelease ending in `a9` | a prerelease | move to the next letter at 0: `1.0.9-b0` |
| a prerelease ending in `b9` or later letters at 9 | a prerelease | **stop and ask the maintainer** which scheme comes next |
| a stable release, such as `v1.0.9` | a prerelease | the next patch at `a0`: `1.0.10-a0` |
| a prerelease, such as `v1.0.9-b2` | a stable release | drop the suffix: `1.0.9` |
| a stable release | a stable release | **ask the maintainer** for the number |

Why never `a10`: version order compares `a10` and `a9` as text, so `a10` sorts *below*
`a9`. The catalog tooling refuses it as a downgrade, and it is right to.

A version with a `-` in it is a prerelease. A version without one is stable. That one
character decides which channels and image tags the release moves (see
[What a release publishes](#what-a-release-publishes)).

Set the version for the rest of the procedure. Every later command reads `$V`, so run
this in the same shell you will use for the other steps, and run it again if you open a
new shell:

```bash
V=1.0.9-b0
```

## Step 3. Make a release branch from `origin/main`

```bash
git checkout -b release/v$V origin/main
```

```bash
git status --short
```

`git status --short` must print nothing. If it prints anything, stop: the working tree
has changes that do not belong in a release.

Do not use `git checkout main`. In a worktree it fails, and in a normal clone a stale
local `main` would release old code.

## Step 4. Bump the version

```bash
npm version $V --no-git-tag-version
```

Expect two lines: `Updated consolePlugin.version from ... to <version>` and `v<version>`.
This changes `package.json` and `package-lock.json` and creates no commit and no tag.

## Step 5. Add the release to the operator catalog

The catalog file in git is the source of truth. The release workflow fails if the new
version is not already in it.

```bash
LB="$(cd "$(git rev-parse --git-common-dir)/.." && pwd)/operator/bin"
```

```bash
make -C operator release-prep VERSION=$V LOCALBIN="$LB"
```

The first line points the build at the tool directory of the main clone, so a worktree
does not download its own copies. Expect, near the end:

```text
channel latest: added ovn-recon-operator.v<version> replacing ... skipping ...
FBC valid: catalog
Prepared v<version>. Commit operator/catalog/ (and the plugin version bump), then tag with -a.
```

A stable version also prints a `channel stable:` line. If you see `downgrade` or
`sorts below`, the version from step 2 is wrong: run `git checkout -- .` to undo, go
back to step 2, and do not work around it.

`release-prep` rewrites some generated operator files as a side effect. Put them back:

```bash
git checkout -- operator/bundle.Dockerfile operator/bundle/metadata/annotations.yaml operator/config/manager/kustomization.yaml operator/config/manager/manager.yaml
```

Now check the working tree:

```bash
git status --short
```

It must list **exactly these three files** and nothing else:

```text
 M operator/catalog/ovn-recon-operator/catalog.json
 M package-lock.json
 M package.json
```

If another file is listed, restore it with `git checkout -- <file>` when it is under
`operator/bundle/` or `operator/config/`; for anything else, stop and report.

Then check the catalog change against the published catalog:

```bash
make -C operator catalog-fbc-verify LOCALBIN="$LB"
```

Expect `channel 'latest': +1 entries ['ovn-recon-operator.v<version>']`, then for
`stable` `+0 entries` (prerelease) or `+1 entries` (stable release), then `OK`. Anything
else, such as a removed entry or more than one added, means stop.

## Step 6. Commit

```bash
git add package.json package-lock.json operator/catalog/ovn-recon-operator/catalog.json
```

For a prerelease:

```bash
git commit -m "release: prepare v$V"
```

For a stable release use `git commit -m "release: v$V"` instead.

```bash
git show --stat --format=%H HEAD
```

It must show three files changed. Copy the first line, the full 40-character commit
hash; step 8 needs it.

## Step 7. Tag and push

First make sure nobody pushed to `main` while you worked:

```bash
git fetch origin && test "$(git rev-parse origin/main)" = "$(git rev-parse HEAD~1)" && echo SAFE
```

If it does not print `SAFE`, `main` has moved. Delete the branch
(`git checkout --detach && git branch -D release/v$V`) and start again from step 1.

```bash
git tag -a v$V -m v$V
```

```bash
git push origin HEAD:main refs/tags/v$V
```

This pushes the one commit to `main` and the one tag, and nothing else. Expect two lines:
`HEAD -> main` and `[new tag] v<version> -> v<version>`. The push is the point of no
return: from here on rule 1 applies.

## Step 8. Wait for the six workflow runs

The push starts six runs: `Build and Test`, `Operator Release` and `Collector Release`,
each once on `main` and once on the tag. All of them must succeed. They usually take 7
to 15 minutes; allow 30.

Put the full commit hash from step 6 in `SHA`. A shortened hash returns nothing, with no
error:

```bash
SHA=$(git rev-parse HEAD)
```

```bash
gh run list --commit $SHA --json name,headBranch,status,conclusion --jq '.[] | "\(.name) | \(.headBranch) | \(.status) | \(.conclusion)"'
```

Run the second command again every few minutes until there are six lines and every
line ends `completed | success`. Fewer than six lines right after the push is normal;
wait a minute.

If a line ends `completed | failure`, go to
[When something goes wrong](#when-something-goes-wrong). Do not carry on to step 9.

## Step 9. Check what was published

Do all four checks. Workflows that passed are not proof: only these checks show the
release is installable.

**The GitHub release exists:**

```bash
gh release view v$V --json tagName,isPrerelease,publishedAt
```

`isPrerelease` must be `true` for a version with a `-`, `false` for a stable one.

**The catalog's head is the new version and names the right images:**

```bash
"$LB/opm" render quay.io/dbewley/bewley-operator-catalog:latest > /tmp/ovn-recon-catalog.json
```

```bash
jq -r 'select(.schema=="olm.channel") | .entries as $e | "\(.name): \(([$e[].name] - [$e[] | (.replaces // empty), (.skips // [])[]]) | join(","))"' /tmp/ovn-recon-catalog.json
```

This prints each channel's head. The `latest` line must read
`latest: ovn-recon-operator.v<version>`. For a stable release the `stable` line must name
the new version too; for a prerelease `stable` must still name the last stable release.

```bash
jq -r --arg n "ovn-recon-operator.v$V" 'select(.schema=="olm.bundle" and .name==$n) | .image, .relatedImages[].image' /tmp/ovn-recon-catalog.json
```

Expect five lines, every one ending `:v<version>`: `ovn-recon-operator-bundle`,
`ovn-collector-models`, `ovn-collector`, `ovn-recon-operator` and `ovn-recon`. No output,
a line ending `:dev`, or a missing image means the release is broken: report it.

**Every image exists** (the braces around `img` matter in zsh):

```bash
for img in ovn-recon ovn-collector ovn-collector-models ovn-recon-operator ovn-recon-operator-bundle; do oc image info --filter-by-os linux/amd64 "quay.io/dbewley/${img}:v$V" 2>/dev/null | grep -m1 Digest || echo "MISSING ${img}"; done
```

Expect five `Digest:` lines and no `MISSING`.

**Stable releases only, the `latest` image tags moved:** for `ovn-recon`, `ovn-collector`,
`ovn-collector-models` and `ovn-recon-operator`, the digest of `:latest` must equal the
digest of `:v<version>`. A prerelease must leave `:latest` alone.

## Step 10. Report

Say which version was released, that the six workflow runs passed, and the result of each
check in step 9. Say plainly if a check was skipped or failed. A cluster subscribed to
the catalog's `latest` channel with automatic approval installs the new head at its next
catalog poll, typically within an hour; checking a particular cluster is outside this
procedure.

The `release/v<version>` branch is local only and can be deleted.

## What a release publishes

| | Prerelease (`1.0.9-b0`) | Stable (`1.0.9`) |
|---|---|---|
| Images tagged `:v<version>` | plugin, collector, models sidecar, operator, bundle | the same |
| Image tag `:latest` | not moved | moved to this release |
| Catalog channel `latest` | new head | new head |
| Catalog channel `stable` | unchanged | new head |
| GitHub release | marked pre-release | marked latest |

A new catalog entry replaces the last stable release and skips every earlier prerelease
of its series, so a cluster jumps straight to the head from whatever it runs.

All images are multi-arch (linux/amd64 and linux/arm64). Old prerelease images expire and
`cleanup-prereleases.yaml` prunes them daily.

## When something goes wrong

**Before the push (steps 1 to 6):** nothing is published. Undo with
`git checkout -- .`, delete the branch, and start again.

**A workflow failed after the push.** Read the failed step first:

```bash
gh run list --commit $SHA --json name,databaseId,conclusion --jq '.[] | select(.conclusion=="failure") | "\(.databaseId) \(.name)"'
```

```bash
gh run view <id> --log-failed | tail -40
```

- **A download or registry error** (HTTP 502 or 504, a timeout, `syntax error near
  unexpected token '<'` from a tool that was downloaded as an error page): it is
  transient. Re-run the failed jobs and go back to step 8:

  ```bash
  gh run rerun <id> --failed
  ```

- **`401 Unauthorized`, `unauthorized: access to the requested resource is not
  authorized` or `denied` while pushing an image:** the CI account cannot write to that
  image repository on quay.io. Only the maintainer can fix it. The repository needs
  three things, and each missing one fails the push on its own: it must **exist**, it
  must be **public**, and the CI robot account (the one named by the `QUAY_USER` secret,
  listed under each existing repository's Settings, User and Robot Permissions) must
  have **Write** on it. Creating the repository does not grant the robot anything. At
  `v1.0.9-b0` the new `ovn-collector-models` repository was first missing, then created
  without the robot's permission, and the push failed both times.

  Report all three requirements at once and wait. Once the maintainer says it is fixed,
  re-run the failed jobs as above; the same version is still good, because the re-run
  publishes what the tag describes. A re-run rebuilds and re-pushes every image of that
  workflow, so their digests change; that is expected.

  Until then the release is **half published**: the catalog already offers the new
  version, and a cluster that installs it cannot pull the missing image. Say so in the
  report.

- **`... is not present in the committed file-based catalog`:** step 5 was skipped or
  its file was not committed. The images for this version are already published, so do
  not re-tag. Cut the next version, doing every step.

- **Anything else** (a test failure, a build error): report it with the log lines. Do
  not re-tag and do not push a fix under the same version. A re-run uses the workflow
  files as they were at the tag, so a fix merged to `main` afterwards cannot rescue an
  existing tag; the fix goes out in the next version.

**Workflows passed but a step 9 check failed.** The image workflows push before the
catalog step, so a release can have images and a GitHub release but no catalog entry.
Report exactly which check failed. The remedy is the next version, never a re-tag.

**`npm version` says the version already exists, or the push says the tag already
exists.** Someone released it first. Start again from step 1.

## Why the steps are the way they are

- **GitHub ignores `paths:` filters on tag pushes.** A tag builds and releases every
  component whatever the commit touched, which is why the catalog entry is always needed.
- **`--follow-tags` pushes only annotated tags, and every unpushed one.** A tag made
  without `-a` is silently skipped while an old annotated tag in the clone is pushed
  instead. Hence `git tag -a` and a push that names the tag.
- **CI regenerates the bundle.** The four files restored in step 5 are stamped by the
  release workflow itself; committing local copies would only add noise and conflicts.
- **`release-dryrun.yaml`** runs the bundle and catalog path without publishing, weekly
  and on pull requests that touch it, so a broken release path shows up before a tag.
