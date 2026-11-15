// Package triggermap triggers a MutatingAdmissionPolicy against every object it
// matches, by sending a no-op patch to each, so the real admission chain
// re-evaluates the policy and re-applies its mutations.
package triggermap

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	flag "github.com/spf13/pflag"
	"k8s.io/client-go/discovery"
)

const Version = "v0.1.0"

const usage = `Usage: kubectl-trigger_map [options] <policy-name>

Finds the MutatingAdmissionPolicyBindings for the given MutatingAdmissionPolicy,
lists all objects they match and sends a no-op patch to each, so the real
admission chain re-evaluates the policy and re-applies its mutations:

  <apiVersion>/<kind> <namespace>/<name> PATCHED|ERROR <message>

Exit status: 0 = all patched, 1 = at least one error, 2 = error

Options:
`

// Options configures how the cluster is reached and how many objects are patched at once.
type Options struct {
	Context     string   // kubeconfig context
	User        string   // --as, impersonated username
	Groups      []string // --as-group, impersonated groups
	Namespace   string   // limit listing to this namespace
	Concurrency int      // parallel patches
	Yes         bool     // skip confirmation
	JSON        bool
	Color       bool

	stdin io.Reader // overrides os.Stdin for the confirmation prompt, for tests
}

// stdinReader returns the configured stdin or the real one
func (o Options) stdinReader() io.Reader {
	if o.stdin != nil {
		return o.stdin
	}
	return os.Stdin
}

// Run is the command line interface, it never panics and returns the exit code.
func Run(argv []string, stdout io.Writer, stderr io.Writer) int {
	set, options, noColor := newFlagSet(stderr)
	if err := set.Parse(argv); err != nil {
		fmt.Fprintf(stderr, "kubectl-trigger_map: %v\n", err) // pflag ContinueOnError returns the error without printing
		set.Usage()
		return 2
	}
	options.Color = isTerminal(stdout) && !*noColor

	paths := set.Args()
	if len(paths) != 1 {
		set.Usage()
		return 2
	}

	code, err := run(*options, paths[0], stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "kubectl-trigger_map: %v\n", err)
		return 2
	}
	return code
}

func run(options Options, policyName string, stdout, stderr io.Writer) (int, error) {
	dynamicClient, discoveryClient, err := newClients(options)
	if err != nil {
		return 0, err
	}
	return trigger(dynamicClient, discoveryClient, options, policyName, stdout, stderr)
}

// trigger runs the full flow with the given clients, so tests can use fakes.
func trigger(
	dynamicClient DynamicClient,
	discoveryClient discovery.DiscoveryInterface,
	options Options,
	policyName string,
	stdout io.Writer,
	stderr io.Writer,
) (int, error) {
	ctx := context.Background()
	policy, err := loadPolicy(ctx, dynamicClient, policyName)
	if err != nil {
		return 0, err
	}
	if len(policy.Bindings) == 0 {
		fmt.Fprintf(stderr, "kubectl-trigger_map: found no MutatingAdmissionPolicyBinding for %s\n", policyName)
		return 0, nil
	}

	endpoints, warnings, err := discoverEndpoints(discoveryClient, policy)
	for _, warning := range warnings {
		fmt.Fprintf(stderr, "kubectl-trigger_map: %s\n", warning)
	}
	if err != nil {
		return 0, err
	}
	if len(endpoints) == 0 {
		fmt.Fprintln(stderr, "kubectl-trigger_map: found no listable resources the policy can mutate")
		return 0, nil
	}

	if err = policy.loadParams(ctx, dynamicClient, endpoints); err != nil {
		return 0, err
	}

	candidates, results, err := collect(ctx, dynamicClient, policy, endpoints, options)
	if err != nil {
		return 0, err
	}

	if !options.Yes && len(candidates) > 0 {
		if err = options.prompt(len(candidates), stderr); err != nil {
			return 0, err
		}
	}

	results = append(results, patchAll(dynamicClient, candidates, options)...)
	report(results, options, stdout)

	errors := 0
	for _, result := range results {
		if result.Verdict == Error {
			errors++
		}
	}
	fmt.Fprintf(stderr, "kubectl-trigger_map: patched %d, errors %d\n", len(results)-errors, errors)
	if errors > 0 {
		return 1, nil
	}
	return 0, nil
}

func newFlagSet(stderr io.Writer) (set *flag.FlagSet, options *Options, noColor *bool) {
	options = &Options{Concurrency: 10}
	set = flag.NewFlagSet("kubectl-trigger_map", flag.ContinueOnError)
	set.SetOutput(stderr)
	set.Usage = func() {
		fmt.Fprint(stderr, usage)
		set.PrintDefaults()
	}
	set.StringVar(&options.Context, "context", "", "kubeconfig context to use")
	set.StringVar(&options.User, "as", "", "username to impersonate")
	set.StringArrayVar(&options.Groups, "as-group", nil, "group to impersonate, repeatable (requires --as)")
	set.StringVar(&options.Namespace, "namespace", "", "limit listing to this namespace")
	set.IntVar(&options.Concurrency, "concurrency", options.Concurrency, "parallel patches")
	set.BoolVar(&options.Yes, "yes", false, "skip the confirmation prompt")
	set.BoolVar(&options.JSON, "json", false, "print results as a json array")
	noColor = set.Bool("no-color", false, "disable colored output")
	return set, options, noColor
}

// prompt checks stdin is interactive, prints what will be patched and waits for a yes.
// Injected stdin readers (tests) skip the terminal check.
func (o Options) prompt(candidates int, stderr io.Writer) error {
	stdin := o.stdinReader()
	if o.stdin == nil {
		return prompt(candidates, stdin, stderr)
	}
	return confirm(candidates, stdin, stderr)
}

// prompt refuses non-interactive stdin and waits for a yes
func prompt(candidates int, stdin io.Reader, stderr io.Writer) error {
	if !isTerminal(stdin) {
		return fmt.Errorf("refusing to patch %d objects without --yes when stdin is not a terminal", candidates)
	}
	return confirm(candidates, stdin, stderr)
}

// confirm prints what will be patched and waits for a yes on stdin
func confirm(candidates int, stdin io.Reader, stderr io.Writer) error {
	fmt.Fprintf(stderr, "Patch %d objects? [y/N] ", candidates)
	answer, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && answer == "" {
		return err
	}
	answer = strings.TrimSpace(strings.ToLower(answer))
	if answer != "y" && answer != "yes" {
		return fmt.Errorf("aborted")
	}
	return nil
}
