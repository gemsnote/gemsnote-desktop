package webapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gemsnote/gemsnote/models"
)

var aiResource = regexp.MustCompile(`^/api2/ai/(profiles|sessions|runs)/([a-fA-F0-9]{24})(?:/(test|runs|handoff|cancel|reject|approve|events))?$`)
var aiObjectID = regexp.MustCompile(`^[a-fA-F0-9]{24}$`)

type aiTrackedRun struct {
	user models.User
	id   string
}

func (h *Handler) trackAIRuns(user *models.User, data []byte) {
	var payload struct {
		Run struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"Run"`
		Runs []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"Runs"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return
	}
	if payload.Run.ID != "" {
		payload.Runs = append(payload.Runs, payload.Run)
	}
	h.aiMu.Lock()
	defer h.aiMu.Unlock()
	if h.aiRuns == nil {
		h.aiRuns = map[string]aiTrackedRun{}
	}
	for _, run := range payload.Runs {
		if !aiObjectID.MatchString(run.ID) {
			continue
		}
		key := user.Host + "\x00" + user.ID + "\x00" + run.ID
		if run.Status == "queued" || run.Status == "running" || run.Status == "awaiting_approval" {
			if len(h.aiRuns) < 1000 {
				h.aiRuns[key] = aiTrackedRun{user: *user, id: run.ID}
			}
		} else {
			delete(h.aiRuns, key)
		}
	}
}

// Cancellation owns captured credentials and does not delay local logout.
func (h *Handler) cancelAIRuns() {
	h.aiMu.Lock()
	runs := h.aiRuns
	h.aiRuns = nil
	h.aiMu.Unlock()
	for _, run := range runs {
		go h.cancelCapturedAI(run)
	}
}
func (h *Handler) cancelAIAccount(user *models.User) {
	h.aiMu.Lock()
	runs := []aiTrackedRun{}
	for key, run := range h.aiRuns {
		if run.user.ID == user.ID && run.user.Host == user.Host {
			runs = append(runs, run)
			delete(h.aiRuns, key)
		}
	}
	h.aiMu.Unlock()
	for _, run := range runs {
		go h.cancelCapturedAI(run)
	}
}
func (h *Handler) cancelCapturedAI(run aiTrackedRun) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	response, err := h.aiRemote(ctx, &run.user, http.MethodPost, "/api2/ai/runs/"+run.id+"/cancel", "", []byte(`{}`))
	if err == nil {
		response.Body.Close()
	}
}

func allowedAIPath(method, path string) bool {
	if strings.HasPrefix(path, "/api2/mcp/") {
		return allowedMCPPath(method, path)
	}
	if path == "/api2/ai/proxy" {
		return method == http.MethodPost
	}
	if path == "/api2/ai/capabilities" || path == "/api2/ai/notebooks" || path == "/api2/ai/shared-notes" || path == "/api2/ai/current-note" {
		return method == http.MethodGet
	}
	if strings.HasPrefix(path, "/api2/ai/client-sessions/") {
		return method == http.MethodDelete && aiObjectID.MatchString(strings.TrimPrefix(path, "/api2/ai/client-sessions/"))
	}
	if path == "/api2/ai/profiles" || path == "/api2/ai/sessions" || path == "/api2/ai/client-sessions" {
		return method == http.MethodGet || method == http.MethodPost
	}
	parts := aiResource.FindStringSubmatch(path)
	if parts == nil {
		return false
	}
	switch parts[1] + "/" + parts[3] {
	case "profiles/":
		return method == http.MethodPatch || method == http.MethodDelete
	case "profiles/test":
		return method == http.MethodPost
	case "sessions/":
		return method == http.MethodDelete
	case "sessions/handoff":
		return method == http.MethodGet
	case "sessions/runs":
		return method == http.MethodGet || method == http.MethodPost
	case "runs/", "runs/events":
		return method == http.MethodGet
	case "runs/cancel", "runs/reject", "runs/approve":
		return method == http.MethodPost
	}
	return false
}

func (h *Handler) sameAIAccount(user *models.User) bool {
	current := h.activeUser()
	return current != nil && current.ID == user.ID && current.Host == user.Host && current.Token == user.Token
}

func (h *Handler) aiRemote(ctx context.Context, user *models.User, method, path, query string, body []byte) (*http.Response, error) {
	target := strings.TrimRight(user.Host, "/") + path
	if query != "" {
		target += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+user.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if path == "/api2/ai/proxy" {
		req.Header.Set("Accept", "text/event-stream")
	}
	client := http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if path == "/api2/ai/proxy" {
		client.Timeout = 0 // The account's saved profile policy owns request timeouts.
	}
	if h.Proxy != nil && h.Proxy.client != nil {
		client.Transport = h.Proxy.client.Transport
	}
	return client.Do(req)
}

func (h *Handler) aiAccountContext(r *http.Request, user *models.User) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(r.Context())
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !h.sameAIAccount(user) {
					h.cancelAIAccount(user)
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

func (h *Handler) aiPrepare(w http.ResponseWriter, r *http.Request, refresh bool) {
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if user.IsLocal || user.Host == "" || user.Token == "" {
		h.fail(w, "aiUnavailable")
		return
	}
	localID := h.form(r, "noteId")
	note := h.ownedNote(user.ID, localID)
	if note == nil || note.IsTrash {
		h.fail(w, "aiNoteChanged")
		return
	}
	if refresh && (note.IsDirty || note.ContentIsDirty || note.LocalIsNew) {
		h.fail(w, "aiLocalRefreshPending")
		return
	}
	if refresh {
		for _, id := range []string{h.form(r, "sourceNoteId"), h.form(r, "resultNoteId")} {
			if id != "" && (!aiObjectID.MatchString(id) || !h.aiCachedNoteClean(user, id)) {
				h.fail(w, "aiLocalRefreshPending")
				return
			}
		}
		for _, id := range []string{h.form(r, "sourceNotebookId"), h.form(r, "targetNotebookId")} {
			if id != "" && (!aiObjectID.MatchString(id) || !h.aiCachedBookClean(user, id)) {
				h.fail(w, "aiLocalRefreshPending")
				return
			}
		}
	}
	if h.OnSync == nil {
		h.fail(w, "aiUnavailable")
		return
	}
	result, err := h.OnSync()
	if !h.sameAIAccount(user) {
		h.fail(w, "NOTLOGIN")
		return
	}
	if err != nil {
		h.fail(w, "aiSyncRequired")
		return
	}
	if status, ok := result.(map[string]interface{}); ok {
		if status["Ok"] == false || status["Cancelled"] == true || status["AlreadyRunning"] == true {
			h.fail(w, "aiSyncRequired")
			return
		}
	}
	note = h.ownedNote(user.ID, localID)
	if note == nil || note.IsDirty || note.ContentIsDirty || note.LocalIsNew || note.ServerNoteID == "" || note.IsTrash {
		h.fail(w, "aiSyncRequired")
		return
	}
	if refresh {
		expected, _ := json.Number(h.form(r, "resultUsn")).Int64()
		resultNote := note
		if id := h.form(r, "resultNoteId"); id != "" {
			resultNote, _ = h.DB.GetNoteByServerID(id)
		}
		if expected < 1 || resultNote == nil || resultNote.UserID != user.ID || resultNote.IsDirty || resultNote.ContentIsDirty || resultNote.LocalIsNew || resultNote.Usn < expected {
			h.fail(w, "aiLocalRefreshPending")
			return
		}
		h.writeJSON(w, map[string]any{"Ok": true, "noteId": note.ServerNoteID, "localNoteId": note.NoteID, "usn": note.Usn, "resultNoteId": resultNote.ServerNoteID, "resultLocalNoteId": resultNote.NoteID})
		return
	}
	h.writeJSON(w, map[string]any{"Ok": true, "noteId": note.ServerNoteID, "localNoteId": note.NoteID, "usn": note.Usn})
}

func (h *Handler) aiForward(w http.ResponseWriter, r *http.Request) {
	if !allowedAIPath(r.Method, r.URL.Path) {
		h.fail(w, "notFound")
		return
	}
	user := h.requireUser(w)
	if user == nil {
		return
	}
	if user.IsLocal || user.Host == "" || user.Token == "" {
		h.fail(w, "aiUnavailable")
		return
	}
	base, err := url.Parse(user.Host)
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "https" && base.Scheme != "http") {
		h.fail(w, "aiUnavailable")
		return
	}
	query := url.Values{}
	if r.URL.Path == "/api2/ai/current-note" {
		id := r.URL.Query().Get("noteId")
		if !aiObjectID.MatchString(id) {
			h.fail(w, "aiInvalidTask")
			return
		}
		query.Set("noteId", id) // Already a server ID returned by preparation.
	}
	if r.URL.Path == "/api2/ai/notebooks" || r.URL.Path == "/api2/ai/shared-notes" {
		query.Set("cursor", r.URL.Query().Get("cursor"))
	}
	if r.URL.Path == "/api2/ai/client-sessions" && r.Method == http.MethodGet {
		if id := r.URL.Query().Get("noteId"); id == "unlinked" {
			query.Set("noteId", id)
		} else if id != "" {
			if note := h.ownedNote(user.ID, id); note != nil && note.ServerNoteID != "" {
				query.Set("noteId", note.ServerNoteID)
			}
		}
	}
	if r.URL.Path == "/api2/ai/sessions" && r.Method == http.MethodGet {
		if localID := r.URL.Query().Get("noteId"); localID != "" {
			note := h.ownedNote(user.ID, localID)
			if note == nil || note.ServerNoteID == "" {
				h.writeJSON(w, map[string]any{"Ok": true, "Sessions": []any{}})
				return
			}
			query.Set("noteId", note.ServerNoteID)
		}
	}
	if strings.HasSuffix(r.URL.Path, "/events") {
		query.Set("cursor", r.URL.Query().Get("cursor"))
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		h.fail(w, "invalidJSON")
		return
	}
	if r.URL.Path == "/api2/ai/client-sessions" && r.Method == http.MethodPost {
		var msg string
		body, msg = h.aiClientSessionBody(user, body)
		if msg != "" {
			h.fail(w, msg)
			return
		}
	}
	ctx, cancel := h.aiAccountContext(r, user)
	defer cancel()
	// MCP business calls may outlive a custom-scheme fetch. Cancellation uses
	// the captured identity, never the account selected later.
	if r.URL.Path == "/api2/mcp/calls" && r.Method == http.MethodPost {
		var call struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(body, &call) != nil || !aiObjectID.MatchString(call.ID) {
			h.fail(w, "mcpInvalidRequest")
			return
		}
		stop := context.AfterFunc(ctx, func() { h.cancelCapturedMCP(*user, call.ID) })
		defer func() {
			if ctx.Err() == nil {
				stop()
			}
		}()
	}
	if strings.HasSuffix(r.URL.Path, "/approve") {
		if !h.aiMutationMu.TryLock() {
			h.fail(w, "aiSyncRequired")
			return
		}
		defer h.aiMutationMu.Unlock()
		if !h.aiCanApprove(ctx, user, strings.TrimSuffix(r.URL.Path, "/approve")) {
			h.fail(w, "aiNoteChanged")
			return
		}
	}
	response, err := h.aiRemote(ctx, user, r.Method, r.URL.Path, query.Encode(), body)
	if err != nil {
		if !h.sameAIAccount(user) {
			h.fail(w, "aiUnavailable")
			return
		}
		h.fail(w, "aiUnavailable")
		return
	}
	defer response.Body.Close()
	if (strings.HasSuffix(r.URL.Path, "/events") || r.URL.Path == "/api2/ai/proxy") && response.StatusCode == 200 && strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		if !h.sameAIAccount(user) {
			h.fail(w, "aiUnavailable")
			return
		}
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(response.StatusCode)
		buffer := make([]byte, 8192)
		reader := io.LimitReader(response.Body, 4*1024*1024)
		for {
			n, err := reader.Read(buffer)
			if n > 0 {
				if !h.sameAIAccount(user) {
					return
				}
				if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
					return
				}
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
			}
			if err != nil {
				return
			}
		}
	}
	limit := int64(4 * 1024 * 1024)
	if r.URL.Path == "/api2/ai/client-sessions" {
		limit = 256 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		h.fail(w, "aiUnavailable")
		return
	}
	h.trackAIRuns(user, data)
	if r.URL.Path == "/api2/ai/client-sessions" && r.Method == http.MethodGet && response.StatusCode == http.StatusOK {
		var result map[string]any
		if json.Unmarshal(data, &result) == nil {
			if sessions, ok := result["Sessions"].([]any); ok {
				for _, raw := range sessions {
					if item, ok := raw.(map[string]any); ok {
						id, _ := item["noteId"].(string)
						id = strings.TrimSpace(id) // Older servers pad unlinked note IDs.
						if id != "" {
							note, _ := h.DB.GetNoteByServerID(id)
							if note != nil && note.UserID == user.ID {
								id = note.NoteID
							}
						}
						item["noteId"] = id
						item["snapshot"] = h.translateAIConversationReferences(user.ID, id, item["snapshot"], false)
					}
				}
			}
			data, _ = json.Marshal(result)
		}
	}
	if !h.sameAIAccount(user) {
		h.cancelAIAccount(user)
		h.fail(w, "aiUnavailable")
		return
	}
	w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	w.Write(data)
}

func (h *Handler) aiClientSessionBody(user *models.User, body []byte) ([]byte, string) {
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil || payload == nil {
		return nil, "invalidJSON"
	}
	id, _ := payload["noteId"].(string)
	id = strings.TrimSpace(id)
	if id != "" {
		note := h.ownedNote(user.ID, id)
		if note == nil || note.ServerNoteID == "" {
			return nil, "aiSyncRequired"
		}
		id = note.ServerNoteID
	}
	payload["noteId"] = id
	payload["snapshot"] = h.translateAIConversationReferences(user.ID, id, payload["snapshot"], true)
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, "invalidJSON"
	}
	return data, ""
}

func (h *Handler) translateAIConversationReferences(userID, linkedNoteID string, snapshot any, toServer bool) any {
	noteID := func(id string) string {
		if toServer {
			if note := h.ownedNote(userID, id); note != nil && note.ServerNoteID != "" {
				return note.ServerNoteID
			}
		} else if note, _ := h.DB.GetNoteByServerID(id); note != nil && note.UserID == userID && !note.LocalIsDelete {
			return note.NoteID
		}
		return id
	}
	notebookID := func(id string) string {
		if toServer {
			if book := h.ownedNotebook(userID, id); book != nil && book.ServerNotebookID != "" {
				return book.ServerNotebookID
			}
		} else if book, _ := h.DB.GetNotebookByServerID(id); book != nil && book.UserID == userID && !book.LocalIsDelete && !book.IsTrash {
			return book.NotebookID
		}
		return id
	}
	return mapAIConversationReferences(snapshot, linkedNoteID, noteID, notebookID)
}

// The session envelope determines the linked note, even when a snapshot has a stale ID.
// The saved dialogue and provider continuation are portable as-is.
func mapAIConversationReferences(snapshot any, linkedNoteID string, noteID, notebookID func(string) string) any {
	object, _ := snapshot.(map[string]any)
	encoded, isString := snapshot.(string)
	if isString {
		decoder := json.NewDecoder(strings.NewReader(encoded))
		decoder.UseNumber()
		if decoder.Decode(&object) != nil {
			return snapshot
		}
	}
	state, _ := object["state"].(map[string]any)
	changed := false
	if id, ok := object["noteId"].(string); ok && id != linkedNoteID {
		object["noteId"] = linkedNoteID
		changed = true
	}
	for _, group := range []struct {
		fields []string
		mapID  func(string) string
	}{
		{[]string{"readIDs", "privateReadIDs"}, noteID},
		{[]string{"notebookReadIDs", "privateNotebookReadIDs"}, notebookID},
	} {
		for _, field := range group.fields {
			list, _ := state[field].([]any)
			for i, value := range list {
				if id, ok := value.(string); ok && id != "" {
					if mapped := group.mapID(id); mapped != id {
						list[i], changed = mapped, true
					}
				}
			}
		}
	}
	if !isString || !changed {
		return snapshot
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return snapshot
	}
	return string(raw)
}

func (h *Handler) aiCanApprove(ctx context.Context, user *models.User, path string) bool {
	response, err := h.aiRemote(ctx, user, http.MethodGet, path, "", nil)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return false
	}
	var result struct {
		Run struct {
			NoteID   string `json:"noteId"`
			Snapshot struct {
				Title   string   `json:"title"`
				Content string   `json:"content"`
				Tags    []string `json:"tags"`
				USN     int64    `json:"usn"`
			} `json:"snapshot"`
			ProposalStatus string `json:"proposalStatus"`
			Status         string `json:"status"`
			Proposal       struct {
				Transfer *struct {
					Source struct {
						NoteID, NotebookID, Title, ContentDigest string
						Tags                                     []string
						USN                                      int64
						Markdown                                 bool
					} `json:"source"`
					TargetNotebook struct {
						ID    string
						Title string
						USN   int64
					} `json:"targetNotebook"`
				} `json:"transfer"`
			} `json:"proposal"`
		} `json:"Run"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 4*1024*1024)).Decode(&result) != nil {
		return false
	}
	if result.Run.ProposalStatus == "approved" && result.Run.Status == "completed" {
		return true
	}
	if result.Run.Status != "awaiting_approval" || result.Run.ProposalStatus != "pending" || !aiObjectID.MatchString(result.Run.NoteID) {
		return false
	}
	note, err := h.DB.GetNoteByServerID(result.Run.NoteID)
	if err != nil || note == nil || note.UserID != user.ID || note.IsDirty || note.ContentIsDirty || note.LocalIsNew || note.LocalIsDelete || note.IsTrash {
		return false
	}
	snapshot := result.Run.Snapshot
	if note.Usn != snapshot.USN || note.Title != snapshot.Title || normalizeContent(note.Content) != snapshot.Content || !slices.Equal(note.Tags, snapshot.Tags) {
		return false
	}
	if transfer := result.Run.Proposal.Transfer; transfer != nil {
		if !aiObjectID.MatchString(transfer.Source.NoteID) || !aiObjectID.MatchString(transfer.Source.NotebookID) || !aiObjectID.MatchString(transfer.TargetNotebook.ID) {
			return false
		}
		if !h.aiCachedNoteClean(user, transfer.Source.NoteID) || !h.aiCachedBookClean(user, transfer.Source.NotebookID) || !h.aiCachedBookClean(user, transfer.TargetNotebook.ID) {
			return false
		}
		source, err := h.DB.GetNoteByServerID(transfer.Source.NoteID)
		if err != nil {
			return false
		}
		if source != nil {
			parent, err := h.DB.GetNotebook(source.NotebookID)
			if err != nil || parent != nil && parent.ServerNotebookID != transfer.Source.NotebookID {
				return false
			}
			hash := sha256.Sum256([]byte(normalizeContent(source.Content)))
			if source.Usn != transfer.Source.USN || source.Title != transfer.Source.Title || source.IsMarkdown != transfer.Source.Markdown || !slices.Equal(source.Tags, transfer.Source.Tags) || hex.EncodeToString(hash[:]) != transfer.Source.ContentDigest {
				return false
			}
		}
		book, err := h.DB.GetNotebookByServerID(transfer.TargetNotebook.ID)
		if err != nil || book != nil && (book.Usn != transfer.TargetNotebook.USN || book.Title != transfer.TargetNotebook.Title) {
			return false
		}
	}
	return true
}

func (h *Handler) aiCachedNoteClean(user *models.User, id string) bool {
	note, err := h.DB.GetNoteByServerID(id)
	if err != nil {
		return false
	}
	if note == nil {
		note, err = h.DB.GetNote(id) // a canonical local ID with a lost mapping
		if err != nil {
			return false
		}
	}
	return note == nil || (note.UserID == user.ID && note.ServerNoteID == id && !note.IsDirty && !note.ContentIsDirty && !note.LocalIsNew && !note.LocalIsDelete && !note.IsTrash)
}

func (h *Handler) aiCachedBookClean(user *models.User, id string) bool {
	book, err := h.DB.GetNotebookByServerID(id)
	if err != nil {
		return false
	}
	if book == nil {
		book, err = h.DB.GetNotebook(id)
		if err != nil {
			return false
		}
	}
	return book == nil || (book.UserID == user.ID && book.ServerNotebookID == id && !book.IsDirty && !book.LocalIsNew && !book.LocalIsDelete && !book.IsTrash && !book.IsDeleted)
}
