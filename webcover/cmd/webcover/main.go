// Command webcover collects coverage from trusted cdpscripttest scripts
// and queries existing reports without starting a browser.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tmc/fuzztape-exp/webcover"
)

//go:embed viewer.html
var viewer string

func main() {
	log.SetFlags(0)
	log.SetPrefix("webcover: ")
	var opts webcover.Options
	flag.StringVar(&opts.Server, "server", "", "covered Go server executable")
	flag.StringVar(&opts.Browser, "browser", "", "Chromium executable")
	flag.StringVar(&opts.Dir, "dir", "coverage", "new output directory")
	flag.StringVar(&opts.Mode, "mode", "step", "Go coverage interval (step, script, suite)")
	flag.StringVar(&opts.Assets, "assets", "", "local JS build directory for source maps and unloaded files")
	timeout := flag.Duration("timeout", 5*time.Minute, "collection deadline")
	report := flag.String("report", "", "read an existing report.json instead of collecting")
	who := flag.String("who-hits", "", "show coverage of file:line")
	step := flag.String("step", "", "show hits and requests at script:line")
	diff := flag.String("diff", "", "select scripts and classify added lines from a unified diff (use - for stdin)")
	distill := flag.Bool("distill", false, "list scripts selected by greedy coverage distillation")
	html := flag.Bool("html", false, "write a self-contained interactive timeline")
	asJSON := flag.Bool("json", false, "write JSON")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: webcover -server binary [flags] script.txt ...")
		fmt.Fprintln(os.Stderr, "       webcover -report report.json [flags]")
		flag.PrintDefaults()
	}
	flag.Parse()
	n := 0
	for _, ok := range []bool{*who != "", *step != "", *diff != "", *distill, *html} {
		if ok {
			n++
		}
	}
	if n > 1 || *html && *asJSON {
		log.Fatal("choose one of -who-hits, -step, -diff, -distill or -html")
	}
	var r *webcover.Report
	var runErr error
	if *report != "" {
		if flag.NArg() != 0 || opts.Server != "" {
			log.Fatal("-report cannot be combined with scripts or -server")
		}
		data, err := os.ReadFile(*report)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.Unmarshal(data, &r); err != nil {
			log.Fatal(err)
		}
		if r == nil || (r.Mode != "step" && r.Mode != "script" && r.Mode != "suite") {
			log.Fatal("invalid webcover report")
		}
		for _, sc := range r.Scripts {
			if sc == nil || slices.Contains(sc.Steps, nil) {
				log.Fatal("invalid script in report")
			}
		}
	} else {
		if opts.Server == "" || flag.NArg() == 0 || *timeout <= 0 {
			flag.Usage()
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		r, runErr = webcover.Run(ctx, opts, flag.Args()...)
		cancel()
		stop()
		if r == nil {
			log.Fatal(runErr)
		}
	}
	for _, w := range r.Warnings {
		log.Println(w)
	}
	for _, sc := range r.Scripts {
		if sc.Error != "" {
			log.Printf("failed script %s: %s", sc.File, sc.Error)
		}
	}
	switch {
	case *who != "":
		file, line := position(*who)
		coverage := r.Lookup(file, line)
		if *asJSON {
			writeJSON(coverage)
		} else {
			printLine(coverage)
		}
	case *step != "":
		file, line := position(*step)
		s := findStep(r, file, line)
		if s == nil {
			log.Fatalf("no command at %s", *step)
		}
		pairs := matchRequests(r, file, s)
		if *asJSON {
			writeJSON(struct {
				*webcover.Step
				Pairs []pair
			}{s, pairs})
		} else {
			printStep(s, pairs)
		}
	case *diff != "":
		var src io.Reader = os.Stdin
		if *diff != "-" {
			f, err := os.Open(*diff)
			if err != nil {
				log.Fatal(err)
			}
			defer f.Close()
			src = f
		}
		lines, err := r.Diff(src)
		if err != nil {
			log.Fatal(err)
		}
		var scripts []string
		for _, l := range lines {
			scripts = append(scripts, l.Scripts...)
			if !*asJSON {
				printLine(l)
			}
		}
		slices.Sort(scripts)
		scripts = slices.Compact(scripts)
		if *asJSON {
			writeJSON(struct {
				Lines   []webcover.LineCoverage
				Scripts []string
			}{lines, scripts})
		} else {
			for _, f := range scripts {
				fmt.Println("select", f)
			}
		}
	case *distill:
		files := r.Distill()
		if *asJSON {
			writeJSON(files)
		} else {
			for _, file := range files {
				fmt.Println(file)
			}
		}
	case *html:
		t, err := template.New("report").Parse(viewer)
		if err != nil {
			log.Fatal(err)
		}
		if err := t.Execute(os.Stdout, r); err != nil {
			log.Fatal(err)
		}
	case *asJSON:
		writeJSON(r)
	default:
		summary(r)
	}
	if runErr != nil {
		log.Fatal(runErr)
	}
}

