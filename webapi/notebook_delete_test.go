package webapi

import (
	"encoding/json"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
	"net/url"
	"testing"
)

func TestDeleteNotebookWithNotesRequiresExplicitOptIn(t *testing.T) {
	e := newTestEnv(t)
	user, book := e.login(t)
	id := utils.ObjectId()
	if err := e.db.InsertNote(&models.Note{ID: id, NoteID: id, UserID: user, NotebookID: book, Title: "Body", Content: "keep", ServerNoteID: id, IsDirty: true, Usn: 1}); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Ok  bool
		Msg string
	}
	e.postJSON(t, "/api2/notebook/deleteNotebook", url.Values{"notebookId": {book}}, &result)
	if result.Ok {
		t.Fatal("non-empty notebook deleted without opt-in")
	}
	note, _ := e.db.GetNote(id)
	if note.IsTrash {
		t.Fatal("note trashed without opt-in")
	}
	e.postJSON(t, "/api2/notebook/deleteNotebook", url.Values{"notebookId": {book}, "deleteNotes": {"true"}}, &result)
	if !result.Ok {
		t.Fatal(result.Msg)
	}
	note, _ = e.db.GetNote(id)
	if !note.IsTrash || !note.IsDirty || note.Content != "keep" || !e.db.NotebookDeleteNotes(book) {
		t.Fatalf("incorrect local deletion: %+v", note)
	}
}

func TestTrashRetainsNotebookTreeAndDoesNotSplitNotes(t *testing.T) {
	e := newTestEnv(t)
	u, root := e.login(t)
	child := utils.ObjectId()
	id := utils.ObjectId()
	if err := e.db.InsertNotebook(&models.Notebook{ID: child, NotebookID: child, UserID: u, ParentNotebookID: root, Title: "Child", ServerNotebookID: child}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.InsertNote(&models.Note{ID: id, NoteID: id, UserID: u, NotebookID: child, Title: "Keep", Content: "body", ServerNoteID: id}); err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	e.postJSON(t, "/api2/notebook/deleteNotebook", url.Values{"notebookId": {root}, "deleteNotes": {"true"}}, &result)
	if result["Ok"] != true {
		t.Fatal(result)
	}
	books, err := e.db.GetNotebooks(u)
	if err != nil || len(books) != 0 {
		t.Fatal("trashed notebooks visible as active", books, err)
	}
	trash, err := e.db.GetTrashNotebooks(u)
	if err != nil || len(trash) != 2 {
		t.Fatal("trash tree missing", trash, err)
	}
	n, _ := e.db.GetNote(id)
	if n.NotebookID != child || n.Content != "body" || !n.IsTrash || n.IsDirty {
		t.Fatal("note was detached, modified or queued for individual trash upload", n)
	}
	top, err := e.db.NoteListPage(u, "", "", "", "Title", true, false, 1, 20)
	if err != nil || len(top) != 0 {
		t.Fatal("notebook notes split into loose trash", top, err)
	}
	inside, err := e.db.NoteListPage(u, child, "", "", "Title", true, false, 1, 20)
	if err != nil || len(inside) != 1 {
		t.Fatal("notebook content missing", inside, err)
	}
	_, body := e.get(t, "/api2/bootstrap")
	var boot struct{ TrashNotebooks []models.Notebook }
	if err = json.Unmarshal(body, &boot); err != nil || len(boot.TrashNotebooks) != 1 || len(boot.TrashNotebooks[0].Subs) != 1 || boot.TrashNotebooks[0].Subs[0].NumberNotes != 1 {
		t.Fatalf("incorrect trash bootstrap %s", body)
	}
	if err = e.db.AcknowledgeNotebookTrash(u, root); err != nil {
		t.Fatal(err)
	}
	nb, _ := e.db.GetNotebook(child)
	if nb == nil || nb.ParentNotebookID != root || nb.LocalIsDelete || nb.IsDirty || !nb.IsTrash {
		t.Fatal("sync acknowledgement lost hierarchy", nb)
	}
}
