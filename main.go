package main

import (
	"fmt"
	"os"

	"github.com/grosser/kubectl-trigger_map/pkg/triggermap"
)

// test injection point to enable test coverage of exit behavior
var exitFunction = os.Exit

// delegates to triggermap.Run, so we have an easy to test method
func main() {
	argv := os.Args[1:]

	if len(argv) == 1 && argv[0] == "version" {
		fmt.Println(triggermap.Version)
		exitFunction(0)
	} else { // wrapping in else in case exitFunction was stubbed
		exitFunction(triggermap.Run(argv, os.Stdout, os.Stderr))
	}
}
