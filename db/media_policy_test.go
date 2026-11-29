package db

import (
	"github.com/gemsnote/gemsnote/models"
	"testing"
)

func TestMediaPolicySurvivesCacheCopyAndStaleResponses(t *testing.T) {
	d, err := NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err = d.InsertUser(&models.User{ID: "u", Username: "u"}); err != nil {
		t.Fatal(err)
	}
	if err = d.InsertNotebook(&models.Notebook{ID: "b", NotebookID: "b", UserID: "u"}); err != nil {
		t.Fatal(err)
	}
	n := &models.Note{ID: "n", NoteID: "n", UserID: "u", NotebookID: "b", Content: "body", BlockExternalMedia: true}
	if err = d.InsertNote(n); err != nil {
		t.Fatal(err)
	}
	n.BlockExternalMedia = false
	if err = d.InsertNote(n); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetNote("n")
	if err != nil || got == nil || !got.BlockExternalMedia {
		t.Fatal("cache downgraded policy", err)
	}
	for _, copy := range []func() (*models.Note, error){func() (*models.Note, error) { return d.CopyNote("n", "b") }, func() (*models.Note, error) { return d.CopyNoteForConflict("n") }} {
		created, err := copy()
		if err != nil || created == nil || !created.BlockExternalMedia {
			t.Fatal("copy lost media policy", err)
		}
	}
	remote := *got
	remote.BlockExternalMedia = false
	remote.Content = "new"
	remote.Usn++
	if err = d.ApplyRemoteNote(got, &remote); err != nil {
		t.Fatal(err)
	}
	got, err = d.GetNote("n")
	if err != nil || !got.BlockExternalMedia || got.Content != "new" {
		t.Fatal("remote update lost policy or body", err)
	}
}
