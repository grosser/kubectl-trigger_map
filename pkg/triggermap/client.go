package triggermap

import (
	"fmt"

	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// DynamicClient alias keeps signatures readable
type DynamicClient = dynamic.Interface

// newClients builds clients from the default kubeconfig rules, honoring context and impersonation
func newClients(options Options) (DynamicClient, discovery.DiscoveryInterface, error) {
	if options.User == "" && len(options.Groups) > 0 {
		return nil, nil, fmt.Errorf("--as-group requires --as")
	}

	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{CurrentContext: options.Context},
	).ClientConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("loading kubeconfig: %w", err)
	}
	if options.User != "" {
		config.Impersonate = rest.ImpersonationConfig{UserName: options.User, Groups: options.Groups}
	}
	config.QPS, config.Burst = 25, 50 // listing and patching many objects, but still polite to the apiserver

	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, nil, err
	}
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, nil, err
	}
	return dynamicClient, discoveryClient, nil
}
