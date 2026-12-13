// Command fuzztape-view opens a local viewer for Fuzztape JSONL reports
// and execution recordings. With no inputs it opens the example gallery.
//
//	fuzztape-view [flags] [report.jsonl ...]
//	fuzztape-view run-directory
//	fuzztape-view -o report.html -
//	fuzztape-view -shrunk small.jsonl original.jsonl
//
// Use - for standard input. With -o, the command writes a standalone
// HTML document and exits. Otherwise it serves the viewer on loopback
// until interrupted. The viewer displays replay commands as text.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "fuzztape-view:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out, log io.Writer) error {
	flags := flag.NewFlagSet("fuzztape-view", flag.ContinueOnError)
	flags.SetOutput(log)
	flags.Usage = func() {
		fmt.Fprintln(log, "usage: fuzztape-view [flags] [report.jsonl ... | run-directory]")
		fmt.Fprintln(log, "With no inputs, show the demos. Use - to read standard input.")
		flags.PrintDefaults()
	}
	addr := flags.String("addr", "127.0.0.1:0", "loopback address to serve")
	open := flags.Bool("open", true, "open the local server in a browser")
	output := flags.String("o", "", "write standalone HTML to a new file or - for stdout, then exit")
	shrunk := flags.String("shrunk", "", "compare one input execution with its shrunk recording")
	if err := flags.Parse(args); err != nil {
		return err
	}
	data, err := load(flags.Args(), *shrunk, in)
	if err != nil {
		return err
	}
	page, err := render(data)
	if err != nil {
		return err
	}
	if *output == "-" {
		_, err := out.Write(page)
		return err
	}
	if *output != "" {
		// Reports may contain sensitive state. Never overwrite an input.
		f, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(page)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			os.Remove(*output)
		}
		return err
	}
	ln, err := listen(*addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	url := "http://" + ln.Addr().String() + "/"
	fmt.Fprintln(log, url)
	if *open {
		go func() {
			if err := browse(url); err != nil {
				fmt.Fprintln(log, "fuzztape-view: open the URL above in a browser:", err)
			}
		}()
	}
	s := &http.Server{Handler: handler(page), ReadHeaderTimeout: 5 * time.Second}
	return s.Serve(ln)
}

func listen(addr string) (net.Listener, error) {
	a, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return nil, err
	}
	if !a.IP.IsLoopback() {
		return nil, fmt.Errorf("expected a loopback address, got %q", addr)
	}
	return net.ListenTCP("tcp", a)
}

func handler(page []byte) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Write(page)
	})
	return mux
}

func browse(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Run()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Run()
	default:
		return exec.Command("xdg-open", url).Run()
	}
}
