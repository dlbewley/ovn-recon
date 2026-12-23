#!/usr/bin/env python3
"""Verify the file-based catalog is internally sound and has not regressed.

Two independent checks:

  INTEGRITY (always, offline)
    Every channel has exactly one head, every entry reaches that head through
    replaces or skips edges, and no edge points at an entry that is not
    present. A forked or broken graph strands users on a version with no
    upgrade path.

  REGRESSION (with --ref, needs network)
    Diffs the local catalog against a published catalog image. The change must
    be ADDITIVE: no bundle removed, no image ref changed on a pre-existing
    bundle, no edge rewritten on a pre-existing STABLE entry, default channel
    unchanged. That is what makes "existing users are unaffected" a checked
    fact rather than an assumption.

    Prerelease entries may be rewired as long as they still reach the head.
    Rewiring a prerelease from "replaces the previous prerelease" to "skipped
    by the head" only adds an upgrade path for whoever sits on it; it never
    removes one. Stable entries are what released users sit on, so their edges
    stay immutable.

  LIFECYCLE (always, offline)
    lifecycle.json, beside catalog.json, is what the OpenShift console reads
    for the Installed Operators "Cluster compatibility" and "Support" columns
    (schema io.openshift.operators.lifecycles.v1alpha1, OpenShift 5.0 on). The
    console picks the entry whose name is the installed version's MAJOR.MINOR,
    so the stream of every channel head must have one, naming the OpenShift
    versions it runs on; without it the column shows "-". The file must hold
    exactly one document for the package: the console refuses two.

Exit non-zero if any check fails. Uses only the Python standard library.
"""

import argparse
import datetime
import json
import os
import re
import subprocess
import sys


def iter_json(text):
    dec = json.JSONDecoder()
    i = 0
    while True:
        while i < len(text) and text[i].isspace():
            i += 1
        if i >= len(text):
            return
        obj, i = dec.raw_decode(text, i)
        yield obj


POLICY_PATHS = ("~/.config/containers/policy.json", "/etc/containers/policy.json")


def require_signature_policy():
    """opm pulls through containers/image, which refuses to run without a policy file.

    There is no flag or environment variable to point at one; only these two
    paths are consulted. Fail with the fix rather than letting opm emit its
    own message, which does not say what the file should contain.
    """
    if any(os.path.exists(os.path.expanduser(p)) for p in POLICY_PATHS):
        return
    sys.exit(
        "no container signature policy found, so the published-catalog diff cannot pull.\n"
        "opm looks only at " + " or ".join(POLICY_PATHS) + " (no flag, no env var).\n"
        "\nCreate the permissive default that podman and skopeo also use:\n"
        "  mkdir -p ~/.config/containers && \\\n"
        "    printf '{\"default\":[{\"type\":\"insecureAcceptAnything\"}]}' > ~/.config/containers/policy.json\n"
        "\nOr skip the published diff and run the offline integrity check only:\n"
        "  make catalog-fbc-verify CATALOG_REF="
    )


def render(opm, ref):
    proc = subprocess.run([opm, "render", ref, "-o", "json"],
                          stdout=subprocess.PIPE, text=True)
    if proc.returncode != 0:
        sys.exit(f"opm render failed for {ref}; see error above")
    return list(iter_json(proc.stdout))


def load(path):
    with open(path) as f:
        return list(iter_json(f.read()))


def channels(objs):
    """{channel: {entry: {"replaces": str|None, "skips": [..]}}}"""
    return {c["name"]: {e["name"]: {"replaces": e.get("replaces"), "skips": sorted(e.get("skips", []))}
                        for e in c.get("entries", [])}
            for c in objs if c.get("schema") == "olm.channel"}


def is_prerelease(name):
    _, _, ver = name.partition(".v")
    return "-" in ver


def heads_of(entries):
    superseded = {v["replaces"] for v in entries.values() if v["replaces"]}
    for v in entries.values():
        superseded.update(v["skips"])
    return [n for n in entries if n not in superseded]


