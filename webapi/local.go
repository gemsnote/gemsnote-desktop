package webapi

import (
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
)

var (
	legacyImageRe  = regexp.MustCompile(`leanote://file/getImage\?fileId=([a-zA-Z0-9]{24})`)
	legacyAttachRe = regexp.MustCompile(`leanote://file/getAttach\?fileId=([a-zA-Z0-9]{24})`)
	htmlTagRe      = regexp.MustCompile(`<[^>]*>`)
	mdMarkerRe     = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)|[#>*_\x60~]+`)
	spaceRe        = regexp.MustCompile(`\s+`)
)

func normalizeContent(s string) string {
	s = legacyImageRe.ReplaceAllString(s, "/api2/file/getImage?fileId=$1")
	return legacyAttachRe.ReplaceAllString(s, "/api2/file/getAttach?fileId=$1")
}

func excerpt(content string, limit int) string {
	text := mdMarkerRe.ReplaceAllString(content, " ")
	text = htmlTagRe.ReplaceAllString(text, " ")
	text = spaceRe.ReplaceAllString(strings.TrimSpace(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

func splitTags(s string) []string {
	var tags []string
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func timeOrNow(t *time.Time) *time.Time {
	if t == nil {
		now := time.Now()
		return &now
	}
	return t
}

func formList(r *http.Request, key string) []string {
	var values []string
	for formKey, vals := range r.Form {
		if formKey == key || (strings.HasPrefix(formKey, key+"[") && strings.HasSuffix(formKey, "]")) {
			values = append(values, vals...)
		}
	}
	sort.Strings(values)
	return values
}

func sanitizeFilename(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r < 32 {
			return '_'
		}
		return r
	}, s)
}

func (h *Handler) activeUser() *models.User {
	user, err := h.DB.GetActiveUser()
	if err != nil {
		return nil
	}
	return user
}

func (h *Handler) requireUser(w http.ResponseWriter) *models.User {
	user := h.activeUser()
	if user == nil {
		h.writeJSON(w, map[string]any{"Ok": false, "Msg": "NOTLOGIN"})
	}
	return user
}

func (h *Handler) ownedNote(userID, noteID string) *models.Note {
	note, err := h.DB.GetNote(noteID)
	if err != nil || note == nil || note.UserID != userID || note.LocalIsDelete {
		return nil
	}
	return note
}

func (h *Handler) ownedNotebook(userID, notebookID string) *models.Notebook {
	nb, err := h.DB.GetNotebook(notebookID)
	if err != nil || nb == nil || nb.UserID != userID || nb.LocalIsDelete || nb.IsTrash {
		return nil
	}
	return nb
}

func (h *Handler) ownedAttach(userID, attachID string) *models.Attach {
	attach, err := h.DB.GetAttach(attachID)
	if err != nil || attach == nil || attach.UserID != userID {
		return nil
	}
	return attach
}

func (h *Handler) sharedCacheState(user *models.User) string {
	if user.Host == "" {
		return ""
	}
	return h.DB.SharedCapabilityState(db.SharedAccountID(user.Host, user.ID))
}

func (h *Handler) userLogo(userID string) string {
	logo, _ := h.DB.GetConfig("logo:" + userID)
	return logo
}

func (h *Handler) bootstrap(w http.ResponseWriter) {
	user := h.activeUser()
	if user == nil {
		// Authentication state is local and must be available immediately at
		// startup. Do not block the login page on an unreachable previous server;
		// desktop registration is disabled and login does not use this bootstrap's
		// remote captcha flags.
		host, _ := h.DB.GetConfig("host")
		h.writeJSON(w, map[string]any{"Ok": true, "User": nil, "OpenRegister": false, "NeedCaptcha": false, "Desktop": true, "Host": host})
		return
	}

	notebooks, err := h.DB.GetNotebooks(user.ID)
	if err != nil {
		notebooks = nil
	}
	for _, book := range notebooks {
		book.IsPrivate = h.DB.Privacy(user.ID, "notebook", book.ServerNotebookID)
	}
	tags, err := h.DB.GetUsedTags(user.ID)
	if err != nil {
		tags = nil
	}
	if tags == nil {
		tags = []*models.Tag{}
	}
	totalNotes, err := h.DB.CountAllNotes(user.ID)
	if err != nil {
		totalNotes = 0
	}
	totalStarred, err := h.DB.CountStarredNotes(user.ID)
	if err != nil {
		totalStarred = 0
	}
	pendingChanges, err := h.DB.HasPendingChanges(user.ID)
	if err != nil {
		pendingChanges = false
	}

	shared := map[string]any{}
	isAdmin := false
	if user.Token != "" && !user.IsLocal {
		accountID := db.SharedAccountID(user.Host, user.ID)
		if cached, cacheErr := h.DB.SharedNotebooks(accountID); cacheErr == nil {
			shared = cached
		}
	}
	if h.Proxy != nil {
		isAdmin = h.Proxy.CachedIsAdmin(user)
	}

	h.writeJSON(w, map[string]any{
		"Ok":        true,
		"Desktop":   true,
		"Host":      user.Host,
		"User":      map[string]any{"UserId": user.ID, "Username": user.Username, "Email": user.Email, "Logo": h.userLogo(user.ID)},
		"IsAdmin":   isAdmin,
		"Notebooks": h.DB.MapNotebooks(notebooks), "TrashNotebooks": h.trashNotebooks(user.ID),
		"SharedNotebooks": shared,
		"Sharing":         h.cachedSharing(user),
		"Tags":            tags,
		"TotalNotes":      totalNotes,
		"TotalStarred":    totalStarred,
		"PendingChanges":  pendingChanges,
		"Version":         h.Version,
		"SharedCache":     h.sharedCacheState(user),
		"MCP":             map[string]any{"ProbeSupported": !user.IsLocal && user.Host != "" && user.Token != ""},
		"AI":              map[string]any{"Configured": false, "Available": false, "ProbeSupported": !user.IsLocal && user.Host != "" && user.Token != ""},
	})
}

func (h *Handler) noteListItem(n *models.Note) map[string]any {
	return map[string]any{
		"IsPrivate":       h.DB.Privacy(n.UserID, "note", n.ServerNoteID),
		"NoteId":          n.NoteID,
		"UserId":          n.UserID,
		"NotebookId":      n.NotebookID,
		"Title":           n.Title,
		"Desc":            n.Desc,
		"IsStar":          n.IsStar,
		"IsMarkdown":      n.IsMarkdown,
		"IsDirty":         n.IsDirty,
		"CreatedTime":     timeOrNow(n.CreatedTime),
		"UpdatedTime":     timeOrNow(n.UpdatedTime),
		"LocalEditedTime": n.LocalEditedTime,
	}
}

func (h *Handler) star(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	noteID := h.form(r, "noteId")
	note, err := h.DB.GetNote(noteID)
	if err != nil || note == nil || note.UserID != user.ID || note.IsTrash || note.IsDeleted || note.LocalIsDelete {
		h.fail(w, "noAuth")
		return
	}
	starred := h.form(r, "starred") == "true"
	if err := h.DB.SetStar(noteID, starred); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.writeJSON(w, map[string]any{"Ok": true, "IsStar": starred})
}

func (h *Handler) documentNote(n *models.Note) map[string]any {
	tags := n.Tags
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"IsPrivate":       h.DB.Privacy(n.UserID, "note", n.ServerNoteID),
		"NoteId":          n.NoteID,
		"NotebookId":      n.NotebookID,
		"UserId":          n.UserID,
		"Title":           n.Title,
		"Tags":            tags,
		"Usn":             n.Usn,
		"IsMarkdown":      n.IsMarkdown,
		"IsTrash":         n.IsTrash,
		"CreatedTime":     timeOrNow(n.CreatedTime),
		"UpdatedTime":     timeOrNow(n.UpdatedTime),
		"LocalEditedTime": n.LocalEditedTime,
	}
}

func (h *Handler) respondDocument(w http.ResponseWriter, noteID, userID string) {
	note := h.ownedNote(userID, noteID)
	if note == nil {
		h.fail(w, "notExists")
		return
	}
	if note.LocalIsNew {
		if created := h.DB.ImportedNoteCreatedTime(noteID); created != nil {
			note.CreatedTime = created
		}
		if updated := h.DB.ImportedNoteTime(noteID); updated != nil {
			note.UpdatedTime = updated
		}
	}
	h.writeJSON(w, map[string]any{
		"Note":               h.documentNote(note),
		"AIPrivate":          h.privateNote(userID, note.NotebookID, h.DB.Privacy(userID, "note", note.ServerNoteID)),
		"Content":            normalizeContent(note.Content),
		"Writable":           note.UserID == userID,
		"BlockExternalMedia": note.BlockExternalMedia,
	})
}

func (h *Handler) document(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	noteID := h.form(r, "noteId")
	accountID := db.SharedAccountID(user.Host, user.ID)
	if shared, err := h.DB.GetSharedNote(accountID, noteID); err == nil && shared != nil {
		if shared.CacheState == "pending" || shared.Content == "" && shared.CachedContentVersion == "" {
			h.fail(w, "sharedNotCached")
			return
		}
		h.writeJSON(w, map[string]any{"Note": map[string]any{"NoteId": shared.NoteID, "NotebookId": shared.NotebookID, "UserId": shared.OwnerUserID, "OwnerUserId": shared.OwnerUserID, "Title": shared.Title, "Tags": shared.Tags, "Usn": 0, "IsMarkdown": shared.IsMarkdown, "IsTrash": false, "IsShared": true, "Perm": shared.Perm, "CachedAt": shared.CachedAt, "CacheState": shared.CacheState, "CreatedTime": timeOrNow(shared.CreatedTime), "UpdatedTime": timeOrNow(shared.UpdatedTime)}, "Content": normalizeContent(shared.Content), "Writable": false, "BlockExternalMedia": shared.BlockExternalMedia})
		return
	}
	h.respondDocument(w, noteID, user.ID)
}

func (h *Handler) sharedNotes(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if user.Token == "" {
		h.writeJSON(w, []any{})
		return
	}
	accountID := db.SharedAccountID(user.Host, user.ID)
	list, err := h.DB.ListSharedNotes(accountID, h.form(r, "userId"), h.form(r, "notebookId"), h.form(r, "key"))
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	sortField := h.form(r, "sortField")
	ascending := h.form(r, "isAsc") == "true" || h.form(r, "isAsc") == "" && sortField == "Title"
	sort.SliceStable(list, func(i, j int) bool {
		cmp := 0
		switch sortField {
		case "Title":
			cmp = strings.Compare(strings.ToLower(list[i].Title), strings.ToLower(list[j].Title))
		case "CreatedTime":
			cmp = compareNoteTime(list[i].CreatedTime, list[j].CreatedTime)
		default:
			cmp = compareNoteTime(list[i].UpdatedTime, list[j].UpdatedTime)
		}
		if cmp == 0 {
			return list[i].NoteID < list[j].NoteID
		}
		if ascending {
			return cmp < 0
		}
		return cmp > 0
	})
	page, _ := strconv.Atoi(h.form(r, "page"))
	if page < 1 {
		page = 1
	}
	size := h.notePageSize(r)
	start := (page - 1) * size
	if start > len(list) {
		start = len(list)
	}
	end := start + size
	if end > len(list) {
		end = len(list)
	}
	items := make([]map[string]any, 0, end-start)
	for _, n := range list[start:end] {
		items = append(items, map[string]any{"NoteId": n.NoteID, "NotebookId": n.NotebookID, "UserId": n.OwnerUserID, "Title": n.Title, "Desc": n.Desc, "Perm": n.Perm, "IsMarkdown": n.IsMarkdown, "IsShared": true, "CacheState": n.CacheState, "CreatedTime": timeOrNow(n.CreatedTime), "UpdatedTime": timeOrNow(n.UpdatedTime)})
	}
	h.writeJSON(w, items)
}

func (h *Handler) rejectSharedWrite(w http.ResponseWriter, r *http.Request, path string) bool {
	if r.Method == http.MethodGet {
		return false
	}
	write := map[string]bool{"/api2/save": true, "/api2/restore": true, "/api2/note/deleteNote": true, "/api2/note/deleteTrash": true, "/api2/note/moveNote": true, "/api2/note/copyNote": true, "/api2/attachments/upload": true, "/api2/attachments/delete": true, "/api2/file/pasteImage": true}
	if !write[path] {
		return false
	}
	user := h.activeUser()
	if user == nil {
		return false
	}
	accountID := db.SharedAccountID(user.Host, user.ID)
	noteID := h.form(r, "noteId")
	if noteID != "" && h.DB.IsSharedNote(accountID, noteID) {
		h.fail(w, "sharedReadOnly")
		return true
	}
	for _, id := range formList(r, "noteIds") {
		if h.DB.IsSharedNote(accountID, id) {
			h.fail(w, "sharedReadOnly")
			return true
		}
	}
	if path == "/api2/save" && h.form(r, "ownerId") != "" && h.form(r, "ownerId") != user.ID {
		h.fail(w, "sharedReadOnly")
		return true
	}
	if notebookID := h.form(r, "notebookId"); notebookID != "" && h.DB.IsSharedNotebook(accountID, notebookID) {
		h.fail(w, "sharedReadOnly")
		return true
	}
	if path == "/api2/attachments/delete" && h.DB.IsSharedFile(accountID, h.form(r, "attachId")) {
		h.fail(w, "sharedReadOnly")
		return true
	}
	return false
}

func (h *Handler) notes(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	page, _ := strconv.Atoi(h.form(r, "page"))
	if page < 1 {
		page = 1
	}
	notebookID := h.form(r, "notebookId")
	if notebookID != "" && h.ownedNotebook(user.ID, notebookID) == nil {
		b, _ := h.DB.GetNotebook(notebookID)
		if h.form(r, "trash") != "true" || b == nil || b.UserID != user.ID || !b.IsTrash {
			h.fail(w, "noAuth")
			return
		}
	}
	order := h.form(r, "sort")
	if direction := h.form(r, "isAsc"); direction != "" {
		if direction == "true" {
			order += ":asc"
		} else {
			order += ":desc"
		}
	}
	list, err := h.DB.NoteListPage(user.ID, notebookID, h.form(r, "key"), h.form(r, "tag"), order, h.form(r, "trash") == "true", h.form(r, "starred") == "true", page, h.notePageSize(r))
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, n := range list {
		items = append(items, h.noteListItem(n))
	}
	h.writeJSON(w, items)
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	noteID := h.form(r, "noteId")
	if noteID == "" {
		h.fail(w, "invalidId")
		return
	}
	title := h.form(r, "title")
	content := r.FormValue("content")
	tags := splitTags(h.form(r, "tags"))
	isNew := h.form(r, "isNew") == "true"
	isMarkdown := h.form(r, "isMarkdown") == "true"
	notebookID := h.form(r, "notebookId")

	if isNew {
		if h.ownedNotebook(user.ID, notebookID) == nil {
			h.fail(w, "invalidNotebook")
			return
		}
		if ownerID := h.form(r, "ownerId"); ownerID != "" && ownerID != user.ID {
			h.fail(w, "noAuth")
			return
		}
		if existing, _ := h.DB.GetNote(noteID); existing != nil {
			h.fail(w, "conflict")
			return
		}
		now := time.Now()
		created, updated := now, now
		for key, target := range map[string]*time.Time{"createdTime": &created, "updatedTime": &updated} {
			if value := h.form(r, key); value != "" {
				parsed, err := time.Parse(time.RFC3339Nano, value)
				if err != nil {
					h.fail(w, "invalidTime")
					return
				}
				*target = parsed
			}
		}
		note := &models.Note{
			ID:                 utils.ObjectId(),
			NoteID:             noteID,
			NotebookID:         notebookID,
			UserID:             user.ID,
			Title:              title,
			Content:            content,
			Desc:               excerpt(content, 150),
			Tags:               tags,
			IsMarkdown:         isMarkdown,
			BlockExternalMedia: h.form(r, "blockExternalMedia") == "true",
			IsDirty:            true,
			LocalIsNew:         true,
			CreatedTime:        &created,
			UpdatedTime:        &updated,
		}
		if h.form(r, "updatedTime") != "" {
			note.ImportedUpdatedTime = &updated
		}
		if err := h.DB.InsertImportedNote(note); err != nil {
			h.fail(w, "saveFailed")
			return
		}
		h.touchTags(user.ID, tags)
		h.recountNotebook(notebookID)
		h.respondDocument(w, noteID, user.ID)
		return
	}

	note := h.ownedNote(user.ID, noteID)
	if note == nil || note.IsTrash {
		h.fail(w, "notExists")
		return
	}
	// AI writes opt into a local snapshot check. Ordinary offline saves keep
	// their existing behavior; remote USN conflicts are resolved during sync.
	if r.Form.Has("expectedLocalUsn") {
		expected, err := strconv.ParseInt(h.form(r, "expectedLocalUsn"), 10, 64)
		if err != nil || expected != note.Usn {
			h.fail(w, "conflict")
			return
		}
	}
	note.BlockExternalMedia = note.BlockExternalMedia || h.form(r, "blockExternalMedia") == "true"
	if !r.Form.Has("isMarkdown") {
		isMarkdown = note.IsMarkdown
	}
	// Offline-first: the server-side usn conflict check is skipped; the sync
	// service resolves conflicts when the change is pushed.
	if note.Content != content || note.IsMarkdown != isMarkdown {
		if err := h.DB.AddNoteHistory(noteID, note.Content); err != nil {
			h.fail(w, "historySaveFailed")
			return
		}
		note.IsMarkdown = isMarkdown
		note.Content = content
		note.ContentIsDirty = true
		note.Desc = excerpt(content, 150)
	}
	note.Title = title
	note.Tags = tags
	note.IsDirty = true
	if err := h.DB.UpdateNote(note); err != nil {
		h.fail(w, "saveFailed")
		return
	}
	h.touchTags(user.ID, tags)
	h.respondDocument(w, noteID, user.ID)
}

func (h *Handler) touchTags(userID string, tags []string) {
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		if existing, err := h.DB.GetTag(userID, tag); err == nil && existing == nil {
			h.DB.AddOrUpdateTag(userID, tag, false, 0)
		}
		if count, err := h.DB.CountNotesByTag(userID, tag); err == nil {
			h.DB.UpdateTagCount(tag, count)
		}
	}
}

