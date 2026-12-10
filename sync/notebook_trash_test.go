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

func TestNewNotebookTrashUploadsContentBeforeArchiving(t *testing.T) {
	added, notes, trashed := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/client/notebook/add":
			added++
			json.NewEncoder(w).Encode(map[string]any{"NotebookId": "remote-book", "Usn": 1, "Title": "Draft"})
		case "/api2/note/addNote":
			notes++
			r.ParseForm()
			if r.Form.Get("NotebookId") != "remote-book" {
				t.Error("local notebook identity leaked", r.Form)
			}
			json.NewEncoder(w).Encode(map[string]any{"NoteId": "remote-note", "NotebookId": "remote-book", "Usn": 2})
		case "/api2/client/notebook/delete":
			trashed++
			if notes != 1 {
				t.Error("notebook archived before its new content was uploaded")
			}
			w.Write([]byte(`{"Ok":true}`))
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
	if err = d.InsertUser(&models.User{ID: "u", Username: "u", Host: server.URL, Token: "fixture", IsActive: true}); err != nil {
		t.Fatal(err)
	}
	d.SetCurrentUser("u")
	d.InsertNotebook(&models.Notebook{ID: "b", NotebookID: "b", UserID: "u", Title: "Draft", IsDirty: true, LocalIsNew: true})
	d.InsertNote(&models.Note{ID: "n", NoteID: "n", UserID: "u", NotebookID: "b", Title: "Draft note", Content: "keep body", ContentPresent: true, IsDirty: true, LocalIsNew: true})
	if err = d.DeleteNotebookWithNotes("u", "b", true); err != nil {
		t.Fatal(err)
	}
	c := api.NewClient()
	c.SetHost(server.URL)
	c.SetToken("fixture")
	s := NewSyncService(d, c)
	if err = s.sendChanges(models.NewSyncInfo()); err != nil {
		t.Fatal(err)
	}
	if added != 1 || notes != 1 || trashed != 1 {
		t.Fatal("incomplete grouped trash upload", added, notes, trashed)
	}
	b, _ := d.GetNotebook("b")
	n, _ := d.GetNote("n")
	if b == nil || !b.IsTrash || b.LocalIsDelete || b.IsDirty || n == nil || n.Content != "keep body" || n.NotebookID != "b" {
		t.Fatalf("cache lost content or identity book=%+v note=%+v", b, n)
	}
	// Pulling the archive and its later restoration must retain the local parent IDs.
	if err = s.processNotebookSync(&models.Notebook{NotebookID: "remote-book", Title: "Draft", IsTrash: true, Usn: 3}, models.NewSyncInfo()); err != nil {
		t.Fatal(err)
	}
	b, _ = d.GetNotebook("b")
	if !b.IsTrash {
		t.Fatal("remote trash state not persisted")
	}
	if err = s.processNotebookSync(&models.Notebook{NotebookID: "remote-book", Title: "Draft", IsTrash: false, Usn: 4}, models.NewSyncInfo()); err != nil {
		t.Fatal(err)
	}
	b, _ = d.GetNotebook("b")
	if b.IsTrash {
		t.Fatal("remote restoration not persisted")
	}
}
