#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VER="$(python3 -c "import json; print(json.load(open('$ROOT/extension/manifest.json'))['version'])")"
mkdir -p "$ROOT/dist"
OUT="$ROOT/dist/mzinbox-extension-v${VER}.zip"
rm -f "$OUT"
(cd "$ROOT/extension" && python3 -c "
import os, zipfile
with zipfile.ZipFile('$OUT', 'w', zipfile.ZIP_DEFLATED) as z:
    for root, _, files in os.walk('.'):
        for f in sorted(files):
            if f.startswith('.') or f == 'README.md':
                continue
            p = os.path.join(root, f)
            z.write(p, os.path.relpath(p, '.'))
")
echo "Packed: $OUT ($(wc -c < "$OUT") bytes)"
