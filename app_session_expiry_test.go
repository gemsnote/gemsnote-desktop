package main

import (
	"encoding/json"
	"github.com/gemsnote/gemsnote/api"
	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/webapi"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestExpiredSyncSessionReturnsToLoginAndKeepsPendingCache(t *testing.T) {
	for _, mode := range []string{"incremental", "full", "reset", "full-info"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(401)
				w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
			}))
			defer server.Close()
			database, err := db.NewInMemory()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			const uid = "507f1f77bcf86cd799439011"
			if err = database.InsertUser(&models.User{ID: uid, Host: server.URL, Token: "expired", IsActive: true}); err != nil {
				t.Fatal(err)
			}
			database.SetCurrentUser(uid)
			if err = database.InsertNotebook(&models.Notebook{ID: "b", NotebookID: "b", UserID: uid, ServerNotebookID: "remote-b"}); err != nil {
				t.Fatal(err)
			}
			if err = database.InsertNote(&models.Note{ID: "n", NoteID: "n", UserID: uid, NotebookID: "b", ServerNoteID: "remote-n", Content: "unsynced draft", IsDirty: true, Usn: 2}); err != nil {
				t.Fatal(err)
			}
			app := NewApp(database)
			defer app.stopSessionSync()
			app.sync.BackgroundProfileRefresh = nil
			app.SetSessionLive(true)
			var result map[string]interface{}
			switch mode {
			case "incremental":
				result = app.IncrSync()
			case "full":
				result = app.FullSyncForce()
			case "reset":
				result = app.ResetSync()
			case "full-info":
				result = app.FullSync()
			}
			if result["Ok"] != false || result["Msg"] != "NOTLOGIN" {
				t.Fatal(result)
			}
			if calls.Load() != 1 {
				t.Fatalf("sync continued after NOTLOGIN: %d requests", calls.Load())
			}
			if active, _ := database.GetActiveUser(); active != nil {
				t.Fatal("expired user is still logged in")
			}
			if user, _ := database.GetUser(uid); user.Token != "" {
				t.Fatal("expired token persisted")
			}
			if app.CanAutoSync() || database.GetCurrentUserID() != "" {
				t.Fatal("expired session can still sync")
			}
			note, _ := database.GetNote("n")
			if note == nil || note.Content != "unsynced draft" || !note.IsDirty {
				t.Fatal("local changes lost")
			}
			before := calls.Load()
			app.IncrSync()
			if calls.Load() != before {
				t.Fatal("background sync continued after expiry")
			}
			// Bootstrap is authoritative after app restart and tells the SPA to
			// display /login, including auto-sync without an owning HTTP request.
			h := &webapi.Handler{DB: database, Files: app.files}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest("GET", "/api2/bootstrap", nil))
			if !containsNullUser(rr.Body.String()) {
				t.Fatalf("bootstrap retained login: %s", rr.Body.String())
			}
		})
	}
}

func containsNullUser(body string) bool {
	var result struct{ User *models.User }
	return json.Unmarshal([]byte(body), &result) == nil && result.User == nil
}

func TestLateUnauthorizedResponseDoesNotLogOutRenewedSession(t *testing.T) {
	database, err := db.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	const uid = "507f1f77bcf86cd799439011"
	database.InsertUser(&models.User{ID: uid, Host: "https://example.test", Token: "old", IsActive: true})
	app := NewApp(database)
	defer app.stopSessionSync()
	app.SetSessionLive(true)
	op, err := app.beginSyncOperation("full")
	if err != nil {
		t.Fatal(err)
	}
	database.UpdateUserToken(uid, "renewed")
	if !app.endSyncOperation(op, api.ErrNotLoggedIn) {
		t.Fatal("stale authentication failure must be reported as cancellation")
	}
	active, _ := database.GetActiveUser()
	if active == nil || active.Token != "renewed" || !app.CanAutoSync() {
		t.Fatal("renewed session was expired by a stale failure")
	}
}
