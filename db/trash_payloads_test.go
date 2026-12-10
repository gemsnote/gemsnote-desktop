package db

import (
	"github.com/gemsnote/gemsnote/models"
	"testing"
)

func TestTrashPayloadEvictionPreservesDirtyWorkAndSharedImages(t *testing.T) {
	d, err := NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.InsertUser(&models.User{ID: "u", Username: "u"})
	d.InsertNotebook(&models.Notebook{ID: "b", NotebookID: "b", UserID: "u"})
	for _, n := range []*models.Note{{ID: "trash", NoteID: "trash", UserID: "u", NotebookID: "b", IsTrash: true, Content: "image-secret image-shared", Title: "Title"}, {ID: "dirty", NoteID: "dirty", UserID: "u", NotebookID: "b", IsTrash: true, IsDirty: true, Content: "pending body"}, {ID: "live", NoteID: "live", UserID: "u", NotebookID: "b", Content: "image-shared"}} {
		if err = d.InsertNote(n); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"image-secret", "image-shared"} {
		if err = d.InsertImage(&models.Image{ID: id, FileID: id, ServerFileID: id, UserID: "u", Path: "/cache/" + id}); err != nil {
			t.Fatal(err)
		}
	}
	if err = d.InsertAttach(&models.Attach{ID: "att", FileID: "att", UserID: "u", NoteID: "trash", Path: "/cache/att"}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.db.Exec(`INSERT INTO note_histories(note_id,content,updated_time)VALUES('trash','old body',0)`); err != nil {
		t.Fatal(err)
	}
	paths, err := d.EvictTrashPayloads("u")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 {
		t.Fatal("wrong cache paths", paths)
	}
	n, _ := d.GetNote("trash")
	if n.Content != "" || n.Title != "Title" || n.NotebookID != "b" {
		t.Fatal("trash title/membership lost or body retained", n)
	}
	dirty, _ := d.GetNote("dirty")
	if dirty.Content != "pending body" || !dirty.IsDirty {
		t.Fatal("pending work erased", dirty)
	}
	if img, _ := d.GetImage("image-shared"); img == nil {
		t.Fatal("live image removed")
	}
	if img, _ := d.GetImage("image-secret"); img != nil {
		t.Fatal("trash image cached")
	}
	var count int
	d.db.QueryRow(`SELECT count(*) FROM note_histories WHERE note_id='trash'`).Scan(&count)
	if count != 0 {
		t.Fatal("trash history cached")
	}
	if used, err := d.CachedPathReferenced("/cache/image-shared"); err != nil || !used {
		t.Fatal("shared cache path not protected", used, err)
	}
	if used, err := d.CachedPathReferenced("/cache/image-secret"); err != nil || used {
		t.Fatal("evicted cache path still referenced", used, err)
	}
	attachments, _ := d.GetAttachsByNote("trash")
	if len(attachments) != 0 {
		t.Fatal("trash attachments cached")
	}
}
