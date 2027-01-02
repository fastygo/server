#!/usr/bin/env python3
"""Run every native Go fuzz target. Usage: fuzz.py [duration] [parallel-targets]."""

import concurrent.futures
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def targets():
    found = []
    for p in sorted(ROOT.rglob("*_test.go")):
        rel = p.relative_to(ROOT)
        if ".git" in rel.parts or rel.parts[0] == "integration":
            continue
        for name in re.findall(r"^func (Fuzz\w*)\s*\(", p.read_text(encoding="utf-8"), re.M):
            found.append((f"./{rel.parent.as_posix()}", name))
    return found


def run(target, duration):
    pkg, name = target
    env = dict(os.environ, GOWORK="off")
    p = subprocess.run(
        ["go", "test", pkg, "-run", "^$", "-fuzz", f"^{name}$",
         "-fuzztime", duration, "-fuzzminimizetime", "5s", "-parallel", "2"],
        cwd=ROOT, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
    )
    return target, p.returncode, p.stdout


def main():
    duration = sys.argv[1] if len(sys.argv) > 1 else "15s"
    jobs = int(sys.argv[2]) if len(sys.argv) > 2 else 3
    found = targets()
    if not found:
        print("FAIL: no fuzz targets found", file=sys.stderr)
        return 1
    failed = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=jobs) as pool:
        futures = [pool.submit(run, t, duration) for t in found]
        for future in concurrent.futures.as_completed(futures):
            (pkg, name), code, output = future.result()
            print(f"==> {pkg} {name}\n{output}", flush=True)
            if code != 0:
                failed.append(f"{pkg} {name}")
    if failed:
        print("FAIL: " + ", ".join(sorted(failed)), file=sys.stderr)
        return 1
    print(f"OK: {len(found)} fuzz targets passed.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
