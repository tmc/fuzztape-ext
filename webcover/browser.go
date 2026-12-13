package webcover

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/css"
	"github.com/chromedp/cdproto/debugger"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/profiler"
	"github.com/chromedp/chromedp"
)

type page struct {
	ctx       context.Context
	name      string
	mu        sync.Mutex
	responses []string
	sheets    map[cdp.StyleSheetID]*css.StyleSheetHeader
	scripts   map[cdp.ScriptID]*debugger.EventScriptParsed
	sources   map[cdp.ScriptID]*scriptSource
}

func (p *page) listen(ev any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch e := ev.(type) {
	case *debugger.EventScriptParsed:
		p.scripts[e.ScriptID] = e
	case *css.EventStyleSheetAdded:
		p.sheets[e.Header.StyleSheetID] = e.Header
	case *network.EventResponseReceived:
		for k, v := range e.Response.Headers {
			if strings.EqualFold(k, "X-Webcover-ID") {
				p.responses = append(p.responses, fmt.Sprint(v))
			}
		}
	}
}

func startPage(ctx context.Context, name string) (*page, error) {
	p := &page{
		ctx: ctx, name: name,
		sheets:  make(map[cdp.StyleSheetID]*css.StyleSheetHeader),
		scripts: make(map[cdp.ScriptID]*debugger.EventScriptParsed),
		sources: make(map[cdp.ScriptID]*scriptSource),
	}
	err := chromedp.Do(ctx, chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error {
		if err := chromedp.Listen(ctx, p.listen); err != nil {
			return err
		}
		if _, err := chromedp.Call(ctx, profiler.Enable, cdp.Empty{}); err != nil {
			return err
		}
		if _, err := chromedp.Call(ctx, debugger.Enable, debugger.EnableParams{}); err != nil {
			return err
		}
		if _, err := chromedp.Call(ctx, profiler.StartPreciseCoverage, profiler.StartPreciseCoverageParams{CallCount: new(true), Detailed: new(true)}); err != nil {
			return err
		}
		if name == "page" || strings.HasPrefix(name, "iframe:") {
			if _, err := chromedp.Call(ctx, css.Enable, cdp.Empty{}); err != nil {
				return err
			}
			if _, err := chromedp.Call(ctx, css.StartRuleUsageTracking, cdp.Empty{}); err != nil {
				return err
			}
		}
		return nil
	}))
	return p, err
}

func assetName(raw, base string) string {
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		if u.Scheme+"://"+u.Host != base {
			return u.Host + u.Path
		}
		if u.Path == "" || u.Path == "/" {
			return "index.html"
		}
	case "":
	default:
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}

// Read only inline maps and files below the caller's local asset tree.
// Never issue a network request while measuring a browser.
func (x *execution) sourceMap(raw, asset, ref string) sourceMap {
	var data []byte
	var err error
	if strings.HasPrefix(ref, "data:") {
		header, body, ok := strings.Cut(ref, ",")
		if !ok {
			x.warn("invalid inline source map for " + asset)
			return nil
		}
		if strings.HasSuffix(header, ";base64") {
			data, err = base64.StdEncoding.DecodeString(body)
		} else {
			var s string
			s, err = url.PathUnescape(body)
			data = []byte(s)
		}
	} else {
		path := asset + ".map"
		if ref != "" {
			u, e := url.Parse(raw)
			if e != nil {
				x.warn("invalid script URL for " + asset)
				return nil
			}
			m, e := u.Parse(ref)
			if e != nil {
				x.warn("invalid map URL for " + asset)
				return nil
			}
			path = assetName(m.String(), x.server.url)
		}
		if x.assets == "" || !filepath.IsLocal(path) {
			if ref != "" {
				x.warn("source map unavailable for " + asset)
			}
			return nil
		}
		root, e := os.OpenRoot(x.assets)
		if e != nil {
			x.warn("cannot open asset tree")
			return nil
		}
		defer root.Close()
		data, err = root.ReadFile(path)
		if err != nil && ref == "" && os.IsNotExist(err) {
			return nil
		}
	}
	if err != nil {
		x.warn("cannot read source map for " + asset)
		return nil
	}
	sm, err := parseMap(data)
	if err != nil {
		x.warn("invalid source map for " + asset + ": " + err.Error())
		return nil
	}
	return sm
}

type scriptSource struct {
	text          sourceText
	asset, digest string
	sm            sourceMap
	line, column  int
}

