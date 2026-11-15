package triggermap

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	green = "\033[32m"
	red   = "\033[31m"
	reset = "\033[0m"
)

// Verdict is the outcome of triggering a single object.
type Verdict string

const (
	Patched Verdict = "patched"
	Error   Verdict = "error"
)

// Result is the outcome of triggering a single object.
type Result struct {
	APIVersion string  `json:"apiVersion"`
	Kind       string  `json:"kind"`
	Namespace  string  `json:"namespace"`
	Name       string  `json:"name"`
	Verdict    Verdict `json:"verdict"`
	Message    string  `json:"message"` // reason for the error
}

// report prints all results as json or one line per object
func report(results []Result, options Options, stdout io.Writer) {
	if options.JSON {
		if results == nil {
			results = []Result{}
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		check(encoder.Encode(results))
		return
	}

	for _, result := range results {
		line := fmt.Sprintf(
			"%s/%s %s/%s %s %s",
			result.APIVersion, result.Kind, result.Namespace, result.Name,
			colorize(strings.ToUpper(string(result.Verdict)), colors[result.Verdict], options.Color),
			result.Message,
		)
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}
}

var colors = map[Verdict]string{Patched: green, Error: red}

func colorize(text string, color string, enabled bool) string {
	if !enabled {
		return text
	}
	return color + text + reset
}
