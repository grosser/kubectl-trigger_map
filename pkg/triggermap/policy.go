package triggermap

import (
	"context"
	"fmt"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/admission"
	"k8s.io/apiserver/pkg/admission/plugin/cel"
	plugincel "k8s.io/apiserver/pkg/admission/plugin/cel"
	"k8s.io/apiserver/pkg/admission/plugin/policy/mutating"
	"k8s.io/apiserver/pkg/admission/plugin/webhook/matchconditions"
	"k8s.io/apiserver/pkg/authentication/user"
	"k8s.io/apiserver/pkg/cel/environment"
)

const (
	defaultUser         = "kubectl-trigger_map" // request.userInfo.username when --as is not given
	systemAuthenticated = "system:authenticated"
)

// mapGroupVersion is the apiVersion MutatingAdmissionPolicies are served under
var mapGroupVersion = schema.GroupVersion{Group: "admissionregistration.k8s.io", Version: "v1beta1"}

// Policy is a MutatingAdmissionPolicy plus the bindings that select objects for it.
type Policy struct {
	Policy   *admissionregistrationv1beta1.MutatingAdmissionPolicy
	Bindings []*admissionregistrationv1beta1.MutatingAdmissionPolicyBinding
	matcher  *matcher // from matchConstraints

	bindingMatchers []*matcher
	cel             matchconditions.Matcher                                 // nil when the policy has no matchConditions
	params          map[string]*Resource                                    // binding name -> resolved paramRef
	namespaces      map[string]labels.Set                                   // nil until namespaces were loaded
	endpointKinds   map[schema.GroupVersionKind]schema.GroupVersionResource // for resolving paramKind
}

// loadPolicy reads the MutatingAdmissionPolicy and keeps the bindings that bind to it.
func loadPolicy(ctx context.Context, client DynamicClient, name string) (*Policy, error) {
	raw, err := client.Resource(gvrFor(mapGroupVersion, "mutatingadmissionpolicies")).
		Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("getting MutatingAdmissionPolicy %s: %w", name, err)
	}

	policy := &Policy{Policy: &admissionregistrationv1beta1.MutatingAdmissionPolicy{}}
	if err = convert(raw, policy.Policy); err != nil {
		return nil, fmt.Errorf("MutatingAdmissionPolicy %s: %w", name, err)
	}

	bindings, err := client.Resource(gvrFor(mapGroupVersion, "mutatingadmissionpolicybindings")).
		List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing MutatingAdmissionPolicyBindings: %w", err)
	}
	for _, binding := range bindings.Items {
		typed := &admissionregistrationv1beta1.MutatingAdmissionPolicyBinding{}
		if err = convert(&binding, typed); err != nil {
			return nil, fmt.Errorf("MutatingAdmissionPolicyBinding %s: %w", binding.GetName(), err)
		}
		if typed.Spec.PolicyName == name {
			policy.Bindings = append(policy.Bindings, typed)
		}
	}

	if policy.matcher, err = newMatcher("matchConstraints", policy.Policy.Spec.MatchConstraints); err != nil {
		return nil, fmt.Errorf("MutatingAdmissionPolicy %s: matchConstraints: %w", name, err)
	}
	for _, binding := range policy.Bindings {
		// a binding without matchResources does not constrain matching
		matcher, err := newMatcher("binding "+binding.Name, binding.Spec.MatchResources)
		if err != nil {
			return nil, fmt.Errorf("binding %s: matchResources: %w", binding.Name, err)
		}
		policy.bindingMatchers = append(policy.bindingMatchers, matcher)
	}
	policy.cel = compileMatcher(policy.Policy)
	return policy, nil
}

// loadParams resolves the param object each binding references, params are
// needed to evaluate the policy matchConditions client-side. Endpoints must
// have been discovered, paramKind is resolved through the discovered kinds.
func (p *Policy) loadParams(ctx context.Context, client DynamicClient, endpoints []endpoint) error {
	paramKind := p.Policy.Spec.ParamKind
	if paramKind == nil {
		return nil
	}
	p.params = map[string]*Resource{}
	for _, binding := range p.Bindings {
		ref := binding.Spec.ParamRef
		if ref == nil || ref.Name == "" {
			continue // the apiserver binds params to null when the binding has no paramRef
		}
		if ref.Selector != nil {
			return fmt.Errorf("binding %s: paramRef selector is not supported, use name and namespace", binding.Name)
		}
		gvr, found := gvrForKind(paramKind.APIVersion, paramKind.Kind, endpoints)
		if !found {
			return fmt.Errorf(
				"binding %s: paramKind %s %s was not found in the cluster",
				binding.Name, paramKind.APIVersion, paramKind.Kind,
			)
		}
		params, err := client.Resource(gvr).Namespace(ref.Namespace).
			Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("binding %s: getting param %s/%s: %w", binding.Name, ref.Namespace, ref.Name, err)
		}
		p.params[binding.Name] = params
	}
	return nil
}

