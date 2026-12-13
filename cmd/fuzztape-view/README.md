# fuzztape-view

Open a Fuzztape report in your browser, follow a recorded execution byte
by byte, or compare it with a shrunk input. The command embeds the Punch
and Print gallery and all its assets. Building it requires only Go 1.26.

From the repository root, run any of these commands.

    go run ./cmd/fuzztape-view
    go run ./cmd/fuzztape-view report.jsonl
    go run ./cmd/fuzztape-view -shrunk small.jsonl original.jsonl
    go run ./cmd/fuzztape-view -o review.html report.jsonl
    go run ./cmd/fuzztape-view -o - - < report.jsonl > review.html

With no input, try **Cache expiry**. Choose **Shrunk** and step through
the two writes. The expiry moves to 2 while the timer stays at 1.
The next tick removes the key and the check fails.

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
and any failure. Calls to Exec do not normally capture state strings.
The three examples add snapshots from their own machines. Input, arguments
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
component has focus.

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
[three Go machines](testdata/demo/main.go). To regenerate them with
`go generate .` or test the Go exporter, use a Go workspace that
includes this module and a checkout of github.com/tmc/fuzztape with
Machine.Shrink and Result.Splits.
