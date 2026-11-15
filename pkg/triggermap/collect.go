package triggermap

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
)

// endpoint is a listable resource the rules can match, resolved through discovery.
type endpoint struct {
	gvr        schema.GroupVersionResource
	kind       string
	namespaced bool
}

// candidate is an object to patch.
type candidate struct {
	endpoint endpoint
	object   *Resource
}

// discoverEndpoints resolves the policy matchConstraints rules to listable
// endpoints using discovery. Only endpoints whose rules allow UPDATE are kept,
// since a no-op patch is an update. Warnings are returned separately.
func discoverEndpoints(discoveryClient discovery.DiscoveryInterface, policy *Policy) ([]endpoint, []string, error) {
	_, lists, err := discoveryClient.ServerGroupsAndResources()
	if err != nil && len(lists) == 0 {
		// aggregated apiservers can have groups that fail discovery entirely
		return nil, nil, fmt.Errorf("discovering resources: %w", err)
	}

	endpoints := []endpoint{}
	ignored := 0 // endpoints the rules match, but no matching rule allows UPDATE
	for _, list := range lists {
		groupVersion, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			continue
		}
		for _, apiResource := range list.APIResources {
			if strings.Contains(apiResource.Name, "/") { // subresources are triggered with their parent object
				continue
			}
			if !slices.Contains(apiResource.Verbs, "list") {
				continue
			}
			gvr := groupVersion.WithResource(apiResource.Name)
			if !matchesAnyGVR(policy.matcher.rules, gvr) {
				continue
			}
			if !updatable(policy.matcher.rules, gvr) {
				ignored++
				continue
			}
			endpoints = append(endpoints, endpoint{
				gvr:        gvr,
				kind:       apiResource.Kind,
				namespaced: apiResource.Namespaced,
			})
		}
	}

	var warnings []string
	if len(endpoints) == 0 && ignored > 0 {
		warnings = append(warnings, "policy rules do not allow UPDATE, a no-op patch cannot trigger it")
	}
	return endpoints, warnings, nil
}

// collect lists all objects the bindings may match and filters them down to
// candidates. Label selectors are sent to the apiserver, matchConditions are
// evaluated client-side. Objects matching multiple bindings are deduped.
func collect(
	ctx context.Context,
	client DynamicClient,
	policy *Policy,
	endpoints []endpoint,
	options Options,
) ([]*candidate, []Result, error) {
	var namespaces map[string]labels.Set
	if policy.hasNamespaceSelector() {
		var err error
		if namespaces, err = loadNamespaces(ctx, client); err != nil {
			return nil, nil, err
		}
	}

	// one list per endpoint and distinct combined objectSelector, bindings
	// sharing a selector share the list
	selectorMatchers := map[schema.GroupVersionResource]map[string][]*matcher{} // gvr -> selector -> binding matchers
	for i, bindingMatcher := range policy.bindingMatchers {
		for _, e := range endpoints {
			if !bindingCovers(bindingMatcher, e) {
				continue
			}
			selector, err := combinedSelector(policy.matcher.objectSelector, bindingMatcher.objectSelector)
			if err != nil {
				return nil, nil, fmt.Errorf("binding %s: objectSelector: %w", policy.Bindings[i].Name, err)
			}
			if selectorMatchers[e.gvr] == nil {
				selectorMatchers[e.gvr] = map[string][]*matcher{}
			}
			selectorString := selector.String()
			if !slices.Contains(selectorMatchers[e.gvr][selectorString], bindingMatcher) {
				selectorMatchers[e.gvr][selectorString] = append(selectorMatchers[e.gvr][selectorString], bindingMatcher)
			}
		}
	}

	candidates := []*candidate{}
	results := []Result{}
	seen := map[string]bool{}
	for gvr, selectors := range selectorMatchers {
		e := findEndpoint(endpoints, gvr)
		// --namespace only scopes namespaced resources, cluster scoped ones ignore it
		listNamespace := namespaceFor(options.Namespace, e.namespaced)
		for selectorString := range selectors {
			list, err := client.Resource(gvr).
				Namespace(listNamespace).
				List(ctx, metav1.ListOptions{LabelSelector: selectorString})
			if err != nil {
				return nil, nil, fmt.Errorf("listing %s: %w", gvr, err)
			}
			for i := range list.Items {
				object := &list.Items[i]
				key := fmt.Sprintf("%s/%s/%s", gvr, object.GetNamespace(), object.GetName())
				if seen[key] {
					continue
				}
				seen[key] = true

				matched, result := policy.match(ctx, options, object, *e, namespaces)
				if result != nil { // matchCondition error, the apiserver would reject the patch
					results = append(results, *result)
				}
				if matched {
					candidates = append(candidates, &candidate{endpoint: *e, object: object})
				}
			}
		}
	}
	return candidates, results, nil
}

// match reports if the policy selects the object for at least one binding.
// A nil result means no match, otherwise it is a matchCondition error.
func (p *Policy) match(
	ctx context.Context,
	options Options,
	resource *Resource,
	e endpoint,
	namespaces map[string]labels.Set,
) (bool, *Result) {
	if !p.matcher.match(resource, e, namespaces) {
		return false, nil
	}

	var firstError *Result
	for i, binding := range p.Bindings {
		if !p.bindingMatchers[i].match(resource, e, namespaces) {
			continue
		}
		if p.cel == nil {
			return true, nil
		}
		matched, err := p.matchCEL(ctx, options, binding.Name, resource, e)
		if err != nil {
			if firstError == nil {
				firstError = &Result{
					APIVersion: resource.GetAPIVersion(),
					Kind:       resource.GetKind(),
					Namespace:  resource.GetNamespace(),
					Name:       resource.GetName(),
					Verdict:    Error,
					Message:    fmt.Sprintf("matchCondition %s: %v", binding.Name, err),
				}
			}
			continue
		}
		if matched {
			return true, nil
		}
	}
	return false, firstError
}

// bindingCovers reports if a binding matcher can match the endpoint at all,
// so listing and matching are skipped for resources the binding never selects
func bindingCovers(bindingMatcher *matcher, e endpoint) bool {
	if len(bindingMatcher.rules) == 0 {
		return true // a binding without resourceRules does not constrain matching
	}
	return matchesAnyGVR(bindingMatcher.rules, e.gvr)
}

func loadNamespaces(ctx context.Context, client DynamicClient) (map[string]labels.Set, error) {
	list, err := client.Resource(corev1.SchemeGroupVersion.WithResource("namespaces")).
		List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing namespaces: %w", err)
	}
	namespaces := map[string]labels.Set{}
	for _, namespace := range list.Items {
		namespaces[namespace.GetName()] = labels.Set(namespace.GetLabels())
	}
	return namespaces, nil
}

func namespaceFor(namespace string, namespaced bool) string {
	if namespace == "" || !namespaced {
		return metav1.NamespaceAll
	}
	return namespace
}

func findEndpoint(endpoints []endpoint, gvr schema.GroupVersionResource) *endpoint {
	for i := range endpoints {
		if endpoints[i].gvr == gvr {
			return &endpoints[i]
		}
	}
	return nil
}