func (h *Handler) restore(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	note := h.ownedNote(user.ID, h.form(r, "noteId"))
	if note == nil || !note.IsTrash {
		h.fail(w, "notExists")
		return
	}
	if note.LocalIsNew || note.ServerNoteID == "" {
		if err := h.DB.SetNoteTrash(note.NoteID, false); err != nil {
			h.fail(w, err.Error())
			return
		}
		h.recountNotebook(note.NotebookID)
		h.ok(w)
		return
	}
	h.restoreTrashNote(w, r)
}

func (h *Handler) addNotebook(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	title := h.form(r, "title")
	if title == "" {
		h.fail(w, "noTitle")
		return
	}
	parentNotebookID := h.form(r, "parentNotebookId")
	if parentNotebookID != "" {
		if h.ownedNotebook(user.ID, parentNotebookID) == nil {
			h.fail(w, "invalidParentNotebook")
			return
		}
	}
	if existing, _ := h.DB.GetNotebook(h.form(r, "notebookId")); existing != nil {
		h.fail(w, "conflict")
		return
	}
	now := time.Now()
	nb := &models.Notebook{
		ID:               utils.ObjectId(),
		NotebookID:       h.form(r, "notebookId"),
		ParentNotebookID: parentNotebookID,
		Title:            title,
		UserID:           user.ID,
		IsDirty:          true,
		LocalIsNew:       true,
		CreatedTime:      &now,
		UpdatedTime:      &now,
	}
	if err := h.DB.InsertNotebook(nb); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) moveNotebook(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	nb := h.ownedNotebook(user.ID, h.form(r, "notebookId"))
	if nb == nil || nb.IsDeleted {
		h.fail(w, "notExists")
		return
	}
	parentID := h.form(r, "parentNotebookId")
	seen := map[string]bool{nb.NotebookID: true}
	for id := parentID; id != ""; {
		if seen[id] {
			h.fail(w, "invalidParentNotebook")
			return
		}
		seen[id] = true
		parent := h.ownedNotebook(user.ID, id)
		if parent == nil || parent.IsDeleted {
			h.fail(w, "invalidParentNotebook")
			return
		}
		id = parent.ParentNotebookID
	}
	nb.ParentNotebookID = parentID
	nb.IsDirty = true
	if err := h.DB.UpdateNotebook(nb); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) renameNotebook(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	nb := h.ownedNotebook(user.ID, h.form(r, "notebookId"))
	if nb == nil {
		h.fail(w, "notExists")
		return
	}
	nb.Title = h.form(r, "title")
	nb.IsDirty = true
	if err := h.DB.UpdateNotebook(nb); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) deleteNotebook(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	notebookID := h.form(r, "notebookId")
	if h.ownedNotebook(user.ID, notebookID) == nil {
		h.fail(w, "notExists")
		return
	}
	if err := h.DB.DeleteNotebookWithNotes(user.ID, notebookID, h.form(r, "deleteNotes") == "true"); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) deleteNote(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	ids := formList(r, "noteIds")
	for _, noteID := range ids {
		if h.ownedNote(user.ID, noteID) == nil {
			h.fail(w, "noAuth")
			return
		}
	}
	for _, noteID := range ids {
		note := h.ownedNote(user.ID, noteID)
		if err := h.DB.SetNoteTrash(noteID, true); err != nil {
			h.fail(w, err.Error())
			return
		}
		h.recountNotebook(note.NotebookID)
	}
	h.writeJSON(w, true)
}

