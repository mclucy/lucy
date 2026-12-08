// Command consumer proves Lucy's core is usable as a Go library: it imports
// only public packages and assembles one machine scope with explicit roots.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/app"
	"github.com/mclucy/lucy/linkmode"
)

func main() {
	root, err := os.MkdirTemp("", "lucy-consumer-")
	if err != nil {
		fail(err)
	}
	defer os.RemoveAll(root)

	machine, err := app.New(app.Options{
		Paths: app.Paths{
			Data:   filepath.Join(root, "data"),
			Config: filepath.Join(root, "config"),
			Cache:  filepath.Join(root, "cache"),
		},
		LinkMode: linkmode.Clone,
	})
	if err != nil {
		fail(err)
	}
	defer func() {
		if err := machine.Close(); err != nil {
			fail(err)
		}
	}()

	if _, err := machine.ArtifactStore(); err != nil {
		fail(err)
	}
	fmt.Println(machine.Paths.Data)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
