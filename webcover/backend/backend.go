package backend

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/coverage"
	"strconv"
	"sync"
)

// Serve runs h on a loopback port until the parent closes stdin.
// Snapshots are process-wide. Requests are joined to browser responses
// by X-Webcover-ID, independently of counter attribution.
func Serve(h http.Handler) error {
	// Reset once before accepting requests. Later snapshots must be cumulative:
	// clearing after each write loses increments made during the write.
	if err := coverage.ClearCounters(); err != nil {
		return err
	}
	var mu sync.Mutex
	var requests []string
	var seq int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seq++
		id := strconv.Itoa(seq)
		requests = append(requests, id+" "+r.Method+" "+r.URL.EscapedPath())
		mu.Unlock()
		w.Header().Set("X-Webcover-ID", id)
		h.ServeHTTP(w, r)
	}))
	defer s.Close()
	out := json.NewEncoder(os.Stdout)
	if err := out.Encode(s.URL); err != nil {
		return err
	}
	in := json.NewDecoder(os.Stdin)
	for {
		var dir string
		if err := in.Decode(&dir); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if err := coverage.WriteMetaDir(dir); err != nil {
			return fmt.Errorf("write metadata: %w", err)
		}
		mu.Lock()
		err := coverage.WriteCountersDir(dir)
		batch := requests
		requests = nil
		mu.Unlock()
		if err != nil {
			return fmt.Errorf("write counters: %w", err)
		}
		if err := out.Encode(batch); err != nil {
			return err
		}
	}
}