def reachable_from_head(entries, head):
    """Entries with an upgrade path to head, following replaces and skips backwards."""
    seen, stack = set(), [head]
    while stack:
        cur = stack.pop()
        if cur in seen or cur not in entries:
            continue
        seen.add(cur)
        if entries[cur]["replaces"]:
            stack.append(entries[cur]["replaces"])
        stack.extend(entries[cur]["skips"])
    return seen


def bundles(objs):
    return {b["name"]: b.get("image") for b in objs if b.get("schema") == "olm.bundle"}


def default_channel(objs):
    pkgs = [p for p in objs if p.get("schema") == "olm.package"]
    return pkgs[0].get("defaultChannel") if pkgs else None


def check_integrity(objs):
    problems = []
    chans = channels(objs)
    known = set(bundles(objs))
    if not chans:
        problems.append("no olm.channel objects found")
    for name, entries in sorted(chans.items()):
        heads = heads_of(entries)
        if len(heads) != 1:
            problems.append(f"channel {name!r}: expected exactly 1 head, found {len(heads)}: {sorted(heads)}")
            continue
        unreachable = sorted(set(entries) - reachable_from_head(entries, heads[0]))
        if unreachable:
            problems.append(f"channel {name!r}: no upgrade path to head for {unreachable}")
        for n, edges in sorted(entries.items()):
            r = edges["replaces"]
            if r and r not in entries:
                problems.append(f"channel {name!r}: {n} replaces {r}, which is not in the channel")
            for sk in edges["skips"]:
                if sk not in entries:
                    problems.append(f"channel {name!r}: {n} skips {sk}, which is not in the channel")
            if n not in known:
                problems.append(f"channel {name!r}: entry {n} has no olm.bundle object")
        skipping = sum(1 for e in entries.values() if e["skips"])
        print(f"  channel {name!r}: {len(entries)} entries, head {heads[0]}, all reachable"
              + (f", {skipping} entries carry skips" if skipping else ""))
    return problems


LIFECYCLE_SCHEMA = "io.openshift.operators.lifecycles.v1alpha1"
MINOR = re.compile(r"^\d+\.\d+$")


def stream_of(name):
    """'pkg.v1.0.9-a7' -> '1.0', the key the console looks a lifecycle entry up by."""
    m = re.match(r"^(\d+)\.(\d+)", name.partition(".v")[2])
    return f"{m.group(1)}.{m.group(2)}" if m else None


def parse_date(text):
    try:
        return datetime.date.fromisoformat(text)
    except (TypeError, ValueError):
        return None


def check_lifecycle(objs, docs):
    """docs: the objects of lifecycle.json; objs: the catalog's."""
    problems = []
    if any(o.get("schema") == LIFECYCLE_SCHEMA for o in objs):
        problems.append("catalog.json holds a lifecycle document; it belongs in lifecycle.json alone")
    docs = [d for d in docs if d.get("schema") == LIFECYCLE_SCHEMA]
    if len(docs) != 1:
        return problems + [f"lifecycle: expected exactly 1 {LIFECYCLE_SCHEMA} document, found {len(docs)}"]
    doc = docs[0]
    pkgs = [p.get("name") for p in objs if p.get("schema") == "olm.package"]
    if doc.get("package") not in pkgs:
        problems.append(f"lifecycle: package {doc.get('package')!r} is not the catalog's {pkgs}")

    streams = {}
    for v in doc.get("versions") or []:
        name = v.get("name")
        where = f"lifecycle: version {name!r}"
        if not isinstance(name, str) or not MINOR.match(name):
            problems.append(f"{where}: name must be MAJOR.MINOR")
            continue
        if name in streams:
            problems.append(f"{where}: listed twice")
        phases = v.get("phases") or []
        if not phases:
            problems.append(f"{where}: needs at least one phase")
        previous_end = None
        for ph in phases:
            start, end = parse_date(ph.get("startDate")), parse_date(ph.get("endDate"))
            if not ph.get("name") or start is None or end is None:
                problems.append(f"{where}: a phase needs a name and YYYY-MM-DD startDate and endDate: {ph!r}")
                continue
            if end < start:
                problems.append(f"{where}: phase {ph['name']!r} ends before it starts")
            if previous_end is not None and start != previous_end + datetime.timedelta(days=1):
                problems.append(f"{where}: phase {ph['name']!r} must start the day after the previous one ends")
            previous_end = end
        openshift = [p for p in v.get("platformCompatibility") or [] if p.get("name") == "openshift"]
        versions = openshift[0].get("versions") or [] if len(openshift) == 1 else []
        if len(openshift) != 1 or not versions:
            problems.append(f"{where}: needs one 'openshift' platformCompatibility entry with versions")
        for ocp in versions:
            if not isinstance(ocp, str) or not MINOR.match(ocp):
                problems.append(f"{where}: OpenShift version {ocp!r} must be MAJOR.MINOR")
        streams[name] = versions

    for chan, entries in sorted(channels(objs).items()):
        heads = heads_of(entries)
        if len(heads) != 1:
            continue  # the integrity check reports it
        stream = stream_of(heads[0])
        if stream not in streams:
            problems.append(
                f"lifecycle: channel {chan!r} head {heads[0]} is in stream {stream}, which has no entry; "
                "add it with the OpenShift versions it runs on (OPERATOR.md, 'Cluster compatibility in the console')")
        else:
            print(f"  channel {chan!r}: head stream {stream} on OpenShift {', '.join(streams[stream])}")
    return problems


