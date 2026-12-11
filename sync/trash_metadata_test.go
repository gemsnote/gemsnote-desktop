package sync

import (
	"encoding/json"
	"fmt"
	"github.com/gemsnote/gemsnote/api"
	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestTrashPagesUse500MetadataAndLiveBodiesStayAt20(t *testing.T) {
	d, err := db.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.InsertUser(&models.User{ID: "u", IsActive: true})
	d.SetCurrentUser("u")
	d.InsertNotebook(&models.Notebook{ID: "b", NotebookID: "b", ServerNotebookID: "remote-book", UserID: "u"})
	cursors, bodySizes := []int{}, []int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/note/getSyncNotes":
			if r.URL.Query().Get("maxEntry") != "500" {
				t.Error("metadata must use 500 records")
			}
			after, _ := strconv.Atoi(r.URL.Query().Get("afterUsn"))
			cursors = append(cursors, after)
			page := []map[string]any{}
			for i := max(after+1, 1); i <= 1041 && i < max(after+1, 1)+500; i++ {
				page = append(page, map[string]any{"NoteId": strconv.Itoa(i), "UserId": "u", "NotebookId": "remote-book", "Title": "Note", "IsTrash": i <= 1000, "Usn": i})
			}
			json.NewEncoder(w).Encode(page)
		case "/api2/note/getNoteContents":
			var p struct {
				IDs []string `json:"noteIds"`
			}
			json.NewDecoder(r.Body).Decode(&p)
			bodySizes = append(bodySizes, len(p.IDs))
			bodies := []map[string]any{}
			for _, id := range p.IDs {
				i, _ := strconv.Atoi(id)
				if i <= 1000 {
					t.Error("trash body requested")
				}
				bodies = append(bodies, map[string]any{"NoteId": id, "UserId": "u", "NotebookId": "remote-book", "Content": "body", "Usn": i})
			}
			json.NewEncoder(w).Encode(bodies)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := api.NewClient()
	c.SetHost(server.URL)
	s := NewSyncService(d, c)
	s.snapshotFiles = make(map[string]snapshotFile)
	if err = s.syncNotesMode(-1, models.NewSyncInfo(), true); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(cursors) != "[-1 500 1000]" || fmt.Sprint(bodySizes) != "[20 20 1]" {
		t.Fatal("wrong batches", cursors, bodySizes)
	}
	for i := 1; i <= 1041; i++ {
		n, err := d.GetNoteByServerID(strconv.Itoa(i))
		if err != nil || n == nil || n.IsTrash != (i <= 1000) || (i <= 1000 && n.Content != "") || (i > 1000 && n.Content != "body") {
			t.Fatalf("note %d was lost or has wrong payload: %+v %v", i, n, err)
		}
	}
	u, _ := d.GetActiveUser()
	if u.NoteUsn != 1041 {
		t.Fatal("wrong note cursor", u.NoteUsn)
	}
}