// gvrFor maps a group version and plural resource name to a GVR
func gvrFor(groupVersion schema.GroupVersion, resource string) schema.GroupVersionResource {
	return groupVersion.WithResource(resource)
}

// gvrForKind finds the GVR of a paramKind among the discovered endpoints
func gvrForKind(apiVersion string, kind string, endpoints []endpoint) (schema.GroupVersionResource, bool) {
	groupVersion, _ := schema.ParseGroupVersion(apiVersion)
	for _, e := range endpoints {
		if e.gvr.GroupVersion() == groupVersion && e.kind == kind {
			return e.gvr, true
		}
	}
	return schema.GroupVersionResource{}, false
}

// compileMatcher mirrors the unexported mutating.compilePolicy, building a
// matchconditions.Matcher from the policy matchConditions using the same CEL
// environment the apiserver uses.
func compileMatcher(policy *admissionregistrationv1beta1.MutatingAdmissionPolicy) matchconditions.Matcher {
	conditions := policy.Spec.MatchConditions
	if len(conditions) == 0 {
		return nil
	}

	hasParams := policy.Spec.ParamKind != nil
	opts := plugincel.OptionalVariableDeclarations{HasParams: hasParams, StrictCost: true, HasAuthorizer: true}
	envSet := environment.MustBaseEnvSet(environment.DefaultCompatibilityVersion(), true)
	compiler, err := cel.NewCompositedCompiler(envSet)
	check(err)
	compiler.CompileAndStoreVariables(convertVariables(policy.Spec.Variables), opts, environment.StoredExpressions)

	accessors := make([]cel.ExpressionAccessor, len(conditions))
	for i := range conditions {
		// matchconditions.Matcher operates on the v1 type, v1beta1 has identical fields
		condition := admissionregistrationv1.MatchCondition{
			Name:       conditions[i].Name,
			Expression: conditions[i].Expression,
		}
		accessors[i] = (*matchconditions.MatchCondition)(&condition)
	}
	return matchconditions.NewMatcher(
		compiler.CompileCondition(accessors, opts, environment.StoredExpressions),
		toV1FailurePolicy(policy.Spec.FailurePolicy),
		"policy", "validate", policy.Name,
	)
}

// matchCEL evaluates the policy matchConditions for one binding, simulating an
// UPDATE request on the object, which is what the no-op patch will produce.
func (p *Policy) matchCEL(
	ctx context.Context,
	options Options,
	bindingName string,
	resource *Resource,
	e endpoint,
) (bool, error) {
	username := options.User
	if username == "" {
		username = defaultUser
	}
	groups := options.Groups
	if len(groups) == 0 {
		groups = []string{systemAuthenticated}
	}
	gvk := resource.GroupVersionKind()
	attributes := admission.NewAttributesRecord(
		resource, resource.DeepCopy(), gvk,
		resource.GetNamespace(), resource.GetName(), e.gvr, "",
		admission.Update, nil, false,
		&user.DefaultInfo{Name: username, Groups: groups},
	)
	result := p.cel.Match(ctx, &admission.VersionedAttributes{
		Attributes:      attributes,
		VersionedObject: resource,
		VersionedKind:   gvk,
	}, p.params[bindingName], nil)
	return result.Matches, result.Error
}

func toV1FailurePolicy(
	policy *admissionregistrationv1beta1.FailurePolicyType,
) *admissionregistrationv1.FailurePolicyType {
	if policy == nil {
		return nil
	}
	converted := admissionregistrationv1.FailurePolicyType(*policy)
	return &converted
}

func convertVariables(in []admissionregistrationv1beta1.Variable) []cel.NamedExpressionAccessor {
	out := make([]cel.NamedExpressionAccessor, len(in))
	for i, variable := range in {
		out[i] = &mutating.Variable{Name: variable.Name, Expression: variable.Expression}
	}
	return out
}

// convert an unstructured object into a typed resource
func convert(from *Resource, into any) error {
	return runtime.DefaultUnstructuredConverter.FromUnstructured(from.Object, into)
}
