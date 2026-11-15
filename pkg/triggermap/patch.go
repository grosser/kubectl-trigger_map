package triggermap

import (
	"context"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
)

// noopPatch is an empty JSON merge patch: it changes nothing, but the request
// still goes through the full admission chain, so the policy re-applies its
// mutations to bring the object back into a consistent state
var noopPatch = []byte("{}")

// defaultConcurrency patches many objects fast without hammering the apiserver
const defaultConcurrency = 10

// concurrency keeps the default when options were built without the flag defaults
func (o Options) concurrency() int {
	if o.Concurrency <= 0 {
		return defaultConcurrency
	}
	return o.Concurrency
}

// patchAll patches the candidates in parallel and returns one result per candidate.
func patchAll(client DynamicClient, candidates []*candidate, options Options) []Result {
	results := make([]Result, len(candidates))
	queue := make(chan int)

	workers := options.concurrency()
	var waitGroup sync.WaitGroup
	for range workers {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for i := range queue {
				results[i] = patch(context.Background(), client, candidates[i])
			}
		}()
	}

	for i := range candidates {
		queue <- i
	}
	close(queue)
	waitGroup.Wait()

	return results
}

// patch sends the no-op patch to one object
func patch(ctx context.Context, client DynamicClient, target *candidate) Result {
	result := Result{
		APIVersion: target.object.GetAPIVersion(),
		Kind:       target.object.GetKind(),
		Namespace:  target.object.GetNamespace(),
		Name:       target.object.GetName(),
		Verdict:    Patched,
	}
	_, err := client.Resource(target.endpoint.gvr).
		Namespace(target.object.GetNamespace()).
		Patch(ctx, target.object.GetName(), k8stypes.MergePatchType, noopPatch, metav1.PatchOptions{})
	if err != nil {
		result.Verdict = Error
		result.Message = err.Error()
	}
	return result
}
