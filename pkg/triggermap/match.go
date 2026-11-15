package triggermap

import (
	"slices"

	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Resource is an object to trigger, unstructured so we do not need to know its type.
type Resource = unstructured.Unstructured

// matcher is a compiled matchConstraints or binding matchResources, selectors are
// converted once so matching many objects stays cheap.
type matcher struct {
	source            string // "matchConstraints" or "binding <name>", for error messages
	rules             []admissionregistrationv1beta1.NamedRuleWithOperations
	excludeRules      []admissionregistrationv1beta1.NamedRuleWithOperations
	objectSelector    labels.Selector
	namespaceSelector labels.Selector
}

func newMatcher(source string, match *admissionregistrationv1beta1.MatchResources) (*matcher, error) {
	everything := labels.Everything()
	if match == nil {
		return &matcher{source: source, objectSelector: everything, namespaceSelector: everything}, nil
	}

	objectSelector, err := newSelector(match.ObjectSelector)
	if err != nil {
		return nil, err
	}
	namespaceSelector, err := newSelector(match.NamespaceSelector)
	if err != nil {
		return nil, err
	}
	return &matcher{
		source:            source,
		rules:             match.ResourceRules,
		excludeRules:      match.ExcludeResourceRules,
		objectSelector:    objectSelector,
		namespaceSelector: namespaceSelector,
	}, nil
}

// match reports if the matcher selects the object. The endpoint supplies the
// group version resource and scope the object would be requested under, which
// is more accurate than guessing the resource from the kind.
func (m *matcher) match(resource *Resource, e endpoint, namespaces map[string]labels.Set) bool {
	if len(m.rules) > 0 && !matchesAnyRule(m.rules, resource, e) {
		return false
	}
	if matchesAnyRule(m.excludeRules, resource, e) {
		return false
	}
	if !m.objectSelector.Matches(labels.Set(resource.GetLabels())) {
		return false
	}
	if m.namespaceSelector.Empty() || namespaces == nil {
		return true
	}
	if e.namespaced {
		namespaceLabels, found := namespaces[resource.GetNamespace()]
		if !found {
			return false
		}
		return m.namespaceSelector.Matches(namespaceLabels)
	}
	if e.kind == "Namespace" { // namespaceSelector matches the namespace object's own labels
		return m.namespaceSelector.Matches(labels.Set(resource.GetLabels()))
	}
	return true // other cluster scoped resources are never skipped by namespaceSelector
}

// hasNamespaceSelector reports if any matcher needs namespace labels to decide
func (p *Policy) hasNamespaceSelector() bool {
	matchers := append([]*matcher{p.matcher}, p.bindingMatchers...)
	return slices.ContainsFunc(matchers, func(m *matcher) bool { return !m.namespaceSelector.Empty() })
}

func matchesAnyRule(rules []admissionregistrationv1beta1.NamedRuleWithOperations, resource *Resource, e endpoint) bool {
	return slices.ContainsFunc(rules, func(rule admissionregistrationv1beta1.NamedRuleWithOperations) bool {
		return matchesRule(rule, resource, e)
	})
}

func matchesRule(rule admissionregistrationv1beta1.NamedRuleWithOperations, resource *Resource, e endpoint) bool {
	matchesName := len(rule.ResourceNames) == 0 || slices.Contains(rule.ResourceNames, resource.GetName())
	return matchesName &&
		contains(rule.Operations, updateOperation) &&
		contains(rule.APIGroups, e.gvr.Group) &&
		contains(rule.APIVersions, e.gvr.Version) &&
		contains(rule.Resources, e.gvr.Resource)
}

// updateOperation is the operation a no-op patch performs, only rules that allow
// it can be triggered by this tool
var updateOperation = admissionregistrationv1beta1.Update

// matchesAnyGVR reports if any rule selects the group version resource,
// ignoring operations and resource names which need an object to decide
func matchesAnyGVR(rules []admissionregistrationv1beta1.NamedRuleWithOperations, gvr schema.GroupVersionResource) bool {
	return slices.ContainsFunc(rules, func(rule admissionregistrationv1beta1.NamedRuleWithOperations) bool {
		return contains(rule.APIGroups, gvr.Group) &&
			contains(rule.APIVersions, gvr.Version) &&
			contains(rule.Resources, gvr.Resource)
	})
}

// updatable reports if any rule that selects the gvr allows UPDATE
func updatable(rules []admissionregistrationv1beta1.NamedRuleWithOperations, gvr schema.GroupVersionResource) bool {
	return slices.ContainsFunc(rules, func(rule admissionregistrationv1beta1.NamedRuleWithOperations) bool {
		return contains(rule.Operations, updateOperation) &&
			contains(rule.APIGroups, gvr.Group) &&
			contains(rule.APIVersions, gvr.Version) &&
			contains(rule.Resources, gvr.Resource)
	})
}

// contains checks a rules values, which support "*" as a wildcard
func contains[T ~string](values []T, wanted T) bool {
	return slices.ContainsFunc(values, func(value T) bool { return value == "*" || value == wanted })
}

// newSelector converts a selector, a missing selector matches everything
func newSelector(selector *metav1.LabelSelector) (labels.Selector, error) {
	if selector == nil {
		return labels.Everything(), nil
	}
	return metav1.LabelSelectorAsSelector(selector)
}

// combinedSelector merges the policy and a binding objectSelector into one
// selector that can be sent to the apiserver, so the apiserver does the filtering
func combinedSelector(policy labels.Selector, binding labels.Selector) (labels.Selector, error) {
	requirements := labels.Requirements{}
	for _, selector := range []labels.Selector{policy, binding} {
		found, selectable := selector.Requirements()
		if !selectable { // Everything() or Nothing() cannot be expressed as requirements
			return selector, nil
		}
		requirements = append(requirements, found...)
	}
	return labels.NewSelector().Add(requirements...), nil
}
