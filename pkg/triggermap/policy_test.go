package triggermap

import (
	"context"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var _ = Describe("matchConditions", func() {
	policyWithConditions := func(
		conditions []admissionregistrationv1beta1.MatchCondition,
	) *admissionregistrationv1beta1.MutatingAdmissionPolicy {
		return &admissionregistrationv1beta1.MutatingAdmissionPolicy{
			Spec: admissionregistrationv1beta1.MutatingAdmissionPolicySpec{MatchConditions: conditions},
		}
	}
	deployment := func(objectLabels map[string]any) *Resource {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"namespace": "apps", "name": "web", "labels": objectLabels},
		}}
	}
	deploymentEndpoint := endpoint{
		gvr:        schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
		kind:       "Deployment",
		namespaced: true,
	}

	It("matches objects the matchConditions select", func() {
		policy := &Policy{
			Policy: policyWithConditions([]admissionregistrationv1beta1.MatchCondition{
				{Name: "production", Expression: "object.metadata.labels.env == 'prod'"},
			}),
		}
		policy.cel = compileMatcher(policy.Policy)

		matched, err := policy.matchCEL(
			context.Background(), Options{}, "", deployment(map[string]any{"env": "prod"}), deploymentEndpoint,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(matched).To(BeTrue())

		matched, err = policy.matchCEL(
			context.Background(), Options{}, "", deployment(map[string]any{"env": "dev"}), deploymentEndpoint,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(matched).To(BeFalse())
	})

	It("sees an UPDATE request with the impersonated user", func() {
		policy := &Policy{
			Policy: policyWithConditions([]admissionregistrationv1beta1.MatchCondition{
				{Name: "update", Expression: "request.operation == 'UPDATE' && request.resource.resource == 'deployments'"},
				{Name: "user", Expression: "request.userInfo.username == 'impersonated'"},
			}),
		}
		policy.cel = compileMatcher(policy.Policy)

		matched, err := policy.matchCEL(
			context.Background(), Options{User: "impersonated"}, "", deployment(nil), deploymentEndpoint,
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(matched).To(BeTrue())
	})

	It("reports matchCondition evaluation errors", func() {
		policy := &Policy{
			Policy: policyWithConditions([]admissionregistrationv1beta1.MatchCondition{
				{Name: "broken", Expression: "object.metadata.labels.missing.field == 'x'"},
			}),
		}
		policy.cel = compileMatcher(policy.Policy)

		matched, err := policy.matchCEL(context.Background(), Options{}, "", deployment(nil), deploymentEndpoint)
		Expect(err).To(HaveOccurred())
		Expect(matched).To(BeFalse())
	})

	It("returns no matcher when the policy has no matchConditions", func() {
		Expect(compileMatcher(policyWithConditions(nil))).To(BeNil())
	})
})
