#!/usr/bin/env python3
"""Check the ADR index and local Markdown links."""

import re
import subprocess
import sys
from pathlib import Path
from urllib.parse import unquote

ROOT = Path(__file__).resolve().parent.parent
FENCE = chr(96) * 3
TICK = chr(96)
LINK = re.compile(r"!?\[[^\]]*\]\(\s*(<[^>]+>|[^\s)]+)(?:\s+\"[^\"]*\")?\s*\)")
ADR = re.compile(r"ADR-(\d{4})-.+\.md")


def local_links(text):
    in_fence = False
    for number, line in enumerate(text.splitlines(), 1):
        if line.lstrip().startswith((FENCE, "~~~")):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        line = re.sub(TICK + "[^" + TICK + "]*" + TICK, "", line)
        for match in LINK.finditer(line):
            target = match.group(1).strip("<>")
            if re.match(r"^[a-zA-Z][a-zA-Z0-9+.-]*:", target) or target.startswith("//"):
                continue
            path = target.split("#", 1)[0].split("?", 1)[0]
            if path:
                yield number, target, unquote(path)


def main():
    errors = []
    listed = subprocess.run(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", "*.md"],
        cwd=ROOT, check=True, stdout=subprocess.PIPE,
    ).stdout.decode().split("\0")
    docs = sorted({name for name in listed if name and (ROOT / name).is_file()})

    for name in docs:
        doc = ROOT / name
        for number, target, path in local_links(doc.read_text(encoding="utf-8")):
            dest = ROOT / path.lstrip("/") if path.startswith("/") else doc.parent / path
            if not dest.exists():
                errors.append(f"{name}:{number}: broken local link: {target}")

    index = ROOT / ".project" / "README.md"
    adrs = {p.resolve() for p in (ROOT / ".project").glob("ADR-*.md")}
    indexed = {}
    for number, line in enumerate(index.read_text(encoding="utf-8").splitlines(), 1):
        if not line.lstrip().startswith("|"):
            continue
        for _, target, path in local_links(line):
            dest = (index.parent / path).resolve()
            if not ADR.fullmatch(Path(path).name):
                continue
            if dest in indexed:
                errors.append(f".project/README.md:{number}: duplicate ADR index entry: {target}")
            indexed[dest] = number
            label = re.match(r"\s*\|\s*\[ADR-(\d{4})\b", line)
            if not label or label.group(1) != ADR.fullmatch(Path(path).name).group(1):
                errors.append(f".project/README.md:{number}: ADR index label does not match {target}")
            if not dest.is_file():
                errors.append(f".project/README.md:{number}: indexed ADR does not exist: {target}")

    for missing in sorted(adrs - indexed.keys()):
        errors.append(f".project/README.md: ADR is missing from the index: {missing.name}")

    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print(f"OK: documentation checks passed ({len(adrs)} ADRs, {len(docs)} Markdown files).")
    return 0


if __name__ == "__main__":
    sys.exit(main())