func (h *Handler) deleteTrashNote(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	noteID := h.form(r, "noteId")
	note := h.ownedNote(user.ID, noteID)
	if note == nil {
		h.fail(w, "noAuth")
		return
	}
	if err := h.DB.MarkNoteLocalDelete(noteID); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.Files.DeleteNoteFiles(noteID)
	h.DB.DeleteNoteHistories(noteID)
	h.recountNotebook(note.NotebookID)
	h.writeJSON(w, true)
}

func (h *Handler) moveNote(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	targetID := h.form(r, "notebookId")
	if h.ownedNotebook(user.ID, targetID) == nil {
		h.fail(w, "invalidNotebook")
		return
	}
	ids := formList(r, "noteIds")
	for _, noteID := range ids {
		if n := h.ownedNote(user.ID, noteID); n == nil || n.IsTrash && !n.LocalIsNew && n.ServerNoteID != "" {
			h.fail(w, "noAuth")
			return
		}
	}
	for _, noteID := range ids {
		note := h.ownedNote(user.ID, noteID)
		oldNotebookID := note.NotebookID
		if err := h.DB.MoveNote(noteID, targetID); err != nil {
			h.fail(w, err.Error())
			return
		}
		h.recountNotebook(oldNotebookID)
		h.recountNotebook(targetID)
	}
	h.writeJSON(w, true)
}

