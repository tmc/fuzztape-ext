#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

echo "==> 1. Running mdvet on docs/"
mdvet docs

echo "==> 2. Rendering static HTML + llms.txt with md2html -nav -llms"
outdir=$(mktemp -d "${TMPDIR:-/tmp}/fuzztape-ext-docs.XXXXXX")
trap 'rm -rf "$outdir"' EXIT
md2html -nav -llms -html "$outdir" docs
for page in index.html guides/statechart-learn.html guides/bubbles-list-recovery.html llms.txt; do
	if [[ ! -s "$outdir/$page" ]]; then
		echo "error: expected generated file $outdir/$page" >&2
		exit 1
	fi
done
echo "md2html rendered $(find "$outdir" -name '*.html' | wc -l | tr -d ' ') HTML pages cleanly"

echo "==> 3. Checking for accidental local paths in docs/"
if grep -rnE '/(U)sers/|/(V)olumes/|~(/tmp)' docs/; then
	echo "error: found local machine path in docs" >&2
	exit 1
fi

echo "docs/check.sh: OK"
