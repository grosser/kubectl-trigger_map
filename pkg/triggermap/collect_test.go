package triggermap

import (
	"os"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	discoveryfake "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

var _ = Describe("trigger", func() {
	deploymentGVR := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	mapGVR := gvrFor(mapGroupVersion, "mutatingadmissionpolicies")
	bindingGVR := gvrFor(mapGroupVersion, "mutatingadmissionpolicybindings")

	toUnstructured := func(object any) *unstructured.Unstructured {
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
		Expect(err).NotTo(HaveOccurred())
		return &unstructured.Unstructured{Object: raw}
	}

	mutatingPolicy := func(
		name string,
		matchConditions []admissionregistrationv1beta1.MatchCondition,
	) *unstructured.Unstructured {
		return toUnstructured(&admissionregistrationv1beta1.MutatingAdmissionPolicy{
			TypeMeta:   metav1.TypeMeta{Kind: "MutatingAdmissionPolicy", APIVersion: mapGroupVersion.String()},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: admissionregistrationv1beta1.MutatingAdmissionPolicySpec{
				MatchConstraints: &admissionregistrationv1beta1.MatchResources{
					ResourceRules: []admissionregistrationv1beta1.NamedRuleWithOperations{{
						RuleWithOperations: admissionregistrationv1beta1.RuleWithOperations{
							Operations: []admissionregistrationv1beta1.OperationType{"*"},
							Rule: admissionregistrationv1beta1.Rule{
								APIGroups:   []string{"apps"},
								APIVersions: []string{"v1"},
								Resources:   []string{"deployments"},
							},
						},
					}},
				},
				MatchConditions: matchConditions,
			},
		})
	}

	binding := func(name string, policyName string, objectSelector map[string]string) *unstructured.Unstructured {
		var matchResources *admissionregistrationv1beta1.MatchResources
		if objectSelector != nil { // a binding without matchResources does not constrain matching
			matchResources = &admissionregistrationv1beta1.MatchResources{
				ObjectSelector: &metav1.LabelSelector{MatchLabels: objectSelector},
			}
		}
		return toUnstructured(&admissionregistrationv1beta1.MutatingAdmissionPolicyBinding{
			TypeMeta:   metav1.TypeMeta{Kind: "MutatingAdmissionPolicyBinding", APIVersion: mapGroupVersion.String()},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: admissionregistrationv1beta1.MutatingAdmissionPolicyBindingSpec{
				PolicyName:     policyName,
				MatchResources: matchResources,
			},
		})
	}

	deployment := func(namespace string, name string, objectLabels map[string]string) *unstructured.Unstructured {
		labelsAny := map[string]any{}
		for key, value := range objectLabels {
			labelsAny[key] = value
		}
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"namespace": namespace,
				"name":      name,
				"labels":    labelsAny,
			},
		}}
	}

	type patches struct {
		mutex   sync.Mutex
		bodies  []string
		targets []string
	}
	patchRecorder := func() (*patches, *dynamicfake.FakeDynamicClient, *discoveryfake.FakeDiscovery) {
		recorded := &patches{}
		client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
			runtime.NewScheme(),
			map[schema.GroupVersionResource]string{
				deploymentGVR: "DeploymentList",
				mapGVR:        "MutatingAdmissionPolicyList",
				bindingGVR:    "MutatingAdmissionPolicyBindingList",
			},
		)
		client.PrependReactor("patch", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
			patchAction := action.(k8stesting.PatchAction)
			recorded.mutex.Lock()
			defer recorded.mutex.Unlock()
			recorded.bodies = append(recorded.bodies, string(patchAction.GetPatch()))
			recorded.targets = append(recorded.targets, patchAction.GetNamespace()+"/"+patchAction.GetName())
			return true, nil, nil
		})
		discovery := &discoveryfake.FakeDiscovery{Fake: &k8stesting.Fake{Resources: []*metav1.APIResourceList{
			{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{
				{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: []string{"list", "get", "patch"}},
			}},
		}}}
		return recorded, client, discovery
	}

	It("patches all matching objects once, deduped across bindings", func() {
		patches, client, discovery := patchRecorder()
		Expect(create(client, mutatingPolicy("foo", nil))).NotTo(HaveOccurred())
		for _, object := range []*unstructured.Unstructured{
			binding("web-only", "foo", map[string]string{"team": "web"}),
			binding("everything", "foo", nil),
			deployment("apps", "web", map[string]string{"team": "web"}),
			deployment("apps", "api", map[string]string{"team": "api"}),
			deployment("other", "other", map[string]string{"team": "web"}),
		} {
			Expect(create(client, object)).NotTo(HaveOccurred())
		}

		code, stdout, stderr, err := runTrigger(client, discovery, Options{Yes: true}, "foo")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0))
		expectPatched(stdout, "apps/web", "apps/api", "other/other")
		Expect(stderr).To(ContainSubstring("patched 3, errors 0"))
		patches.mutex.Lock()
		defer patches.mutex.Unlock()
		Expect(patches.bodies).To(Equal([]string{"{}", "{}", "{}"}))
	})

	It("filters by binding objectSelector and sends it to the apiserver", func() {
		patches, client, discovery := patchRecorder()
		Expect(create(client, mutatingPolicy("foo", nil))).NotTo(HaveOccurred())
		for _, object := range []*unstructured.Unstructured{
			binding("web-only", "foo", map[string]string{"team": "web"}),
			deployment("apps", "web", map[string]string{"team": "web"}),
			deployment("apps", "api", map[string]string{"team": "api"}),
		} {
			Expect(create(client, object)).NotTo(HaveOccurred())
		}

		code, stdout, _, err := runTrigger(client, discovery, Options{Yes: true}, "foo")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0))
		expectPatched(stdout, "apps/web")
		patches.mutex.Lock()
		defer patches.mutex.Unlock()
		Expect(patches.targets).To(Equal([]string{"apps/web"}))
	})

	It("reports matchCondition errors and exits 1", func() {
		_, client, discovery := patchRecorder()
		broken := []admissionregistrationv1beta1.MatchCondition{
			{Name: "broken", Expression: "object.metadata.labels.missing.field == 'x'"},
		}
		for _, object := range []*unstructured.Unstructured{
			mutatingPolicy("foo", broken),
			binding("everything", "foo", nil),
			deployment("apps", "web", nil),
		} {
			Expect(create(client, object)).NotTo(HaveOccurred())
		}

		code, stdout, stderr, err := runTrigger(client, discovery, Options{Yes: true}, "foo")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(1))
		Expect(stdout).To(ContainSubstring("ERROR"))
		Expect(stdout).To(ContainSubstring("apps/web"))
		Expect(stderr).To(ContainSubstring("patched 0, errors 1"))
	})

	It("warns and exits 0 when the policy has no bindings", func() {
		_, client, discovery := patchRecorder()
		Expect(create(client, mutatingPolicy("foo", nil))).NotTo(HaveOccurred())

		code, stdout, stderr, err := runTrigger(client, discovery, Options{Yes: true}, "foo")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0))
		Expect(stdout).To(Equal(""))
		Expect(stderr).To(ContainSubstring("found no MutatingAdmissionPolicyBinding for foo"))
	})

	It("refuses to patch without --yes when stdin is not a terminal", func() {
		pipeRead, _, err := os.Pipe() // a pipe is never a terminal, unlike the test binary's stdin
		Expect(err).NotTo(HaveOccurred())
		defer pipeRead.Close()

		err = prompt(1, pipeRead, &strings.Builder{})
		Expect(err).To(MatchError(ContainSubstring("refusing to patch 1 objects without --yes")))
	})

	It("accepts the confirmation prompt with yes", func() {
		patches, client, discovery := patchRecorder()
		for _, object := range []*unstructured.Unstructured{
			mutatingPolicy("foo", nil),
			binding("everything", "foo", nil),
			deployment("apps", "web", nil),
		} {
			Expect(create(client, object)).NotTo(HaveOccurred())
		}

		code, _, stderr, err := runTrigger(client, discovery, Options{stdin: strings.NewReader("y\n")}, "foo")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0))
		Expect(stderr).To(ContainSubstring("Patch 1 objects?"))
		patches.mutex.Lock()
		defer patches.mutex.Unlock()
		Expect(patches.bodies).To(Equal([]string{"{}"}))
	})

	It("aborts when the confirmation prompt is not confirmed", func() {
		_, client, discovery := patchRecorder()
		for _, object := range []*unstructured.Unstructured{
			mutatingPolicy("foo", nil),
			binding("everything", "foo", nil),
			deployment("apps", "web", nil),
		} {
			Expect(create(client, object)).NotTo(HaveOccurred())
		}

		_, stdout, _, err := runTrigger(client, discovery, Options{stdin: strings.NewReader("n\n")}, "foo")
		Expect(err).To(MatchError("aborted"))
		Expect(stdout).To(Equal(""))
	})
})

// create stores an unstructured object in the fake tracker under its own group version resource
func create(client *dynamicfake.FakeDynamicClient, object *unstructured.Unstructured) error {
	gvr, _ := meta.UnsafeGuessKindToResource(object.GroupVersionKind())
	return client.Tracker().Create(gvr, object, object.GetNamespace())
}

// runTrigger runs the testable core of the command
func runTrigger(
	client DynamicClient,
	discovery discovery.DiscoveryInterface,
	options Options,
	policyName string,
) (int, string, string, error) {
	stdout := &strings.Builder{}
	stderr := &strings.Builder{}
	code, err := trigger(client, discovery, options, policyName, stdout, stderr)
	return code, stdout.String(), stderr.String(), err
}

// expectPatched asserts one PATCHED line per object, in any order
func expectPatched(stdout string, expected ...string) {
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	Expect(lines).To(HaveLen(len(expected)))
	for _, wanted := range expected {
		Expect(lines).To(ContainElement(ContainSubstring(wanted)))
	}
	for _, line := range lines {
		Expect(line).To(ContainSubstring("PATCHED"))
	}
}
