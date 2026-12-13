# webcover

Run trusted cdpscripttest archives against a covered Go server. Look up
the commands that reached a line, inspect a command's requests and blocks,
or select scripts that reached the added lines of a diff.

## Run the checkout example

Run these commands in this module. The example uses sibling checkouts of
cdp, covutil, fuzztape and fuzztape-examples plus ../covbridge. Some revisions
are local. Use the workspace template if you have no local go.work.

```sh
test -f go.work || cp go.work.example go.work
export WEBCOVER_BROWSER='/Applications/Brave Browser.app/Contents/MacOS/Brave Browser'
tmp=$(mktemp -d)
go build -o "$tmp/webcover" ./cmd/webcover
go build -cover -covermode=atomic \
  -coverpkg=./testdata/shop,github.com/tmc/fuzztape-examples/fullstackshop \
  -o "$tmp/shop" ./testdata/shop
"$tmp/webcover" -server "$tmp/shop" -browser "$WEBCOVER_BROWSER" \
  -assets testdata/shop -dir "$tmp/run" \
  testdata/browse.txt testdata/add.txt testdata/checkout.txt
report="$tmp/run/report.json"
"$tmp/webcover" -report "$report" -html > "$tmp/timeline.html"
"$tmp/webcover" -report "$report" -step testdata/checkout.txt:12
"$tmp/webcover" -report "$report" -who-hits shop.go:257
"$tmp/webcover" -report "$report" -who-hits app.js:57
"$tmp/webcover" -report "$report" -distill
```

The checkout command should reach the order handler. The body of the
promo handler at app.js:57 should stay cold. A line that registers a
callback can be executed even if the callback never runs. Inspect the
raw ranges in report.json when a line contains several expressions.

Use `-json` on any query. Pipe a unified diff into
`webcover -report report.json -diff -` from the measured head tree.
Selection uses added lines. Deleted code has no head location. Review
unmapped, ambiguous, unloaded and uncovered entries before reducing a
test run. A greedy selection preserves observed blocks and request routes
and retains failed scripts. It can omit an assertion that covers no extra
code. Recheck the selection on a fresh run.

## Instrument an application

Build a small main package that calls `backend.Serve(handler)` and sends
errors to stderr. Include main and the application packages in -coverpkg.
The collector starts the server on a loopback port and uses stdin and
stdout for control. Keep application logs on stderr. Use a fresh output
directory. The server and script files execute with your local privileges.
Reports may include application paths, request paths and assertion errors.

| -mode | Server lifetime | Go measurement |
| --- | --- | --- |
| step (default) | One process per script | Counter differences after each completed command |
| script | One process per script | One snapshot at script end |
| suite | One process shared by the suite | One aggregate snapshot |

Use suite mode only when scripts can share application state. Each script
has a new browser context. Use explicit waits for asynchronous effects.
The extra command `wait-js 'window.ready === true'` evaluates in the page
world for up to five seconds. Background commands record completion at
wait time. Step durations exclude the command's own coverage collection.

The response header X-Webcover-ID connects server arrivals and browser
responses even when they fall in different windows. IDs are scoped to
a server process. Coverage counters are process-wide. Concurrent requests
and background work can overlap. A window cannot establish which request
executed a particular Go block.

## Artifacts and feedback

- report.json records script command status, assertions, raw V8 ranges,
  source projections, CSS usage changes, build digest and request IDs.
  Source lines start at one. The JS and CSS columns count UTF-16 units.
  Counts in the summary are hit segments, rules and Go blocks respectively.
- script-NNN/backend/cmd-L holds the Go interval pod for line L in step
  mode. Pass its backend parent directory to covbridge.LoadCorpus.
  Aggregate pods live at backend-N. The frontend directory contains
  synthetic line pods. The command pods carry covutil manifest.json v1.
  Try `covutil query -who-hits app.js:40 "$tmp/run"`.
- Supply a local build tree with -assets for unloaded module discovery
  and flat V3 maps. Map files and inline data URLs are read offline.
  Indexed maps fall back to generated coordinates with a warning.
  A missing source remains unknown. CSS reports usage deltas.
  Worker and cross-process frame coverage starts at attachment. Targets
  that disappear between boundaries can escape observation.
- Set Options.Observe to call step.Guide(t) during Machine.Run. Features
  track hit blocks, routes and combinations within a command window.
  Use bounded route sets. Request IDs are excluded from feature keys.
  See guide_test.go for a generated cart action and an on/off control.

```sh
go test ./...
WEBCOVER_GUIDE_SERVER="$tmp/shop" go test -count=1 -v -run '^TestShopGuide$' .
```

Set WEBCOVER_BROWSER to include the live checkout tests. Without it
the offline parser, query, command, server and feedback tests still run.
