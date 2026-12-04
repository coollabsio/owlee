"""Check that every file:line reference in the spec names an existing file and line.

Usage: python3 -I conformance/tools/checkrefs.py [repo root] [spec]
Both default to this repository and its Go rewrite design spec.
"""
import re, sys, os
REPO = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
ROOT = sys.argv[1] if len(sys.argv) > 1 else REPO
SPEC = sys.argv[2] if len(sys.argv) > 2 else os.path.join(ROOT, "docs/specs/2026-11-25-go-rewrite-design.md")
text = open(SPEC).read()
bad, n, last = [], 0, None
for cell in re.findall(r"`([^`]+)`", text):
    for m in re.finditer(r"(?:(^|(?<=, ))([\w./-]+\.(?:rs|sql|toml|js|txt)|Dockerfile))?:(\d+)(?:-(\d+))?", cell):
        f = m.group(2)
        if f: last = f
        elif m.start() != 0: continue
        if not last: continue
        cands = [os.path.join(ROOT, last), os.path.join(ROOT, "apps/server/src", last), os.path.join(ROOT, "crates/platform/src", last)]
        path = next((c for c in cands if os.path.isfile(c)), None)
        n += 1
        if not path: bad.append(("missing", last, m.group(0))); continue
        lines = sum(1 for _ in open(path))
        hi = int(m.group(4) or m.group(3))
        if hi > lines: bad.append(("past end %d" % lines, last, m.group(0)))
print(n, "refs checked")
for b in bad: print(*b)
