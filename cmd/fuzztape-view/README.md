# fuzztape-view

Open a Fuzztape report in your browser, follow a recorded execution byte
by byte, or compare it with a shrunk input. The command embeds the viewer
and all three examples. Building it requires only Go 1.26.

From the repository root, run any of these commands.

    go run ./cmd/fuzztape-view
    go run ./cmd/fuzztape-view report.jsonl
    go run ./cmd/fuzztape-view ./run
    go run ./cmd/fuzztape-view -shrunk small.jsonl original.jsonl
    go run ./cmd/fuzztape-view -o review.html report.jsonl
    go run ./cmd/fuzztape-view -o - - < report.jsonl > review.html

The viewer selects the failing operation when the trace includes one.
The failure message stays visible as you inspect earlier steps. Select
a row to see its input bytes and the recorded states before and after it.
Use **Go to failure** to jump back.

With no input, try **Cache expiry**. Choose **Shrunk**, focus the tape
or operation list, then press Home to start at the first write. Step forward once.
The expiry moves to 2 while the timer stays at 1. The next tick removes
the key and the check fails.

The command prints a loopback URL and opens the default browser. Stop
it with Control-C. Use `-open=false` to skip opening a browser or
`-addr 127.0.0.1:8090` to choose a port. The server serves only the viewer.
It does not execute replay commands or receive files dropped in the page.

Use `-o` to write a new HTML file and exit. The file works offline and
contains the supplied data, including arguments, state and replay tokens.
Check it before sharing. A dash names standard input or output. Multiple
input files are read in order, up to 8 MiB combined. With `-shrunk`,
supply exactly one execution in each file with the same test name.

## Open a report

Drop a Fuzztape v1 JSONL report on the page or click **Open report**.
The page accepts files up to 8 MiB. Each nonblank line is an independent
record. A failed import keeps the current view.

    FUZZTAPE_REPORT="$PWD/report.jsonl" go test -count=1 ./...

A report may contain failure, replay pass, rejected replay or health
records. A rejected replay gives no verdict. An applied operation can
still fail its subsequent check. The viewer uses the reported phase and
index and preserves that distinction. Reports can give an original
operation count without the earlier trace.

## Inspect a run

Pass a single directory containing a v2 `manifest.json` and a v1
`report.jsonl`. The two files share the 8 MiB limit. An empty report
still shows the discovery exit status. It gives no replay verdict.
A missing operation list on a failure leaves the error and replay
information available.

Cumulative captures belong to discovery. Isolated replay captures
must match the selected report line, test and token. After shrinking,
this token names the final input. The viewer checks for matching
metadata and counter files under `cover/<collector>/<build>/run` or
`cover/<collector>/<build>/seeds/<id>`. It does not decode counters.
Unavailable coverage says nothing about how many lines ran.

For fuzztapeui reports the adapter supplies the starting snapshot in
`initial` and subsequent snapshots in `ops[].view`. These fields can
appear in a run's report or a standalone file. Click a screenshot to
inspect it at full size. Terminal snapshots show the screen, dimensions
and cursor. Captured markup is displayed as text. The viewer never
loads the captured URL. Screenshots and page contents are included
in HTML exports and can contain private data.

## Record bytes

For a byte-level view, write the input alongside its Exec result.

```go
r := m.Exec(input)
if err := tapeview.Write(w, "TestQueue", input, r); err != nil {
    return err
}
```

Import [github.com/tmc/fuzztape-exp/tapeview](../../tapeview). The writer emits one JSON line
with v=1 and kind=execution, a separate format from the standard report.
It preserves hexadecimal input, the exact split offsets, operation records,
and any failure. To include state strings, call
`tapeview.WriteStates(w, name, input, r, states)` with one string
per operation. The three examples supply their own snapshots. Input, arguments
and states can contain private data. Review recordings before sharing.

The punched strip reads left to right. Each column is one byte with the
highest bit at the top. Hex values are above the strip and zero-based
offsets below. A filled hole is a one. Select any byte of an operation
to inspect the whole range. Gray columns represent setup or unused input.
An absent terminal split on a final operation indicates zero fill.
The display numbers operations from one. Programming interfaces use zero.

## Embed a viewer

The local preview package is named @tmc/fuzztape-view. Run npm pack in
this directory and install the resulting archive in the consuming app.

```js
import { read, reader } from '@tmc/fuzztape-view'

const [record] = read(await file.text())
const view = reader(host, record)
if ('ops' in record && record.ops.length) view.seek(0)
view.destroy()
```

For a pair of executions, use `reader(host, original, { reduced })`.
The caller supplies related runs of the same test. The viewer cannot
prove they fail for the same reason. **Play trace** steps through
the recorded operations. Left and right arrow keys step while the
component has focus. Home and End select the first and last operations.
The embedded reader starts at the first operation by default. Pass
`{ startAtFailure: true }` to match the command.

The [typed entry points](web/index.d.ts) also expose individual renderers.

```js
import { tape, operations, reduction } from '@tmc/fuzztape-view'

const strip = tape(bytesHost, original, { onSelect: i => list.seek(i) })
const list = operations(listHost, original, { onSelect: i => strip.seek(i) })
const diff = reduction(diffHost, original, reduced, { onSelect: i => selectRun(i) })
```

Call destroy on each instance when removing the host. The elements use
shadow DOM. Style a host with --ft-ink, --ft-alert, --ft-paper, --ft-text,
--ft-muted and --ft-rule. The brand artwork and gallery are outside the
npm package.

## Check

From this directory, run the following commands. The browser check
uses Node 24 and Brave on macOS. Set BROWSER_PATH to select another
Chromium executable. The empty argument selects the built-in test report.

    out=$(mktemp -d)
    go test -race .
    go build -o "$out/fuzztape-view" .
    "$out/fuzztape-view" -o "$out/index.html"
    node --test testdata/*.test.mjs
    node testdata/browser.mjs "$out" "" "$out/fuzztape-view"

The examples in [assets/demos.json](assets/demos.json) come from
[three Go machines](testdata/demo/main.go). Run `GOWORK=off go generate .`
to regenerate them using the module's pinned Fuzztape version.
