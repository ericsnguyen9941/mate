#!/bin/bash
# Builds the page `mate app --ui` serves: T3 Code's web app at one commit, with
# patch.py's changes. Usage: build.sh <work dir> <out dir>. Needs node 26 and
# pnpm 12 on PATH; the work dir keeps the checkout for the next build.
set -euo pipefail
commit=1a2d9908ece3a92f5e1c75e7bfc3622ffa35a21a
here=$(cd "$(dirname "$0")" && pwd)
[ $# -eq 2 ] || { sed -n 2,4p "$0"; exit 2; }
mkdir -p "$1" "$2"
work=$(cd "$1" && pwd) out=$(cd "$2" && pwd)

src=$work/t3code
if [ ! -d "$src/.git" ]; then
  git init -q "$src"
  git -C "$src" fetch -q --depth 1 https://github.com/pingdotgg/t3code.git "$commit"
fi
git -C "$src" checkout -qf "$commit"
cd "$src"
git checkout -q .
python3 "$here/patch.py"
CI=1 pnpm install --frozen-lockfile --silent --filter '@t3tools/web...' --filter 't3...'
cd apps/web
T3CODE_WEB_SOURCEMAP=0 pnpm exec vp build | tail -3

# What only the file viewers load, which the page does not open: the office
# document engines and their fonts, and the phone model.
rm -f dist/assets/{docx,xlsx,pptx}_*.wasm dist/assets/Noto*.zst dist/assets/*.glb
find "$out" -mindepth 1 -delete
cp -R dist/. "$out"
du -sh "$out"
