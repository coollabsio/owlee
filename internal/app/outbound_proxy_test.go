package app

import (
	"net/http"
	"testing"
)

// The dial guard sees only the proxy's address, so a guarded client may not
// use a proxy.
func TestMonitorClientsUseNoProxy(t *testing.T) {
	proxy := func(client *http.Client) bool {
		return client.Transport.(userAgentTransport).next.(*http.Transport).Proxy != nil
	}
	for _, privateTargets := range []bool{true, false} {
		clients := MonitorHTTPClients(privateTargets)
		if proxy(clients.Follow) || proxy(clients.Direct) || proxy(clients.Webhook) || proxy(clients.PrivateWebhook) {
			t.Errorf("a monitor client with private targets %v uses a proxy", privateTargets)
		}
	}
	if clients := NewHTTPClients(); !proxy(clients.Follow) || !proxy(clients.Direct) || proxy(clients.Webhook) || proxy(clients.PrivateWebhook) {
		t.Error("the unguarded clients do not use the proxy of the environment")
	}
}
