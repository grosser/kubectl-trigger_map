package triggermap

import (
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var _ = Describe("matcher", func() {
	rule := func(
		operations []admissionregistrationv1beta1.OperationType,
		groups []string,
		versions []string,
		resources []string,
	) admissionregistrationv1beta1.NamedRuleWithOperations {
		return admissionregistrationv1beta1.NamedRuleWithOperations{
			RuleWithOperations: admissionregistrationv1beta1.RuleWithOperations{
				Operations: operations,
				Rule: admissionregistrationv1beta1.Rule{
					APIGroups:   groups,
					APIVersions: versions,
					Resources:   resources,
				},
			},
		}
	}
	object := func(namespace string, name string, objectLabels map[string]string) *Resource {
		objectLabelsAny := map[string]any{}
		for key, value := range objectLabels {
			objectLabelsAny[key] = value
		}
		return &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{
				"namespace": namespace,
				"name":      name,
				"labels":    objectLabelsAny,
			},
		}}
	}
	deploymentEndpoint := endpoint{
		gvr:        schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"},
		kind:       "Deployment",
		namespaced: true,
	}
	namespaces := map[string]labels.Set{"apps": {"env": "prod"}}

	// testMatcher fills in the selectors newMatcher always sets in production
	testMatcher := func(rules []admissionregistrationv1beta1.NamedRuleWithOperations) *matcher {
		return &matcher{rules: rules, objectSelector: labels.Everything(), namespaceSelector: labels.Everything()}
	}

	It("matches rules with wildcards and the UPDATE operation", func() {
		m := testMatcher([]admissionregistrationv1beta1.NamedRuleWithOperations{
			rule([]admissionregistrationv1beta1.OperationType{"*"}, []string{"apps"}, []string{"*"}, []string{"deployments"}),
		})
		object := object("apps", "web", nil)
		Expect(m.match(object, deploymentEndpoint, namespaces)).To(BeTrue())
	})

	It("does not match rules without the UPDATE operation", func() {
		m := testMatcher([]admissionregistrationv1beta1.NamedRuleWithOperations{
			rule(
				[]admissionregistrationv1beta1.OperationType{admissionregistrationv1beta1.Create},
				[]string{"apps"}, []string{"v1"}, []string{"deployments"},
			),
		})
		Expect(m.match(object("apps", "web", nil), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("does not match other groups, versions or resources", func() {
		m := testMatcher([]admissionregistrationv1beta1.NamedRuleWithOperations{
			rule(nil, []string{"batch"}, []string{"v1"}, []string{"jobs"}),
		})
		Expect(m.match(object("apps", "web", nil), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("matches resource names when the rule names them", func() {
		namedRule := rule(
			[]admissionregistrationv1beta1.OperationType{"*"}, []string{"apps"}, []string{"v1"}, []string{"deployments"},
		)
		namedRule.ResourceNames = []string{"web"}
		m := testMatcher([]admissionregistrationv1beta1.NamedRuleWithOperations{namedRule})
		Expect(m.match(object("apps", "web", nil), deploymentEndpoint, namespaces)).To(BeTrue())
		Expect(m.match(object("apps", "api", nil), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("excludes resources", func() {
		allDeployments := []admissionregistrationv1beta1.NamedRuleWithOperations{
			rule(nil, []string{"apps"}, []string{"v1"}, []string{"deployments"}),
		}
		m := testMatcher(allDeployments)
		m.excludeRules = allDeployments
		Expect(m.match(object("apps", "web", nil), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("matches objectSelector", func() {
		selector := metav1.LabelSelector{MatchLabels: map[string]string{"team": "web"}}
		m := &matcher{objectSelector: mustSelector(selector), namespaceSelector: labels.Everything()}
		Expect(m.match(object("apps", "web", map[string]string{"team": "web"}), deploymentEndpoint, namespaces)).To(BeTrue())
		Expect(m.match(object("apps", "web", map[string]string{"team": "api"}), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("matches namespaceSelector against the namespace labels", func() {
		selector := metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}}
		m := &matcher{objectSelector: labels.Everything(), namespaceSelector: mustSelector(selector)}
		Expect(m.match(object("apps", "web", nil), deploymentEndpoint, namespaces)).To(BeTrue())
		Expect(m.match(object("dev", "web", nil), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("never skips cluster scoped resources on namespaceSelector, except namespaces themselves", func() {
		selector := metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}}
		m := &matcher{objectSelector: labels.Everything(), namespaceSelector: mustSelector(selector)}
		clusterScoped := endpoint{
			gvr:  schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"},
			kind: "PersistentVolume",
		}
		Expect(m.match(object("", "pv", nil), clusterScoped, namespaces)).To(BeTrue())

		namespaceEndpoint := endpoint{gvr: corev1.SchemeGroupVersion.WithResource("namespaces"), kind: "Namespace"}
		Expect(m.match(object("", "apps", map[string]string{"env": "prod"}), namespaceEndpoint, namespaces)).To(BeTrue())
		Expect(m.match(object("", "dev", nil), namespaceEndpoint, namespaces)).To(BeFalse())
	})

	It("fails closed when the namespace is unknown", func() {
		selector := metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}}
		m := &matcher{objectSelector: labels.Everything(), namespaceSelector: mustSelector(selector)}
		Expect(m.match(object("unknown", "web", nil), deploymentEndpoint, namespaces)).To(BeFalse())
	})

	It("combines policy and binding objectSelectors", func() {
		policySelector := mustSelector(metav1.LabelSelector{MatchLabels: map[string]string{"team": "web"}})
		bindingSelector := mustSelector(metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
			Key: "env", Operator: metav1.LabelSelectorOpIn, Values: []string{"prod", "staging"},
		}}})

		combined, err := combinedSelector(policySelector, bindingSelector)
		Expect(err).NotTo(HaveOccurred())
		Expect(combined.Matches(labels.Set{"team": "web", "env": "prod"})).To(BeTrue())
		Expect(combined.Matches(labels.Set{"team": "web", "env": "dev"})).To(BeFalse())
		Expect(combined.Matches(labels.Set{"env": "prod"})).To(BeFalse())
		Expect(combined.String()).To(Equal("env in (prod,staging),team=web"))
	})

	It("keeps Everything selectors as they are", func() {
		teamWeb := mustSelector(metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}})
		combined, err := combinedSelector(labels.Everything(), teamWeb)
		Expect(err).NotTo(HaveOccurred())
		Expect(combined.String()).To(Equal("a=b"))
	})
})
