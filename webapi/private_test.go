package webapi

import (
	"net/http"
	"testing"
)

func TestClientAgentProxyRouteRequiresPost(t *testing.T) {
	if !allowedAIPath(http.MethodPost, "/api2/ai/proxy") {
		t.Fatal("private note client agent needs the model proxy")
	}
	if allowedAIPath(http.MethodGet, "/api2/ai/proxy") {
		t.Fatal("model proxy must reject GET")
	}
}
