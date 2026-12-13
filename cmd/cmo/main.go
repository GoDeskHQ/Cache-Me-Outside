// Command cmo is the Cache Me Outside CLI: control-plane commands over the
// cmod API, single-host server hosting ("cmo host"), and self-update.
package main

import (
	"os"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], env{in: os.Stdin, out: os.Stdout, err: os.Stderr, getenv: os.Getenv}))
}
