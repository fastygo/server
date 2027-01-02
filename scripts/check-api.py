#!/usr/bin/env python3
"""Check exported Go APIs against the latest v0 tag or .project/api-baseline."""

import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

BASELINE_FILE = ".project/api-baseline"
ALLOW_FILE = ".project/api-breaking-changes.allow"
ADR_RE = re.compile(r"^\.project/ADR-[0-9]{4}-[^/]+\.md$")
TAG_RE = re.compile(
    r"^v0\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    r"(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?"
    r"(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$"
)


def run(args, cwd=None, check=True):
    env = dict(os.environ, GOWORK="off")
    p = subprocess.run(args, cwd=cwd, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if check and p.returncode != 0:
        raise RuntimeError(f"command failed ({p.returncode}): {' '.join(args)}\n{p.stdout}{p.stderr}")
    return p


def git(*args, check=True):
    return run(["git", *args], check=check).stdout


def version_key(tag):
    m = TAG_RE.fullmatch(tag)
    if not m:
        return None
    pre = m.group(3)
    if pre is None:
        pre_key = (1, ())
    else:
        parts = []
        for part in pre.split("."):
            if part.isdigit():
                parts.append((0, int(part), ""))
            else:
                parts.append((1, 0, part))
        pre_key = (0, tuple(parts))
    return (int(m.group(1)), int(m.group(2)), pre_key, tag)


def select_baseline():
    # Only tags in the history of the checked-out commit are relevant.
    tags = git("tag", "--list", "v0.*", "--merged", "HEAD").splitlines()
    candidates = [t for t in tags if version_key(t) is not None]
    if candidates:
        tag = max(candidates, key=version_key)
        sha = git("rev-parse", "--verify", f"refs/tags/{tag}^{{commit}}").strip()
        return sha, f"tag {tag}"
    path = Path(BASELINE_FILE)
    if not path.is_file():
        raise RuntimeError(f"{BASELINE_FILE} is missing and no v0.* tag exists")
    sha = path.read_text(encoding="utf-8").strip()
    if not re.fullmatch(r"[0-9a-f]{40}", sha):
        raise RuntimeError(f"{BASELINE_FILE} must contain one full commit SHA")
    git("cat-file", "-e", f"{sha}^{{commit}}")
    return sha, BASELINE_FILE


def old_file(sha, path):
    p = run(["git", "show", f"{sha}:{path}"], check=False)
    return p.stdout if p.returncode == 0 else ""


def entries(text):
    out = set()
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("- "):
            line = line[2:].strip()
        out.add(line)
    return out


def approvals(sha):
    changed = git("diff", "--name-only", "--diff-filter=ACMR", "--no-renames", "-z", sha, "--", ".project").split("\0")
    adrs = []
    for path in changed:
        p = Path(path)
        if ADR_RE.fullmatch(path) and p.is_file() and p.read_text(encoding="utf-8").strip():
            adrs.append(path)
    p = Path(ALLOW_FILE)
    current = entries(p.read_text(encoding="utf-8")) if p.is_file() else set()
    allowed = current - entries(old_file(sha, ALLOW_FILE))
    return sorted(adrs), allowed


def export(apidiff, directory, output):
    module = run(["go", "mod", "edit", "-json"], cwd=directory).stdout
    import json
    module_path = json.loads(module)["Module"]["Path"]
    p = run([apidiff, "-m", "-w", str(output), module_path], cwd=directory)
    for line in p.stderr.splitlines():
        if not line.startswith("Ignoring internal package "):
            print(line, file=sys.stderr)


def compare(apidiff, sha, tmp):
    baseline = Path(tmp) / "baseline"
    old = Path(tmp) / "old.api"
    new = Path(tmp) / "new.api"
    git("worktree", "add", "--detach", str(baseline), sha)
    try:
        export(apidiff, baseline, old)
        export(apidiff, Path.cwd(), new)
        out = run([apidiff, "-m", "-incompatible", str(old), str(new)]).stdout
        return sorted(entries(out))
    finally:
        run(["git", "worktree", "remove", "--force", str(baseline)], check=False)


def evaluate(changes, adrs, allowed):
    if not changes:
        print("OK: no incompatible API changes.")
        return 0
    print("Incompatible API changes:")
    for change in changes:
        print(f"- {change}")
    if adrs:
        print("Allowed by ADR changes since the baseline: " + ", ".join(adrs))
        return 0
    missing = [c for c in changes if c not in allowed]
    if not missing:
        print(f"Allowed by new entries in {ALLOW_FILE}.")
        return 0
    print("Undocumented incompatible API changes:", file=sys.stderr)
    for change in missing:
        print(f"- {change}", file=sys.stderr)
    print(
        f"Restore the API, or document the change in an added or updated .project/ADR-NNNN-*.md, "
        f"or add each exact line to {ALLOW_FILE}. See README.md (API compatibility).",
        file=sys.stderr,
    )
    return 1


def main():
    try:
        root = run(["git", "rev-parse", "--show-toplevel"]).stdout.strip()
        os.chdir(root)
        apidiff = os.environ.get("APIDIFF") or shutil.which("apidiff")
        if not apidiff:
            raise RuntimeError("apidiff not found; set APIDIFF to the apidiff binary")
        apidiff = str(Path(apidiff).resolve())
        sha, source = select_baseline()
        print(f"API baseline: {sha} ({source})", flush=True)
        with tempfile.TemporaryDirectory(prefix="fastygo-apidiff-") as tmp:
            changes = compare(apidiff, sha, tmp)
        adrs, allowed = approvals(sha)
        return evaluate(changes, adrs, allowed)
    except (RuntimeError, OSError, ValueError) as e:
        print(f"FAIL: {e}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