func (h *Handler) recountNotebook(notebookID string) {
	if count, err := h.DB.CountNotes(notebookID); err == nil {
		h.DB.UpdateNotebookNumberNotes(notebookID, count)
	}
}

func (h *Handler) copyNote(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	targetID := h.form(r, "notebookId")
	if h.ownedNotebook(user.ID, targetID) == nil {
		h.fail(w, "invalidNotebook")
		return
	}
	ids := formList(r, "noteIds")
	for _, noteID := range ids {
		if h.ownedNote(user.ID, noteID) == nil {
			h.fail(w, "noAuth")
			return
		}
	}
	copied := []string{}
	for _, noteID := range ids {
		if note, err := h.DB.CopyNote(noteID, targetID); err == nil && note != nil {
			copied = append(copied, note.NoteID)
			h.recountNotebook(targetID)
		}
	}
	h.writeJSON(w, map[string]any{"Ok": true, "Item": copied})
}

func (h *Handler) copySharedNote(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if user.Host == "" || h.Proxy == nil || !h.Proxy.ensureSession() {
		h.fail(w, "offline")
		return
	}
	targetID := h.form(r, "notebookId")
	target := h.ownedNotebook(user.ID, targetID)
	if target == nil {
		h.fail(w, "invalidNotebook")
		return
	}
	if target.ServerNotebookID == "" || target.LocalIsNew {
		h.fail(w, "notebookNotSynced")
		return
	}
	form := url.Values{
		"notebookId": {target.ServerNotebookID},
		"fromUserId": {h.form(r, "fromUserId")},
	}
	for _, key := range []string{"copyMode", "targetId", "usn"} {
		if value := h.form(r, key); value != "" {
			form.Set(key, value)
		}
	}
	for index, noteID := range formList(r, "noteIds") {
		form.Set(fmt.Sprintf("noteIds[%d]", index), noteID)
	}
	data, contentType, status, err := h.Proxy.call(http.MethodPost, "/api2/note/copySharedNote", form, nil)
	if err != nil || status < 200 || status >= 300 {
		h.fail(w, "copySharedFailed")
		return
	}
	var response struct {
		Ok  bool   `json:"Ok"`
		Msg string `json:"Msg"`
	}
	if json.Unmarshal(data, &response) != nil || !response.Ok {
		if response.Msg == "" {
			response.Msg = "copySharedFailed"
		}
		h.fail(w, response.Msg)
		return
	}
	if h.OnSync != nil {
		if _, err := h.OnSync(); err != nil {
			h.fail(w, err.Error())
			return
		}
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func (h *Handler) listHistories(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	localNoteID := h.form(r, "noteId")
	if user.Host != "" {
		accountID := db.SharedAccountID(user.Host, user.ID)
		if h.DB.IsSharedNote(accountID, localNoteID) {
			h.fail(w, "sharedHistoryUnsupported")
			return
		}
	}
	note := h.ownedNote(user.ID, localNoteID)
	if note == nil {
		h.fail(w, "noAuth")
		return
	}
	if user.Host != "" {
		if h.Proxy != nil {
			remoteNoteID := localNoteID
			if note.ServerNoteID != "" {
				remoteNoteID = note.ServerNoteID
			}
			if histories, ok := h.Proxy.fetchHistories(remoteNoteID); ok {
				h.writeJSON(w, histories)
				return
			}
		}
	}
	histories, err := h.DB.GetNoteHistories(h.form(r, "noteId"))
	if err != nil {
		histories = nil
	}
	items := []map[string]any{}
	for _, hist := range histories {
		items = append(items, map[string]any{
			"Id":            "local:" + strconv.FormatInt(hist.ID, 10),
			"UpdatedTime":   timeOrNow(hist.UpdatedTime),
			"Content":       normalizeContent(hist.Content),
			"IsMarkdown":    hist.IsMarkdown,
			"FilesComplete": hist.FilesComplete,
		})
	}
	h.writeJSON(w, items)
}

func (h *Handler) attachItem(a *models.Attach) map[string]any {
	size := int64(0)
	state := "missing"
	if a.Path != "" {
		if info, err := os.Stat(a.Path); err == nil && info.Mode().IsRegular() {
			size = info.Size()
			state = "ready"
		}
	}
	return map[string]any{
		"AttachId":    a.FileID,
		"Title":       a.Title,
		"Name":        a.Title,
		"Type":        a.Type,
		"Size":        size,
		"CacheState":  state,
		"CreatedTime": timeOrNow(a.CreatedTime),
	}
}

func (h *Handler) getAttachs(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if user.Host != "" {
		accountID := db.SharedAccountID(user.Host, user.ID)
		if h.DB.IsSharedNote(accountID, h.form(r, "noteId")) {
			files, err := h.DB.ListSharedAttachmentsForNote(accountID, h.form(r, "noteId"))
			if err != nil {
				h.fail(w, err.Error())
				return
			}
			list := []map[string]any{}
			for _, f := range files {
				list = append(list, map[string]any{
					"AttachId": f.FileID, "Title": f.Title, "Name": f.Title, "Type": f.Kind,
					"Size": f.Size, "CacheState": f.CacheState, "CachedAt": timeOrNow(f.CachedAt),
				})
			}
			h.writeJSON(w, map[string]any{"Ok": true, "List": list})
			return
		}
	}
	if h.ownedNote(user.ID, h.form(r, "noteId")) == nil {
		h.fail(w, "noAuth")
		return
	}
	attachs, err := h.Files.GetAttachsByNote(h.form(r, "noteId"))
	if err != nil {
		attachs = nil
	}
	list := []map[string]any{}
	for _, a := range attachs {
		if a != nil && a.UserID == user.ID {
			list = append(list, h.attachItem(a))
		}
	}
	h.writeJSON(w, map[string]any{"Ok": true, "List": list})
}

func saveMultipartFile(fh *multipart.FileHeader, dir string) (string, error) {
	src, err := fh.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()

	ext := filepath.Ext(fh.Filename)
	tmp, err := os.CreateTemp("", "gemsnote-upload-*"+ext)
	if err != nil {
		return "", err
	}
	defer tmp.Close()
	if _, err := tmp.ReadFrom(src); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	tmpName := tmp.Name()
	target := filepath.Join(dir, "upload-"+filepath.Base(tmpName)+ext)
	if err := os.Rename(tmpName, target); err != nil {
		data, readErr := os.ReadFile(tmpName)
		if readErr != nil {
			os.Remove(tmpName)
			return "", readErr
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			os.Remove(tmpName)
			return "", err
		}
		os.Remove(tmpName)
	}
	return target, nil
}

func (h *Handler) uploadAttach(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	_, fh, err := r.FormFile("file")
	if err != nil {
		h.fail(w, "noFile")
		return
	}
	attach, err := h.storeUpload(fh, h.form(r, "noteId"))
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	h.writeJSON(w, map[string]any{"Ok": true, "Id": attach.FileID})
}

func (h *Handler) storeUpload(fh *multipart.FileHeader, noteID string) (*models.Attach, error) {
	user, err := h.DB.GetActiveUser()
	if err != nil || user == nil {
		return nil, fmt.Errorf("no active user")
	}
	if h.ownedNote(user.ID, noteID) == nil {
		return nil, fmt.Errorf("noAuth")
	}
	src, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer src.Close()

	fileID := utils.ObjectId()
	ext := strings.TrimPrefix(filepath.Ext(fh.Filename), ".")
	target := filepath.Join(h.Files.GetUserAttachDir(user.ID), utils.UUID()+"."+ext)
	if err := os.MkdirAll(h.Files.GetUserAttachDir(user.ID), 0755); err != nil {
		return nil, err
	}
	dst, err := os.Create(target)
	if err != nil {
		return nil, err
	}
	defer dst.Close()
	if _, err := io.Copy(dst, src); err != nil {
		os.Remove(target)
		return nil, err
	}

	now := time.Now()
	attach := &models.Attach{
		ID:          utils.ObjectId(),
		FileID:      fileID,
		NoteID:      noteID,
		UserID:      user.ID,
		Title:       filepath.Base(fh.Filename),
		Type:        ext,
		Path:        target,
		IsAttach:    true,
		IsDirty:     true,
		CreatedTime: &now,
	}
	if err := h.DB.InsertAttach(attach); err != nil {
		os.Remove(target)
		return nil, err
	}
	return attach, nil
}

func (h *Handler) deleteAttach(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	attachID := h.form(r, "attachId")
	if h.ownedAttach(user.ID, attachID) == nil {
		h.fail(w, "noAuth")
		return
	}
	if err := h.Files.DeleteAttach(attachID); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) downloadAttach(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	var path, title string
	attachID := h.form(r, "attachId")
	if attachID == "" {
		attachID = h.form(r, "fileId")
	}
	if user.Host != "" {
		accountID := db.SharedAccountID(user.Host, user.ID)
		if h.DB.IsSharedFile(accountID, attachID) {
			path, title, _, _ = h.DB.GetSharedFilePath(accountID, attachID, "attachment")
		} else {
			if h.ownedAttach(user.ID, attachID) != nil {
				path, title, _ = h.Files.GetAttach(attachID)
			}
		}
	} else {
		if h.ownedAttach(user.ID, attachID) != nil {
			path, title, _ = h.Files.GetAttach(attachID)
		}
	}
	if path == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", sanitizeFilename(title), url.PathEscape(title)))
	http.ServeFile(w, r, path)
}

func (h *Handler) pasteImage(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if noteID := h.form(r, "noteId"); noteID != "" && h.ownedNote(user.ID, noteID) == nil {
		h.fail(w, "noAuth")
		return
	}
	_, fh, err := r.FormFile("file")
	if err != nil {
		h.fail(w, "noFile")
		return
	}
	tmp, err := saveMultipartFile(fh, os.TempDir())
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	defer os.Remove(tmp)
	result, err := h.Files.CopyFile(tmp, true)
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	h.writeJSON(w, map[string]any{"Ok": true, "Id": result["FileId"]})
}

func (h *Handler) serveImage(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	var path string
	fileID := h.form(r, "fileId")
	if h.OnWaitForImage != nil {
		h.OnWaitForImage(r.Context(), fileID)
	}
	if user.Host != "" {
		accountID := db.SharedAccountID(user.Host, user.ID)
		if h.DB.IsSharedFile(accountID, fileID) {
			path, _, _, _ = h.DB.GetSharedFilePath(accountID, fileID, "image")
		} else {
			if img, _ := h.DB.GetImage(fileID); img != nil && img.UserID == user.ID {
				path, _ = h.Files.GetImage(fileID)
			}
		}
	} else {
		if img, _ := h.DB.GetImage(fileID); img != nil && img.UserID == user.ID {
			path, _ = h.Files.GetImage(fileID)
		}
	}
	if path == "" {
		http.NotFound(w, r)
		return
	}
	// These files are account-scoped; a shared browser cache must not serve an
	// earlier account's image after the active user changes.
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeFile(w, r, path)
}

func (h *Handler) syncNow(w http.ResponseWriter, onSync func() (any, error)) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if onSync == nil {
		h.fail(w, "unsupported")
		return
	}
	result, err := onSync()
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	h.writeJSON(w, result)
}

func (h *Handler) doLogin(w http.ResponseWriter, r *http.Request) {
	email := h.form(r, "email")
	pwd := r.FormValue("pwd")
	if email == "" || pwd == "" {
		h.fail(w, "invalidParams")
		return
	}
	h.cancelAIRuns()
	if h.OnBeforeLogin != nil {
		h.OnBeforeLogin()
	}
	if host := h.form(r, "host"); host != "" && h.Proxy != nil {
		h.Proxy.SetHost(host)
	}

	// A configured server is always authoritative for remote login. Do not
	// reuse a local user with the same username/email: that would show the old
	// server's cache without validating credentials against the new server.
	if h.Proxy != nil && h.Proxy.configured() {
		if ok, msg := h.Proxy.LoginServer(email, pwd); ok {
			hasLocalCache, err := h.adoptServerUser(email, pwd)
			if err != nil {
				h.fail(w, fmt.Sprintf("read local account cache: %v", err))
				return
			}
			if h.OnSessionChanged != nil {
				h.OnSessionChanged(true)
			}
			result := map[string]any{"Ok": true}
			if loginResult, err := h.fireLoginHook(hasLocalCache); err != nil {
				result["InitialSyncError"] = err.Error()
			} else if fields, ok := loginResult.(map[string]interface{}); ok {
				for key, value := range fields {
					result[key] = value
				}
			}
			if notice := h.Proxy.VersionNotice(); notice != "" {
				result["Notice"] = notice
			}
			h.writeJSON(w, result)
			return
		} else {
			if msg == "offline" {
				h.fail(w, "offline")
			} else {
				h.fail(w, msg)
			}
			return
		}
	}

	// Only explicitly local accounts may authenticate from the local cache.
	user, _ := h.DB.GetUserByNameOrEmail(email)
	if user != nil && user.IsLocal && user.Host == "" {
		if msg := h.verifyLocalPassword(user, pwd); msg != "" {
			h.fail(w, msg)
			return
		}
		h.DB.SwitchUser(user.ID)
		h.DB.SetCurrentUser(user.ID)
		h.Files.InitUserDirs(user.ID)
		h.DB.UpdateLastLoginTime(user.ID)
		if h.OnSessionChanged != nil {
			h.OnSessionChanged(true)
		}
		h.writeJSON(w, map[string]any{"Ok": true})
		return
	}

	h.fail(w, "userNotExist")
}

func (h *Handler) adoptServerUser(email, pwd string) (bool, error) {
	// LoginServer already parsed the authenticated identity and token. Reuse
	// them instead of issuing user/info plus a second auth/login before the UI
	// can show its cache decision dialog.
	serverUser := h.Proxy.remoteUser
	if serverUser == nil {
		return false, fmt.Errorf("missing authenticated identity")
	}
	host, err := h.DB.GetConfig("host")
	if err != nil {
		return false, err
	}
	host = db.NormalizeServerURL(host)
	remoteUserID := serverUser.ID
	localUserID, existing, err := h.DB.ResolveRemoteAccount(host, remoteUserID)
	if err != nil {
		return false, err
	}
	localUser := &models.User{
		ID:           localUserID,
		RemoteUserID: remoteUserID,
		Username:     serverUser.Username,
		Email:        serverUser.Email,
		Token:        h.Proxy.token,
		Host:         host,
		IsActive:     true,
	}
	// Personal tables are keyed by user ID, so inspect the actual rows a
	// reset would remove even if the saved host is missing or has changed.
	// Never interpret a failed cache lookup as an empty account.
	hasLocalCache, err := h.DB.HasAccountCache(localUser.ID)
	if err != nil {
		return false, err
	}
	if existing != nil {
		if localUser.Username == "" {
			localUser.Username = existing.Username
		}
		if localUser.Email == "" {
			localUser.Email = existing.Email
		}
		localUser.LastSyncUsn = existing.LastSyncUsn
		localUser.NotebookUsn = existing.NotebookUsn
		localUser.NoteUsn = existing.NoteUsn
		localUser.TagUsn = existing.TagUsn
	}
	localUser.Pwd = utils.MD5WithSalt(pwd, localUser.ID)
	if existing != nil {
		err = h.DB.UpdateUser(localUser)
	} else {
		err = h.DB.InsertUser(localUser)
	}
	if err != nil {
		return false, err
	}
	// Pause before making the session visible to the background sync timer.
	if err := h.DB.SetConfig("sync:paused:"+localUser.ID, "true"); err != nil {
		return false, err
	}
	if err := h.DB.SwitchUser(localUser.ID); err != nil {
		return false, err
	}
	h.DB.SetCurrentUser(localUser.ID)
	h.Files.InitUserDirs(localUser.ID)
	if h.Proxy.token != "" {
		h.DB.UpdateUserToken(localUser.ID, h.Proxy.token)
	}
	h.DB.SetConfig("proxy:email", email)
	h.DB.SetConfig("proxy:pwd", pwd)
	return hasLocalCache, nil
}

func (h *Handler) fireLoginHook(hasLocalCache bool) (any, error) {
	if h.OnLogin != nil {
		return h.OnLogin(hasLocalCache)
	}
	return nil, nil
}

func (h *Handler) verifyLocalPassword(user *models.User, password string) string {
	if user.Pwd == "" {
		return ""
	}
	hashed := utils.MD5WithSalt(password, user.ID)
	if len(user.Pwd) == 32 {
		if user.Pwd != hashed {
			return "password incorrect"
		}
		return ""
	}
	if user.Pwd != password {
		return "password incorrect"
	}
	h.DB.UpdateUserPwd(user.ID, hashed)
	return ""
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.performLogout(h.form(r, "force") == "true"); err != nil {
		h.fail(w, err.Error())
		return
	}
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (h *Handler) logoutJSON(w http.ResponseWriter, r *http.Request) {
	if err := h.performLogout(h.form(r, "force") == "true"); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) performLogout(_ bool) error {
	h.cancelAIRuns()
	// Stop and cancel account-bound writers before clearing local login state.
	if h.OnSessionChanged != nil {
		h.OnSessionChanged(false)
	}
	restoreSession := func(err error) error {
		if h.OnSessionChanged != nil {
			h.OnSessionChanged(true)
		}
		return err
	}
	if user := h.activeUser(); user != nil {
		if err := h.DB.UpdateUserToken(user.ID, ""); err != nil {
			return restoreSession(err)
		}
	}
	if err := h.DB.DeactivateAllUsers(); err != nil {
		return restoreSession(err)
	}
	h.DB.SetCurrentUser("")
	if h.Proxy != nil {
		h.Proxy.Logout()
	}
	return nil
}

func (h *Handler) queueSharedDownload(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if user.Host == "" {
		h.fail(w, "sharedCacheUnavailable")
		return
	}
	accountID := db.SharedAccountID(user.Host, user.ID)
	n, err := h.DB.QueueSharedAttachment(accountID, h.form(r, "attachId"))
	if err != nil {
		h.fail(w, err.Error())
		return
	}
	if n == 0 {
		h.fail(w, "notFound")
		return
	}
	if h.OnSharedDownload != nil {
		h.OnSharedDownload()
	}
	h.ok(w)
}

func (h *Handler) restoreHistory(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	noteID := h.form(r, "noteId")
	n := h.ownedNote(user.ID, noteID)
	if n == nil || n.IsTrash {
		h.fail(w, "noAuth")
		return
	}
	historyID := h.form(r, "historyId")
	if strings.HasPrefix(historyID, "local:") {
		id, err := strconv.ParseInt(strings.TrimPrefix(historyID, "local:"), 10, 64)
		if err != nil {
			h.fail(w, "historyNotFound")
			return
		}
		if err = h.DB.RestoreLocalHistory(user.ID, noteID, id); err != nil {
			h.fail(w, err.Error())
			return
		}
		h.ok(w)
		return
	}
	// Do not push/overwrite edits as an implicit side effect of restoring a
	// server version. The user must synchronize local work first.
	if n.IsDirty || n.ContentIsDirty || n.LocalIsNew || n.LocalIsDelete {
		h.fail(w, "historyPendingChanges")
		return
	}
	expected, err := strconv.ParseInt(h.form(r, "usn"), 10, 64)
	if err != nil || n.Usn != expected {
		h.fail(w, "conflict")
		return
	}
	if h.Proxy == nil || !h.Proxy.ensureSession() || h.OnSync == nil {
		h.fail(w, "offline")
		return
	}
	remoteID := n.ServerNoteID
	if remoteID == "" {
		remoteID = noteID
	}
	data, _, _, err := h.Proxy.call(http.MethodPost, "/api2/note/restoreHistory", url.Values{"noteId": {remoteID}, "historyId": {historyID}, "usn": {strconv.FormatInt(n.Usn, 10)}}, nil)
	if err != nil {
		h.fail(w, "offline")
		return
	}
	ok, msg, parsed := parseRe(data)
	if !parsed || !ok {
		if msg == "" {
			msg = "historyRestoreFailed"
		}
		h.fail(w, msg)
		return
	}
	if _, err = h.OnSync(); err != nil {
		h.fail(w, err.Error())
		return
	}
	h.ok(w)
}

func (h *Handler) reorderNotebooks(w http.ResponseWriter, r *http.Request) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	var payload struct {
		NotebookIDs []string `json:"notebookIds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		h.fail(w, "invalidJSON")
		return
	}
	ids := payload.NotebookIDs
	if err := h.DB.ReorderNotebooks(user.ID, ids); err != nil {
		h.fail(w, "invalidNotebook")
		return
	}
	h.ok(w)
}

func (h *Handler) notePageSize(r *http.Request) int {
	size, _ := strconv.Atoi(h.form(r, "pageSize"))
	if size < 1 || size > pageSize {
		return pageSize
	}
	return size
}

func compareNoteTime(a, b *time.Time) int {
	var left, right time.Time
	if a != nil {
		left = *a
	}
	if b != nil {
		right = *b
	}
	return left.Compare(right)
}
