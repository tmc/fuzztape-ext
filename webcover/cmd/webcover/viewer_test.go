package main

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/tmc/fuzztape-exp/webcover"
)

func TestTimeline(t *testing.T) {
	browser := os.Getenv("WEBCOVER_BROWSER")
	if browser == "" {
		t.Skip("set WEBCOVER_BROWSER to exercise the HTML timeline")
	}
	r := webcover.Report{Mode: "step", Scripts: []*webcover.Script{{File: "test.txt", Steps: []*webcover.Step{
		{Line: 12, Command: "click", Status: "pass", Pod: "cmd-12", Blocks: []webcover.Block{{Layer: "js", File: "app.js", Function: "post", Line: 39, EndLine: 39, Hit: true}, {Layer: "js", File: "app.js", Function: "post", Line: 40, EndLine: 40, Hit: true}}, Requests: []string{"9 POST /api/checkout"}},
		{Line: 13, Command: "wait-visible", Responses: []string{"9"}},
	}}}}
	tmpl, err := template.New("timeline").Parse(viewer)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := tmpl.Execute(w, r); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	alloc, stop := chromedp.NewExecAllocator(ctx, append(slices.Clone(chromedp.DefaultExecAllocatorOptions[:]), chromedp.ExecPath(browser))...)
	defer stop()
	tab, closeTab := chromedp.NewContext(alloc)
	defer closeTab()
	if err := chromedp.Do(tab, chromedp.Navigate(srv.URL)); err != nil {
		t.Fatal(err)
	}
	got, err := chromedp.Run(tab, chromedp.Evaluate[string](`(() => {
 const title=()=>document.querySelector("#title").textContent;
 const first=title();
 document.querySelector("#links button:last-child").click();
 return first+" -> "+title();
 })()`))
	if err != nil || got != "12 · click -> 13 · wait-visible" {
		t.Fatalf("navigation %q, %v", got, err)
	}
	t.Log(got)
	ok, err := chromedp.Run(tab, chromedp.Evaluate[bool](`(() => {
 const get = selector => document.querySelector(selector);
 get('.tick').click();
 if(get('.row[aria-current=true]').textContent.indexOf('click')<0 ||
    get('.lines').textContent!=='L39–40')return false;
 get('summary').click();
 if(!get('details').open || !get('.precise').textContent.includes('39:0'))return false;
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight'}));
 return get('#title').textContent==='13 · wait-visible';
 })()`))
	if err != nil || !ok {
		t.Fatalf("timeline controls: %t, %v", ok, err)
	}
}
