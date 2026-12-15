package webapi

import (
	"encoding/json"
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

func TestConversationReferencesUsePortableIDs(t *testing.T) {
	snapshot := `{"messages":[{"role":"assistant","text":"local-note"}],"state":{"readIDs":["local-note","unchanged"],"privateReadIDs":["local-note"],"notebookReadIDs":["local-book"],"privateNotebookReadIDs":["local-book"]}}`
	replace := func(from, to string) func(string) string {
		return func(id string) string {
			if id == from {
				return to
			}
			return id
		}
	}
	toServer := mapAIConversationReferences(snapshot, replace("local-note", "server-note"), replace("local-book", "server-book"))
	encoded, ok := toServer.(string)
	if !ok {
		t.Fatal("string snapshot encoding changed")
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(encoded), &object); err != nil {
		t.Fatal(err)
	}
	state := object["state"].(map[string]any)
	if got := state["readIDs"].([]any); got[0] != "server-note" || got[1] != "unchanged" {
		t.Fatalf("read references = %v", got)
	}
	if got := state["privateNotebookReadIDs"].([]any); got[0] != "server-book" {
		t.Fatalf("private notebook references = %v", got)
	}

	toDesktop, ok := mapAIConversationReferences(object, replace("server-note", "another-local-note"), replace("server-book", "another-local-book")).(map[string]any)
	if !ok {
		t.Fatal("object snapshot encoding changed")
	}
	state = toDesktop["state"].(map[string]any)
	if got := state["privateReadIDs"].([]any); got[0] != "another-local-note" {
		t.Fatalf("private read references = %v", got)
	}
	if got := state["notebookReadIDs"].([]any); got[0] != "another-local-book" {
		t.Fatalf("notebook references = %v", got)
	}
	if got := toDesktop["messages"].([]any)[0].(map[string]any)["text"]; got != "local-note" {
		t.Fatalf("saved dialogue changed to %v", got)
	}
}
