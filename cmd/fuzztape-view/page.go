package main

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"text/template"
)

//go:generate go run ./testdata/demo

//go:embed assets/* web/*.js
var files embed.FS

// Use an import map so the command and the npm package run the same
// modules without a bundler, a CDN or access to neighboring files.
func render(data input) ([]byte, error) {
	modules := map[string]string{
		"@tmc/fuzztape-view": "web/index.js",
		"#records":           "web/records.js",
		"#style":             "web/style.js",
	}
	for name, path := range modules {
		src, err := files.ReadFile(path)
		if err != nil {
			return nil, err
		}
		modules[name] = "data:text/javascript;base64," + base64.StdEncoding.EncodeToString(src)
	}
	imports, err := json.Marshal(modules)
	if err != nil {
		return nil, err
	}
	// Never place raw input in an HTML script element. Marshal escapes
	// '<' even inside raw JSON records, including closing script tags.
	reports, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	page, err := template.New("page.html").Funcs(template.FuncMap{
		"asset": func(name string) (string, error) {
			b, err := files.ReadFile("assets/" + name)
			return string(b), err
		},
	}).ParseFS(files, "assets/page.html")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := page.Execute(&buf, struct{ Imports, Reports string }{string(imports), string(reports)}); err != nil {
		return nil, fmt.Errorf("render viewer: %w", err)
	}
	return buf.Bytes(), nil
}
