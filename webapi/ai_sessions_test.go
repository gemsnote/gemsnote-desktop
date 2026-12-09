package webapi

import (
	"net/http"
	"testing"
)

func TestClientConversationRoutes(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if !allowedAIPath(method, "/api2/ai/client-sessions") {
			t.Fatal("conversation route blocked", method)
		}
	}
	if !allowedAIPath(http.MethodDelete, "/api2/ai/client-sessions/507f1f77bcf86cd799439011") {
		t.Fatal("delete blocked")
	}
	for _, path := range []string{"/api2/ai/client-sessions/../../admin", "/api2/ai/client-sessions/invalid"} {
		if allowedAIPath(http.MethodDelete, path) {
			t.Fatal("invalid path accepted", path)
		}
	}
}
