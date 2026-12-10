package sync

import (
	"encoding/json"
	"github.com/gemsnote/gemsnote/api"
	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrashSyncSkipsContentAndRestorationDownloadsOriginal(t *testing.T) {
	restored := false
	bodyCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/note/getSyncNotes":
			json.NewEncoder(w).Encode([]map[string]any{{"NoteId": "n", "NotebookId": "remote-book", "Title": "Archived title", "UserId": "u", "Usn": map[bool]int{false: 1, true: 2}[restored], "IsTrash": !restored, "Tags": []string{"private"}}})
		case "/api2/note/getNoteContents":
			bodyCalls++
			if !restored {
				t.Error("trash body requested")
			}
			json.NewEncoder(w).Encode([]map[string]any{{"NoteId": "n", "NotebookId": "remote-book", "Title": "Archived title", "UserId": "u", "Usn": 2, "Content": "original server body", "IsTrash": false}})
		default:
			t.Error("unexpected request", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	d, err := db.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.InsertUser(&models.User{ID: "u", Username: "u", Host: server.URL, IsActive: true})
	d.SetCurrentUser("u")
	d.InsertNotebook(&models.Notebook{ID: "b", NotebookID: "b", ServerNotebookID: "remote-book", UserID: "u", Title: "Book"})
	c := api.NewClient()
	c.SetHost(server.URL)
	s := NewSyncService(d, c)
	s.snapshotFiles = make(map[string]snapshotFile)
	if err = s.syncNotesMode(-1, models.NewSyncInfo(), true); err != nil {
		t.Fatal(err)
	}
	n, _ := d.GetNoteByServerID("n")
	if n == nil || n.Title != "Archived title" || n.Content != "" || !n.IsTrash || n.NotebookID != "b" || bodyCalls != 0 || len(s.snapshotFiles) != 0 {
		t.Fatal("trash payload cached or membership lost", n, bodyCalls)
	}
	restored = true
	if err = s.syncNotesMode(1, models.NewSyncInfo(), true); err != nil {
		t.Fatal(err)
	}
	n, _ = d.GetNoteByServerID("n")
	if n.IsTrash || n.Content != "original server body" || bodyCalls != 1 || n.NotebookID != "b" {
		t.Fatal("restored note did not get original body", n, bodyCalls)
	}
}