def check_regression(old, new):
    problems = []
    oc, nc = channels(old), channels(new)
    ob, nb = bundles(old), bundles(new)

    if default_channel(old) != default_channel(new):
        problems.append(f"defaultChannel changed: {default_channel(old)!r} -> {default_channel(new)!r}")

    for name in sorted(set(oc) - set(nc)):
        problems.append(f"channel {name!r} was REMOVED")

    for name in sorted(set(oc) & set(nc)):
        o, n = oc[name], nc[name]
        for gone in sorted(set(o) - set(n)):
            problems.append(f"channel {name!r}: entry {gone} was REMOVED")
        heads = heads_of(n)
        reachable = reachable_from_head(n, heads[0]) if len(heads) == 1 else set()
        rewired = []
        for k in sorted(set(o) & set(n)):
            if o[k] == n[k]:
                continue
            if is_prerelease(k) and k in reachable:
                rewired.append(k)
                continue
            problems.append(f"channel {name!r}: edge rewritten on {k}: {o[k]!r} -> {n[k]!r}")
        added = sorted(set(n) - set(o))
        print(f"  channel {name!r}: +{len(added)} entries {added if added else ''}".rstrip())
        if rewired:
            print(f"  channel {name!r}: {len(rewired)} prerelease entries rewired (still reach the head): "
                  f"{rewired[0]} .. {rewired[-1]}")

    for gone in sorted(set(ob) - set(nb)):
        problems.append(f"bundle {gone} was REMOVED")
    for k in sorted(set(ob) & set(nb)):
        if ob[k] != nb[k]:
            problems.append(f"bundle {k}: image changed {ob[k]!r} -> {nb[k]!r}")
    for name in sorted(set(nc) - set(oc)):
        print(f"  channel {name!r}: NEW ({len(nc[name])} entries)")
    return problems


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--fbc", required=True, help="path to catalog.json")
    ap.add_argument("--lifecycle", help="path to lifecycle.json (default: beside --fbc)")
    ap.add_argument("--ref", help="published catalog image to diff against (e.g. quay.io/.../catalog:latest)")
    ap.add_argument("--opm", default="bin/opm")
    args = ap.parse_args()

    new = load(args.fbc)
    print(f"integrity: {args.fbc}")
    problems = check_integrity(new)

    lifecycle = args.lifecycle or os.path.join(os.path.dirname(args.fbc), "lifecycle.json")
    print(f"\nlifecycle: {lifecycle}")
    if os.path.exists(lifecycle):
        problems += check_lifecycle(new, load(lifecycle))
    else:
        problems.append(f"lifecycle: {lifecycle} is missing")

    if args.ref:
        require_signature_policy()
        print(f"\nregression vs {args.ref} (must be additive)")
        problems += check_regression(render(args.opm, args.ref), new)

    if problems:
        print("\nFAILED:")
        for p in problems:
            print("  -", p)
        sys.exit(1)
    print("\nOK")


if __name__ == "__main__":
    main()
