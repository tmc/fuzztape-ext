package main

import (
	"os"
	"testing"

	"rsc.io/script"
	"rsc.io/script/scripttest"
)

func TestMain(m *testing.M) {
	if os.Getenv("WEBCOVER_AS_CLI") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestOffline(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	scripttest.Test(t, t.Context(), script.NewEngine(), []string{"WEBCOVER=" + exe, "WEBCOVER_AS_CLI=1"}, "testdata/*.txt")
}
