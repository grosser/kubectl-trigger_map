package triggermap

import (
	"os"
)

// blow up on errors that can only happen when kubectl-trigger_map itself is broken
func check(err error) {
	if err != nil {
		panic(err)
	}
}

// isTerminal reports if the writer or reader is an interactive terminal
func isTerminal(stream any) bool {
	file, ok := stream.(*os.File)
	if !ok {
		return false
	}
	stat, err := file.Stat()
	return err == nil && stat.Mode()&os.ModeCharDevice != 0
}