func (p *page) source(run *execution, sc *profiler.ScriptCoverage) *scriptSource {
	if src := p.sources[sc.ScriptID]; src != nil {
		return src
	}
	// Chrome also reports anonymous expressions evaluated by the driver.
	if sc.URL == "" {
		return nil
	}
	asset := assetName(sc.URL, run.server.url)
	if asset == "" && !strings.HasPrefix(sc.URL, "blob:") && !strings.HasPrefix(sc.URL, "data:") {
		return nil
	}
	raw, err := chromedp.Call(p.ctx, debugger.GetScriptSource, debugger.GetScriptSourceParams{ScriptID: sc.ScriptID})
	if err != nil {
		// V8 may have discarded a navigated document. Keep its raw
		// ranges even though there is no source for line projection.
		if asset == "" {
			asset = "dynamic/" + p.name + "/" + string(sc.ScriptID)
		}
		run.loaded[asset] = true
		run.warn("missing JS source " + asset)
		return &scriptSource{asset: asset}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(raw.ScriptSource)))
	if asset == "" {
		asset = "dynamic/" + digest + ".js"
	}
	src := &scriptSource{text: indexSource(raw.ScriptSource), asset: asset, digest: digest}
	run.loaded[asset] = true
	p.mu.Lock()
	meta := p.scripts[sc.ScriptID]
	p.mu.Unlock()
	var ref string
	if meta != nil {
		ref = meta.SourceMapURL
		src.line = int(meta.StartLine)
		src.column = int(meta.StartColumn)
	}
	src.sm = run.sourceMap(sc.URL, asset, ref)
	p.sources[sc.ScriptID] = src
	return src
}

func (p *page) snapshot(run *execution, s *Step) error {
	ctx := p.ctx
	js, err := chromedp.Call(ctx, profiler.TakePreciseCoverage, cdp.Empty{})
	if err != nil {
		return err
	}
	p.mu.Lock()
	s.Responses = append(s.Responses, p.responses...)
	p.responses = nil
	p.mu.Unlock()
	for _, sc := range js.Result {
		src := p.source(run, sc)
		if src == nil {
			continue
		}
		start := len(s.Ranges)
		for _, f := range sc.Functions {
			for _, r := range f.Ranges {
				s.Ranges = append(s.Ranges, Range{
					Asset: src.asset, Digest: src.digest, Target: p.name + "/" + string(sc.ScriptID),
					Function: f.FunctionName, Start: int(r.StartOffset), End: int(r.EndOffset), Count: int(r.Count),
				})
			}
		}
		if src.digest == "" {
			continue
		}
		blocks := src.text.segments(s.Ranges[start:], src.sm, src.line, src.column)
		s.Blocks = append(s.Blocks, blocks...)
	}
	if p.name != "page" && !strings.HasPrefix(p.name, "iframe:") {
		return nil
	}
	delta, err := chromedp.Call(ctx, css.TakeCoverageDelta, cdp.Empty{})
	if err != nil {
		return err
	}
	sheets := map[cdp.StyleSheetID]sourceText{}
	names := map[cdp.StyleSheetID]string{}
	for _, rule := range delta.Coverage {
		id := rule.StyleSheetID
		p.mu.Lock()
		header := p.sheets[id]
		p.mu.Unlock()
		asset := ""
		if header != nil {
			asset = assetName(header.SourceURL, run.server.url)
		}
		text, ok := sheets[id]
		if !ok {
			res, err := chromedp.Call(ctx, css.GetStyleSheetText, css.GetStyleSheetTextParams{StyleSheetID: id})
			if err != nil {
				run.warn("missing CSS source " + asset)
				continue
			}
			text = indexSource(res.Text)
			if asset == "" {
				names[id] = fmt.Sprintf("dynamic/%x.css", sha256.Sum256([]byte(res.Text)))
			}
			sheets[id] = text
		}
		if asset == "" {
			asset = names[id]
		}
		b, ok := text.cssBlock(asset, header, int(rule.StartOffset), int(rule.EndOffset), rule.Used)
		if !ok {
			run.warn("invalid CSS range in " + asset)
			continue
		}
		s.Blocks = append(s.Blocks, b)
	}
	return nil
}

func (t sourceText) cssBlock(asset string, header *css.StyleSheetHeader, lo, hi int, hit bool) (Block, bool) {
	if lo < 0 || hi > len(t.text) || lo >= hi {
		return Block{}, false
	}
	pos := func(off int) (int, int) {
		line, col := t.position(off)
		if header != nil && header.IsInline {
			if line == 1 {
				col += int(header.StartColumn)
			}
			line += int(header.StartLine)
		}
		return line, col
	}
	b := Block{Layer: "css", File: asset, Hit: hit}
	b.Line, b.Column = pos(lo)
	b.EndLine, b.EndColumn = pos(hi)
	if b.EndColumn == 0 && b.EndLine > b.Line {
		b.EndLine, b.EndColumn = pos(hi - 1)
		b.EndColumn++
	}
	return b, true
}
