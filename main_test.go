package main

import (
	"github.com/grosser/kubectl-trigger-map/pkg/triggermap"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
)

var _ = Describe("main", func() {
	It("prints the version", func() {
		code, stdout := runMain("version")
		Expect(code).To(Equal(0))
		Expect(stdout).To(ContainSubstring(triggermap.Version))
	})
})
