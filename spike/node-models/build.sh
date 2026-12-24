#!/bin/sh
# Bundle evaluate.ts and everything it imports from src/ into one CommonJS file.
# esbuild is fetched by npx and is not added to package.json. Run from the repository root.
set -eu
OUT=spike/node-models/dist
mkdir -p "$OUT"
npx --yes esbuild@0.25 spike/node-models/evaluate.ts --bundle --platform=node --format=cjs \
    --target=node22 --outfile="$OUT/evaluate.cjs" --metafile="$OUT/meta.json" --log-level=warning
npx --yes esbuild@0.25 spike/node-models/evaluate.ts --bundle --platform=node --format=cjs \
    --target=node22 --minify --define:process.env.NODE_ENV='"production"' \
    --outfile="$OUT/evaluate.min.cjs" --log-level=warning
ls -l "$OUT"
