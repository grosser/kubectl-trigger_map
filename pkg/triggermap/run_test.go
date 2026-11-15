package triggermap

import (
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
)

var _ = Describe("Run", func() {
	It("exits 2 and prints usage without arguments", func() {
		stdout, stderr := &strings.Builder{}, &strings.Builder{}
		code := Run(nil, stdout, stderr)
		Expect(code).To(Equal(2))
		Expect(stdout.String()).To(Equal(""))
		Expect(stderr.String()).To(ContainSubstring("Usage: kubectl-trigger_map [options] <policy-name>"))
		Expect(stderr.String()).To(ContainSubstring("--as-group"))
	})

	It("exits 2 with more than one argument", func() {
		code := Run([]string{"foo", "bar"}, &strings.Builder{}, &strings.Builder{})
		Expect(code).To(Equal(2))
	})

	It("exits 2 on unknown flags", func() {
		code := Run([]string{"--nope", "foo"}, &strings.Builder{}, &strings.Builder{})
		Expect(code).To(Equal(2))
	})

	It("exits 2 when --as-group is given without --as", func() {
		// errors before touching a kubeconfig, so it works without one
		stderr := &strings.Builder{}
		code := Run([]string{"--as-group", "team", "foo"}, &strings.Builder{}, stderr)
		Expect(code).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("--as-group requires --as"))
	})
})
