#!/usr/bin/env bash
set -euo pipefail
python3 -c '
import re, sys, unicodedata
from pathlib import Path

escapes = re.compile(r"\\u\{([0-9a-fA-F]+)\}|\\u([0-9a-fA-F]{4})|\\U([0-9a-fA-F]{8})")
scripts = ("CYRILLIC", "ARABIC", "HEBREW", "GREEK", "CJK", "HIRAGANA", "KATAKANA", "HANGUL")

def foreign(c):
    name = unicodedata.name(c, "")
    if name.startswith(scripts):
        return True
    return unicodedata.category(c).startswith("L") and "LATIN" not in name

bad = []
for p in Path(".").rglob("*"):
    if ".git" in p.parts or not p.is_file():
        continue
    text = p.read_text(encoding="utf-8", errors="ignore")
    found = any(foreign(c) for c in text + str(p) if ord(c) > 127)
    # The language-check script itself defines Unicode ranges.
    if not found and p.as_posix() != "scripts/check-english.sh":
        for match in escapes.finditer(text):
            code = int(next(g for g in match.groups() if g), 16)
            if code <= 0x10FFFF:
                c = chr(code)
                if ord(c) > 127 and unicodedata.name(c, "").startswith(scripts):
                    found = True
                    break
    if found:
        bad.append(str(p))
if bad:
    print("Non-English text found in:", sorted(bad))
    sys.exit(1)
print("OK: English-only check passed.")
'
