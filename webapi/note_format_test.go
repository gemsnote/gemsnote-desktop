package webapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gemsnote/gemsnote/utils"
)

func TestSavePreservesNoteFormat(t *testing.T) {
	for _, markdown := range []bool{true, false} {
		name := "rich_text"
		if markdown {
			name = "markdown"
		}
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t)
			_, notebookID := e.login(t)
			noteID := utils.ObjectId()
			save := func(payload map[string]any, wantFormat bool, wantContent string) {
				t.Helper()
				payload["noteId"] = noteID
				body, err := json.Marshal(payload)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, "/api2/save", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				e.handler.ServeHTTP(rec, req)
				var doc struct {
					Note struct {
						NoteID     string `json:"NoteId"`
						IsMarkdown bool
					}
					Content  string
					Writable bool
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || !doc.Writable || doc.Note.NoteID != noteID || doc.Note.IsMarkdown != wantFormat || doc.Content != wantContent {
					t.Fatalf("save response: %s (%v)", rec.Body, err)
				}
				note, err := e.db.GetNote(noteID)
				if err != nil || note == nil || note.IsMarkdown != wantFormat || note.Content != wantContent || !note.IsDirty {
					t.Fatalf("persisted format/body mismatch: %+v (%v)", note, err)
				}
			}
			// The shared UI reopens the new document before showing its editor.
			save(map[string]any{"isNew": true, "notebookId": notebookID, "title": "Untitled", "isMarkdown": markdown, "content": ""}, markdown, "")
			var opened struct {
				Writable bool
				Note     struct{ IsMarkdown bool }
			}
			e.postJSON(t, "/api2/document", url.Values{"noteId": {noteID}}, &opened)
			if !opened.Writable || opened.Note.IsMarkdown != markdown {
				t.Fatalf("new note must be editable in its original format: %+v", opened)
			}
			// Missing format preserves the persisted type, including title-only edits.
			save(map[string]any{"title": "edited", "content": "# edited"}, markdown, "# edited")
			save(map[string]any{"title": "renamed", "content": "# edited", "tags": "tag"}, markdown, "# edited")
			// Explicit booleans can still restore either historical format.
			save(map[string]any{"title": "rich", "content": "<p>rich</p>", "isMarkdown": false}, false, "<p>rich</p>")
			save(map[string]any{"title": "markdown", "content": "# markdown", "isMarkdown": true}, true, "# markdown")
		})
	}
}