func writeJSON(v any) {
	if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
		log.Fatal(err)
	}
}

func position(arg string) (string, int) {
	i := strings.LastIndexByte(arg, ':')
	n, err := strconv.Atoi(arg[i+1:])
	if i <= 0 || err != nil || n <= 0 {
		log.Fatalf("want file:line, got %q", arg)
	}
	return arg[:i], n
}

func findStep(r *webcover.Report, file string, line int) *webcover.Step {
	var step *webcover.Step
	found := false
	for _, sc := range r.Scripts {
		if sc.File != file {
			continue
		}
		if found {
			log.Fatalf("multiple runs of %s in report", file)
		}
		found = true
		for _, s := range sc.Steps {
			if s.Line == line {
				step = s
			}
		}
	}
	return step
}

func printLine(l webcover.LineCoverage) {
	fmt.Printf("%s:%d %s\n", l.File, l.Line, l.Status)
	for _, id := range l.Windows {
		fmt.Printf("  %s\n", id)
	}
}

type pair struct {
	ID, Request, Sent, Received string
}

// IDs restart when the server restarts. Join request and response records
// across time windows but never across independent server instances.
func matchRequests(r *webcover.Report, file string, step *webcover.Step) []pair {
	var pairs []pair
	index := map[string]int{}
	add := func(id string) {
		if _, ok := index[id]; !ok {
			index[id] = len(pairs)
			pairs = append(pairs, pair{ID: id})
		}
	}
	for _, req := range step.Requests {
		id, _, _ := strings.Cut(req, " ")
		add(id)
	}
	for _, id := range step.Responses {
		add(id)
	}
	visit := func(location string, s *webcover.Step) {
		for _, req := range s.Requests {
			id, route, _ := strings.Cut(req, " ")
			if i, ok := index[id]; ok {
				pairs[i].Sent = location
				pairs[i].Request = route
			}
		}
		for _, id := range s.Responses {
			if i, ok := index[id]; ok {
				pairs[i].Received = location
			}
		}
	}
	for _, sc := range r.Scripts {
		if sc.File != file && r.Mode != "suite" {
			continue
		}
		for _, s := range sc.Steps {
			visit(fmt.Sprintf("%s:%d", sc.File, s.Line), s)
		}
	}
	for i, s := range r.Backend {
		if r.Mode == "suite" || s.Command == file {
			visit(s.Command, &r.Backend[i])
		}
	}
	return pairs
}

func printStep(s *webcover.Step, pairs []pair) {
	fmt.Println(s.Command, s.Status)
	for _, p := range pairs {
		if p.Sent != "" {
			fmt.Println("request", p.ID, p.Request, p.Sent)
		}
		if p.Received != "" {
			fmt.Println("response", p.ID, p.Received)
		}
	}
	for _, b := range s.Blocks {
		if b.Hit {
			fmt.Printf("%s %s:%d:%d-%d:%d %s\n", b.Layer, b.File, b.Line, b.Column, b.EndLine, b.EndColumn, b.Function)
		}
	}
}

func summary(r *webcover.Report) {
	fmt.Printf("run %s  build %s  backend %s\n", r.Run, r.Build, r.Mode)
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "LOCATION\tCOMMAND\tSTATUS\tJS\tCSS\tGO\tHTTP\tREQUEST_IDS\tRESPONSE_IDS")
	row := func(location string, s *webcover.Step, measured bool) {
		counts := map[string]int{}
		for _, b := range s.Blocks {
			if b.Hit {
				counts[b.Layer]++
			}
		}
		js, css, goHits, requests := "-", "-", "-", "-"
		if measured {
			js, css = strconv.Itoa(counts["js"]), strconv.Itoa(counts["css"])
		}
		if s.Pod != "" {
			goHits, requests = strconv.Itoa(counts["go"]), strconv.Itoa(len(s.Requests))
		}
		var ids []string
		for _, req := range s.Requests {
			id, _, _ := strings.Cut(req, " ")
			ids = append(ids, id)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", location, s.Command, s.Status, js, css, goHits, requests, strings.Join(ids, ","), strings.Join(s.Responses, ","))
	}
	var commands, executed, assertions, passed int
	for _, sc := range r.Scripts {
		for _, s := range sc.Steps {
			commands++
			ran := s.Status == "pass" || s.Status == "allowed" || s.Status == "fail"
			if ran {
				executed++
			}
			if s.Assertion {
				assertions++
				if s.Status == "pass" {
					passed++
				}
			}
			measured := s.Pod != "" || (sc.Error == "" && r.Mode != "step")
			row(fmt.Sprintf("%s:%d", sc.File, s.Line), s, ran && measured)
		}
	}
	for i := range r.Backend {
		row("backend", &r.Backend[i], false)
	}
	if err := w.Flush(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("commands %d/%d reached, assertions %d/%d passed\n", executed, commands, passed, assertions)
	for _, file := range r.Unloaded {
		fmt.Println("unloaded", file)
	}
}
