package webapi

import (
	"encoding/json"
	"net/http"
	"strconv"
)

func (h *Handler) setPrivate(w http.ResponseWriter, r *http.Request, kind string) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	private, err := strconv.ParseBool(h.form(r, "private"))
	if err != nil {
		h.fail(w, "invalidRequest")
		return
	}
	key := "noteId"
	remote := ""
	var usn int64
	if kind == "notebook" {
		key = "notebookId"
		if book := h.ownedNotebook(user.ID, h.form(r, key)); book != nil && !book.IsTrash {
			remote = book.ServerNotebookID
			usn = book.Usn
		}
	} else if note := h.ownedNote(user.ID, h.form(r, key)); note != nil && !note.IsTrash {
		remote = note.ServerNoteID
		usn = note.Usn
	}
	if remote == "" {
		h.fail(w, "notSynced")
		return
	}
	if h.Proxy == nil || !h.Proxy.ensureSession() {
		h.fail(w, "offline")
		return
	}
	data, _, status, err := h.Proxy.callJSON(http.MethodPost, "/api2/"+kind+"/private", map[string]any{key: remote, "private": private, "usn": usn})
	if err != nil {
		h.fail(w, "offline")
		return
	}
	ok, msg, parsed := parseRe(data)
	if status < 200 || status >= 300 || !parsed || !ok {
		if msg == "" {
			msg = "privateUpdateFailed"
		}
		h.fail(w, msg)
		return
	}
	if err := h.DB.SetPrivacy(user.ID, kind, remote, private); err != nil {
		h.fail(w, err.Error())
		return
	}
	var response struct{ Usn int64 }
	if json.Unmarshal(data, &response) == nil && response.Usn > 0 {
		if err := h.DB.UpdatePrivacyUSN(user.ID, kind, h.form(r, key), response.Usn); err != nil {
			h.fail(w, err.Error())
			return
		}
	}
	h.writeJSON(w, map[string]any{"Ok": true})
}

func (h *Handler) privateNote(userID, notebookID string, direct bool) bool {
	if direct {
		return true
	}
	seen := map[string]bool{}
	for notebookID != "" {
		if seen[notebookID] {
			return true
		}
		seen[notebookID] = true
		book, err := h.DB.GetNotebook(notebookID)
		if err != nil || book == nil || book.UserID != userID || book.LocalIsDelete {
			return true
		}
		if h.DB.Privacy(userID, "notebook", book.ServerNotebookID) {
			return true
		}
		notebookID = book.ParentNotebookID
	}
	return false
}
