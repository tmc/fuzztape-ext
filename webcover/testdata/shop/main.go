package main

import (
	"embed"
	"log"
	"net/http"

	"github.com/tmc/fuzztape-examples/fullstackshop"
	"github.com/tmc/fuzztape-ext/webcover/backend"
)

//go:embed assets
var assets embed.FS

func main() {
	shop := fullstackshop.NewServer(fullstackshop.Options{})
	mux := http.NewServeMux()
	mux.Handle("/assets/", http.FileServerFS(assets))
	mux.Handle("/", shop.Handler())
	if err := backend.Serve(mux); err != nil {
		log.Fatal(err)
	}
}
