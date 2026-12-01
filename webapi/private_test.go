package webapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
)

func TestClientAgentProxyRouteRequiresPost(t *testing.T) {
	if !allowedAIPath(http.MethodPost, "/api2/ai/proxy") {
		t.Fatal("private note client agent needs the model proxy")
	}
	if allowedAIPath(http.MethodGet, "/api2/ai/proxy") {
		t.Fatal("model proxy must reject GET")
	}
}

func TestPrivacyBridgeJSONAndRemoteIDs(t *testing.T) {
	for _, kind := range []string{"note", "notebook"} {
		t.Run(kind, func(t *testing.T) {
			e := newTestEnv(t)
			userID, bookID := e.login(t)
			localID, remoteID := utils.ObjectId(), utils.ObjectId()
			if kind == "notebook" {
				book, _ := e.db.GetNotebook(bookID)
				localID = bookID
				book.ServerNotebookID, book.Usn = remoteID, 7
				if err := e.db.InsertNotebook(book); err != nil {
					t.Fatal(err)
				}
			} else if err := e.db.InsertNote(&models.Note{ID: localID, NoteID: localID, ServerNoteID: remoteID, UserID: userID, NotebookID: bookID, Title: "Private", Usn: 7}); err != nil {
				t.Fatal(err)
			}
			e.db.SetConfig("host", "https://example.test")
			proxy := NewServerProxy(e.db, e.handler.Files)
			proxy.sessionOk = true
			proxy.token = "captured-token"
			e.handler.Proxy = proxy
			calls := 0
			proxy.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != "/api2/"+kind+"/private" || r.Header.Get("Content-Type") != "application/json" {
					t.Fatal("wrong request transport")
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if payload[kind+"Id"] != remoteID || payload["private"] != true || payload["usn"] != float64(7) {
					t.Fatalf("wrong privacy request: %+v", payload)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"Ok":true,"Usn":8}`))}, nil
			})}
			payload, _ := json.Marshal(map[string]any{kind + "Id": localID, "private": true, "usn": 7})
			req := httptest.NewRequest(http.MethodPost, "/api2/"+kind+"/private", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			e.handler.ServeHTTP(recorder, req)
			if !strings.Contains(recorder.Body.String(), `"Ok":true`) || calls != 1 {
				t.Fatalf("privacy failed: %s", recorder.Body.String())
			}
			if !e.db.Privacy(userID, kind, remoteID) {
				t.Fatal("private flag not cached")
			}
			if kind == "note" {
				n, _ := e.db.GetNote(localID)
				if n.Usn != 8 {
					t.Fatal("note USN not refreshed")
				}
			} else {
				b, _ := e.db.GetNotebook(localID)
				if b.Usn != 8 {
					t.Fatal("notebook USN not refreshed")
				}
			}
		})
	}
}
