/*
Package browsertest provides a deterministic headless-browser harness for
stateful property testing with [github.com/tmc/fuzztape].

A [Browser] manages a single headless Chromium-family process (preferring
Brave Browser on macOS, with fallback to Chrome or Chromium on PATH) via
[github.com/chromedp/chromedp]. Tests reuse the browser across fuzztape
cases and call [Browser.Reset] between cases to clear storage and reload
the target page.

A [Gate] wraps an [net/http.Handler] on a local [net/http/httptest.Server]
so in-flight browser fetch requests pause on the server until a fuzztape
operation explicitly delivers them in any chosen order. Reordering
responses this way exposes client-side async UI races deterministically
and replays them identically under -fuzztape.replay.
*/
package browsertest
