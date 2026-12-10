package webapi

import (
	"encoding/json"
	"net/http"
)

// Source IDs and copy target IDs are remote identities. Only an owned parent
// selected from the local tree needs translation at this boundary.
func (h *Handler) notebookSharing(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if h.Proxy == nil || !h.Proxy.ensureSession() {
		h.fail(w, "offline")
		return
	}
	payload := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		h.fail(w, "invalidJSON")
		return
	}
	path := r.URL.Path
	key := "notebookId"
	if path == "/api2/notebook/copyShared" {
		key = "parentNotebookId"
	}
	if id, _ := payload[key].(string); id != "" {
		book := h.ownedNotebook(user.ID, id)
		if book == nil {
			h.fail(w, "invalidNotebook")
			return
		}
		if book.ServerNotebookID == "" || book.LocalIsNew {
			h.fail(w, "notebookNotSynced")
			return
		}
		payload[key] = book.ServerNotebookID
	}
	data, _, status, err := h.Proxy.callJSON(http.MethodPost, path, payload)
	if err != nil {
		h.fail(w, "offline")
		return
	}
	var result map[string]any
	if json.Unmarshal(data, &result) != nil {
		h.fail(w, "invalidResponse")
		return
	}
	if status >= 200 && status < 300 && result["Ok"] == true {
		if path == "/api2/notebook/copyShared" && result["Complete"] != false && h.OnSync != nil {
			if _, err := h.OnSync(); err != nil {
				h.fail(w, err.Error())
				return
			}
		}
		if path == "/api2/notebook/share" || path == "/api2/notebook/unshare" || path == "/api2/notebook/copyShared" && result["Complete"] != false {
			h.Proxy.fetchBootstrapSession()
		}
		if id, ok := result["NotebookId"].(string); ok {
			if book, _ := h.DB.GetNotebookByServerID(id); book != nil && book.UserID == user.ID {
				result["NotebookId"] = book.NotebookID
			}
		}
	}
	h.writeJSON(w, result)
}
