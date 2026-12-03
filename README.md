# kubectl-trigger_map

kubectl plugin that triggers a MutatingAdmissionPolicy against every object it matches

update MAP + trigger:
- all objects get patched back into a consistent state
- any breakage shows up as errors instantly

## Usage

```
kubectl-trigger_map [options] <policy-name>

  <apiVersion>/<kind> <namespace>/<name> PATCHED|ERROR <message>

Exit status: 0 = all patched, 1 = at least one error, 2 = error
```

Options:

- `--context` kubeconfig context to use
- `--as` / `--as-group` impersonate a user / groups, repeatable
- `--namespace` limit listing to one namespace
- `--concurrency` parallel patches, default 10
- `--yes` skip the confirmation prompt
- `--json` print results as a json array

Since the tool runs as `kubectl-trigger_map`, it also works as a kubectl plugin:
`kubectl trigger-map foo --context bar --as x --as-group y`.

## Install

```sh
# install to ~/.local/bin, then rename so kubectl finds it as `kubectl trigger-map` (needs the underscore)
GOBIN=~/.local/bin go install github.com/grosser/kubectl-trigger-map@latest
mv ~/.local/bin/kubectl-trigger-map ~/.local/bin/kubectl-trigger_map
```

Make sure `~/.local/bin` is in your `PATH`.

## Matching

For each binding of the policy it lists all matching objects (resource rules,
objectSelector and namespaceSelector are evaluated client-side, label selectors
are pushed down to the apiserver, matchConditions are evaluated with the same
CEL environment the apiserver uses) and sends a no-op patch to each object.
The patch changes nothing, but the request runs through real admission, so the
policy re-applies its mutations.

## Build

```sh
make install # builds and installs to ~/.local/bin
```

## Test locally without installing

```sh
go run . foo --context bar --as x --as-group y
```

## Notes

- Requires a cluster serving MutatingAdmissionPolicies under
  `admissionregistration.k8s.io/v1beta1` (kubernetes 1.34+)
- Only top-level resources are triggered, subresources (`pods/status`) are
  triggered with their parent object
- Only rules that allow UPDATE can be triggered by a patch
- matchConditions using the `authorizer` variable are evaluated by the
  apiserver during the patch, not client-side
