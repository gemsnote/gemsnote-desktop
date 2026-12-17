package webapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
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
	toServer := mapAIConversationReferences(snapshot, "server-note", replace("local-note", "server-note"), replace("local-book", "server-book"))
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

	toDesktop, ok := mapAIConversationReferences(object, "another-local-note", replace("server-note", "another-local-note"), replace("server-book", "another-local-book")).(map[string]any)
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

func TestClientSessionsKeepLinkedAndGeneralHistorySeparate(t *testing.T) {
	e := newTestEnv(t)
	localID, serverID := utils.ObjectId(), utils.ObjectId()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := r.URL.Query().Get("noteId"); id != serverID && id != "unlinked" {
			t.Errorf("unexpected note preference %q", id)
		}
		json.NewEncoder(w).Encode(map[string]any{"Ok": true, "Sessions": []any{
			map[string]any{"noteId": serverID, "snapshot": map[string]any{"noteId": serverID}},
			map[string]any{"noteId": strings.Repeat(" ", 24), "snapshot": `{"noteId":"stale"}`},
		}})
	}))
	defer server.Close()
	owner, book := aiRemoteUser(t, e, server.URL)
	if err := e.db.InsertNote(&models.Note{ID: utils.ObjectId(), NoteID: localID, ServerNoteID: serverID, NotebookID: book, UserID: owner}); err != nil {
		t.Fatal(err)
	}
	e.get(t, "/api2/ai/client-sessions?noteId=unlinked")
	_, raw := e.get(t, "/api2/ai/client-sessions?noteId="+localID)
	var result struct{ Sessions []map[string]any }
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Sessions) != 2 {
		t.Fatalf("unexpected sessions: %s", raw)
	}
	for i, want := range []string{localID, ""} {
		item := result.Sessions[i]
		if item["noteId"] != want {
			t.Fatalf("loaded noteId = %q, want %q", item["noteId"], want)
		}
		body, _ := json.Marshal(item)
		saved, msg := e.handler.aiClientSessionBody(e.handler.activeUser(), body)
		var payload map[string]any
		if msg != "" || json.Unmarshal(saved, &payload) != nil {
			t.Fatalf("cannot save session: %s", msg)
		}
		if payload["noteId"] != []string{serverID, ""}[i] {
			t.Fatalf("saved noteId = %q", payload["noteId"])
		}
		for _, session := range []map[string]any{item, payload} {
			snapshot, _ := session["snapshot"].(map[string]any)
			if encoded, ok := session["snapshot"].(string); ok {
				if err := json.Unmarshal([]byte(encoded), &snapshot); err != nil {
					t.Fatal(err)
				}
			}
			if snapshot["noteId"] != session["noteId"] {
				t.Fatalf("inconsistent snapshot: %v", session)
			}
		}
	}
}

func TestNativeAIClientSessionSavePreservesLargeSnapshot(t *testing.T) {
	e := newTestEnv(t)
	localID, remoteID := utils.ObjectId(), utils.ObjectId()
	text := strings.Repeat("历史对话😀\n", 50000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api2/ai/client-sessions" || r.Header.Get("Authorization") == "" {
			t.Error("unexpected API2 save request")
		}
		var payload struct {
			NoteID   string
			Snapshot struct {
				Messages []struct{ Text string }
				State    struct{ ReadIDs []string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil ||
			payload.NoteID != remoteID || len(payload.Snapshot.State.ReadIDs) != 1 || payload.Snapshot.State.ReadIDs[0] != remoteID ||
			len(payload.Snapshot.Messages) != 1 || payload.Snapshot.Messages[0].Text != text {
			t.Error("native save changed the dialogue or lost the server note reference")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"Ok":true}`))
	}))
	defer server.Close()
	user, _ := aiRemoteUser(t, e, server.URL)
	bookID := utils.ObjectId()
	if err := e.db.InsertNotebook(&models.Notebook{ID: utils.ObjectId(), NotebookID: bookID, UserID: user}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.InsertNote(&models.Note{ID: utils.ObjectId(), NoteID: localID, ServerNoteID: remoteID, NotebookID: bookID, UserID: user}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"id": utils.ObjectId(), "noteId": localID, "title": "History",
		"snapshot": map[string]any{
			"messages": []map[string]string{{"role": "assistant", "text": text}},
			"state":    map[string]any{"readIDs": []string{localID}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan AIStreamEvent, 2)
	cancel, err := e.handler.NativeSaveAIClientSession(context.Background(), string(raw), func(event AIStreamEvent) { events <- event })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	for _, expected := range []string{"result", "transportEnd"} {
		select {
		case event := <-events:
			if event.Type != expected {
				t.Fatalf("expected %s, got %s %s", expected, event.Type, event.Data)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("native save did not complete")
		}
	}
}
