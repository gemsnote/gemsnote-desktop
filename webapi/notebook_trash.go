package webapi

import (
	"encoding/json"
	"github.com/gemsnote/gemsnote/models"
	"net/http"
)

func (h *Handler) trashNotebooks(user string) []*models.Notebook {
	books, _ := h.DB.GetTrashNotebooks(user)
	return h.DB.MapNotebooks(books)
}

// Restoration/purge is server-authoritative; first upload pending local changes.
func (h *Handler) notebookTrashAction(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	book, _ := h.DB.GetNotebook(h.form(r, "notebookId"))
	if book == nil || book.UserID != user.ID || !book.IsTrash {
		h.fail(w, "notExists")
		return
	}
	if h.Proxy == nil || !h.Proxy.ensureSession() {
		h.fail(w, "offline")
		return
	}
	if h.OnSync != nil {
		if _, err := h.OnSync(); err != nil {
			h.fail(w, err.Error())
			return
		}
	}
	if current := h.activeUser(); current == nil || current.ID != user.ID || current.Host != user.Host {
		h.fail(w, "NOTLOGIN")
		return
	}
	book, _ = h.DB.GetNotebook(book.NotebookID)
	if book == nil || book.ServerNotebookID == "" {
		h.fail(w, "notebookNotSynced")
		return
	}
	data, _, status, err := h.Proxy.callJSON(http.MethodPost, r.URL.Path, map[string]any{"notebookId": book.ServerNotebookID})
	if err != nil {
		h.fail(w, "offline")
		return
	}
	if status >= 200 && status < 300 && jsonOK(data) && h.OnSync != nil {
		if _, err = h.OnSync(); err != nil {
			h.fail(w, err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}

func jsonOK(data []byte) bool {
	var r struct{ Ok bool }
	return json.Unmarshal(data, &r) == nil && r.Ok
}

func (h *Handler) emptyTrash(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	var p struct {
		Confirmed bool `json:"confirmed"`
	}
	if json.NewDecoder(r.Body).Decode(&p) != nil || !p.Confirmed {
		h.fail(w, "invalidRequest")
		return
	}
	if h.Proxy == nil || !h.Proxy.ensureSession() {
		h.fail(w, "offline")
		return
	}
	if h.OnSync == nil {
		h.fail(w, "unsupported")
		return
	}
	if _, err := h.OnSync(); err != nil {
		h.fail(w, err.Error())
		return
	}
	if current := h.activeUser(); current == nil || current.ID != user.ID || current.Host != user.Host {
		h.fail(w, "NOTLOGIN")
		return
	}
	data, _, status, err := h.Proxy.callJSON(http.MethodPost, r.URL.Path, map[string]any{"confirmed": true})
	if err != nil {
		h.fail(w, "offline")
		return
	}
	if status >= 200 && status < 300 && jsonOK(data) {
		if _, err = h.OnSync(); err != nil {
			h.fail(w, err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}

func (h *Handler) restoreTrashNote(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	note := h.ownedNote(user.ID, h.form(r, "noteId"))
	if note == nil || !note.IsTrash {
		h.fail(w, "notExists")
		return
	}
	if h.Proxy == nil || !h.Proxy.ensureSession() || h.OnSync == nil {
		h.fail(w, "offline")
		return
	}
	if _, err := h.OnSync(); err != nil {
		h.fail(w, err.Error())
		return
	}
	if current := h.activeUser(); current == nil || current.ID != user.ID || current.Host != user.Host {
		h.fail(w, "NOTLOGIN")
		return
	}
	note, _ = h.DB.GetNote(note.NoteID)
	if note == nil || note.ServerNoteID == "" {
		h.fail(w, "notExists")
		return
	}
	payload := map[string]any{"noteId": note.ServerNoteID}
	target := h.form(r, "notebookId")
	if target == "" {
		target = note.NotebookID
	}
	book := h.ownedNotebook(user.ID, target)
	if book == nil || book.ServerNotebookID == "" {
		h.fail(w, "invalidNotebook")
		return
	}
	payload["notebookId"] = book.ServerNotebookID
	data, _, status, err := h.Proxy.callJSON(http.MethodPost, "/api2/trash/restoreNote", payload)
	if err != nil {
		h.fail(w, "offline")
		return
	}
	if status >= 200 && status < 300 && jsonOK(data) {
		if _, err = h.OnSync(); err != nil {
			h.fail(w, err.Error())
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}
