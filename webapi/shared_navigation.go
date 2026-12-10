package webapi

import (
	"encoding/json"
	"net/http"

	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
)

type sharingRecipient struct {
	UserId        string
	Username      string
	NoteIds       []string
	DirectNoteIds []string
	NotebookIds   []string
}
type sharingNavigation struct {
	Owners       []sharingRecipient
	Suggestions  []sharingRecipient
	Recipients   []sharingRecipient
	Placements   map[string]string
	PlacedShares []map[string]any
}

// Stored IDs are remote IDs. Translate only at the local bridge boundary and
// include received notes only if present in the published permission cache.
func (h *Handler) cachedSharing(user *models.User) sharingNavigation {
	result := sharingNavigation{Owners: []sharingRecipient{}, Suggestions: []sharingRecipient{}, Recipients: []sharingRecipient{}, Placements: map[string]string{}, PlacedShares: []map[string]any{}}
	accountID := db.SharedAccountID(user.Host, user.ID)
	raw, _ := h.DB.GetConfig("sharing:" + accountID)
	var cached sharingNavigation
	if json.Unmarshal([]byte(raw), &cached) != nil {
		return result
	}
	if cached.Owners != nil {
		result.Owners = cached.Owners
	}
	if cached.Suggestions != nil {
		result.Suggestions = cached.Suggestions
	}
	for _, recipient := range cached.Recipients {
		ids := []string{}
		for _, serverID := range recipient.NoteIds {
			note, _ := h.DB.GetNoteByServerID(serverID)
			if note != nil && note.UserID == user.ID && !note.LocalIsDelete && !note.IsTrash {
				ids = append(ids, note.NoteID)
			}
		}
		recipient.NoteIds = ids
		if recipient.DirectNoteIds != nil {
			direct := []string{}
			for _, id := range recipient.DirectNoteIds {
				if note, _ := h.DB.GetNoteByServerID(id); note != nil && note.UserID == user.ID && !note.LocalIsDelete && !note.IsTrash {
					direct = append(direct, note.NoteID)
				}
			}
			recipient.DirectNoteIds = direct
		}
		books := []string{}
		for _, id := range recipient.NotebookIds {
			if book, _ := h.DB.GetNotebookByServerID(id); book != nil && book.UserID == user.ID && !book.LocalIsDelete && !book.IsTrash {
				books = append(books, book.NotebookID)
			}
		}
		recipient.NotebookIds = books
		if len(ids) > 0 || len(books) > 0 {
			result.Recipients = append(result.Recipients, recipient)
		}
	}
	return result
}

func (h *Handler) moveSharedNote(w http.ResponseWriter, r *http.Request) {
	if h.requireUser(w) != nil {
		h.fail(w, "sharedCopyOnly")
	}
}
