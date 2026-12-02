package webapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/utils"
)

func TestAITransferChecksOtherSourceAndTarget(t *testing.T) {
	e := newTestEnv(t)
	anchorID, sourceID, sourceBookID, targetBookID := utils.ObjectId(), utils.ObjectId(), utils.ObjectId(), utils.ObjectId()
	remoteAnchor, remoteSource, remoteBook, remoteTarget := utils.ObjectId(), utils.ObjectId(), utils.ObjectId(), utils.ObjectId()
	hash := sha256.Sum256([]byte("source body"))
	var owner string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"Ok": true, "Run": map[string]any{
			"noteId": remoteAnchor, "status": "awaiting_approval", "proposalStatus": "pending",
			"snapshot": map[string]any{"title": "Anchor", "content": "anchor body", "tags": []string{}, "usn": 7},
			"proposal": map[string]any{"transfer": map[string]any{
				"source":         map[string]any{"noteId": remoteSource, "notebookId": remoteBook, "title": "Source", "tags": []string{"keep"}, "usn": 9, "markdown": true, "contentDigest": hex.EncodeToString(hash[:])},
				"targetNotebook": map[string]any{"id": remoteTarget, "title": "Target", "usn": 4},
			}},
		}})
	}))
	defer server.Close()
	owner, _ = aiRemoteUser(t, e, server.URL)
	from := &models.Notebook{ID: utils.ObjectId(), NotebookID: sourceBookID, ServerNotebookID: remoteBook, UserID: owner, Title: "Source book", Usn: 3}
	target := &models.Notebook{ID: utils.ObjectId(), NotebookID: targetBookID, ServerNotebookID: remoteTarget, UserID: owner, Title: "Target", Usn: 4}
	for _, book := range []*models.Notebook{from, target} {
		if err := e.db.InsertNotebook(book); err != nil {
			t.Fatal(err)
		}
	}
	anchor := &models.Note{ID: utils.ObjectId(), NoteID: anchorID, ServerNoteID: remoteAnchor, UserID: owner, NotebookID: sourceBookID, Title: "Anchor", Content: "anchor body", Usn: 7}
	source := &models.Note{ID: utils.ObjectId(), NoteID: sourceID, ServerNoteID: remoteSource, UserID: owner, NotebookID: sourceBookID, Title: "Source", Content: "source body", Tags: []string{"keep"}, Usn: 9, IsMarkdown: true}
	for _, note := range []*models.Note{anchor, source} {
		if err := e.db.InsertNote(note); err != nil {
			t.Fatal(err)
		}
	}
	user, _ := e.db.GetUser(owner)
	path := "/api2/ai/runs/" + utils.ObjectId()
	if !e.handler.aiCanApprove(context.Background(), user, path) {
		t.Fatal("clean mapped source rejected")
	}
	source.ContentIsDirty = true
	if err := e.db.InsertNote(source); err != nil {
		t.Fatal(err)
	}
	if e.handler.aiCanApprove(context.Background(), user, path) {
		t.Fatal("dirty source from another notebook accepted")
	}
	source.ContentIsDirty = false
	source.Content = "different body"
	if err := e.db.InsertNote(source); err != nil {
		t.Fatal(err)
	}
	if e.handler.aiCanApprove(context.Background(), user, path) {
		t.Fatal("different cached body accepted")
	}
	source.Content = "source body"
	source.NotebookID = targetBookID
	if err := e.db.InsertNote(source); err != nil {
		t.Fatal(err)
	}
	if e.handler.aiCanApprove(context.Background(), user, path) {
		t.Fatal("source mapped to a different notebook accepted")
	}
	source.NotebookID = sourceBookID
	if err := e.db.InsertNote(source); err != nil {
		t.Fatal(err)
	}
	target.IsDirty = true
	if err := e.db.InsertNotebook(target); err != nil {
		t.Fatal(err)
	}
	if e.handler.aiCanApprove(context.Background(), user, path) {
		t.Fatal("dirty target notebook accepted")
	}
}

func TestAIGetsAcceptJSONHeaderWithoutBody(t *testing.T) {
	e := newTestEnv(t)
	forwarded := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded++
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"Ok":true,"AI":{"Available":true}}`)
	}))
	defer remote.Close()
	aiRemoteUser(t, e, remote.URL)
	for _, path := range []string{"/api2/ai/capabilities", "/api2/ai/profiles", "/api2/ai/runs/" + utils.ObjectId()} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), `"Available":true`) {
			t.Fatalf("bodyless JSON GET failed at %s: %s", path, w.Body.String())
		}
	}
	if forwarded != 3 {
		t.Fatal("bodyless GET did not reach captured account", forwarded)
	}
	for _, tc := range []struct{ method, body string }{
		{http.MethodPost, ""}, {http.MethodPost, "null"}, {http.MethodPost, "{"}, {http.MethodGet, "{"},
	} {
		r := httptest.NewRequest(tc.method, "/api2/ai/profiles", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), "invalidJSON") {
			t.Fatal("malformed JSON accepted", tc.method, tc.body)
		}
	}
	if forwarded != 3 {
		t.Fatal("malformed body crossed the bridge")
	}
}

func TestAIRefreshChecksCopiedNoteUSN(t *testing.T) {
	e := newTestEnv(t)
	owner, book := aiRemoteUser(t, e, "https://fixture.example")
	anchor := &models.Note{ID: utils.ObjectId(), NoteID: utils.ObjectId(), ServerNoteID: utils.ObjectId(), UserID: owner, NotebookID: book, Title: "Anchor", Usn: 7}
	result := &models.Note{ID: utils.ObjectId(), NoteID: utils.ObjectId(), ServerNoteID: utils.ObjectId(), UserID: owner, NotebookID: book, Title: "Copy", Usn: 90}
	for _, note := range []*models.Note{anchor, result} {
		if err := e.db.InsertNote(note); err != nil {
			t.Fatal(err)
		}
	}
	e.handler.OnSync = func() (any, error) { return map[string]any{"Ok": true}, nil }
	params := url.Values{"noteId": {anchor.NoteID}, "resultNoteId": {result.ServerNoteID}, "resultUsn": {"90"}}
	_, body := e.post(t, "/api2/desktop/ai/refresh", params)
	var response struct {
		Ok                bool
		ResultLocalNoteID string
	}
	if json.Unmarshal(body, &response) != nil || !response.Ok || response.ResultLocalNoteID != result.NoteID {
		t.Fatal("copy USN was compared to the original note", string(body))
	}
	result.IsDirty = true
	if err := e.db.InsertNote(result); err != nil {
		t.Fatal(err)
	}
	_, body = e.post(t, "/api2/desktop/ai/refresh", params)
	if !strings.Contains(string(body), "aiLocalRefreshPending") {
		t.Fatal("dirty copied note was refreshed", string(body))
	}
}

func TestAITransferRejectsCachedRecordsWithoutServerMappings(t *testing.T) {
	e := newTestEnv(t)
	owner, _ := aiRemoteUser(t, e, "https://fixture.example")
	user, _ := e.db.GetUser(owner)
	noteID, bookID := utils.ObjectId(), utils.ObjectId()
	if err := e.db.InsertNotebook(&models.Notebook{ID: utils.ObjectId(), NotebookID: bookID, UserID: owner}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.InsertNote(&models.Note{ID: utils.ObjectId(), NoteID: noteID, NotebookID: bookID, UserID: owner}); err != nil {
		t.Fatal(err)
	}
	if e.handler.aiCachedNoteClean(user, noteID) || e.handler.aiCachedBookClean(user, bookID) {
		t.Fatal("unmapped local resources were accepted as server IDs")
	}
	if !e.handler.aiCachedNoteClean(user, utils.ObjectId()) || !e.handler.aiCachedBookClean(user, utils.ObjectId()) {
		t.Fatal("remote-only resources should be validated by the server")
	}
}

func TestAIApprovalGuardKeepsLocalDraftsAndLogoutUsable(t *testing.T) {
	e := newTestEnv(t)
	owner, book := aiRemoteUser(t, e, "https://fixture.example")
	note := &models.Note{ID: utils.ObjectId(), NoteID: utils.ObjectId(), UserID: owner, NotebookID: book, Title: "Keep"}
	if err := e.db.InsertNote(note); err != nil {
		t.Fatal(err)
	}
	e.handler.aiMutationMu.Lock()
	_, body := e.post(t, "/api2/save", url.Values{"noteId": {note.NoteID}, "title": {"Overwrite"}})
	e.handler.aiMutationMu.Unlock()
	if !strings.Contains(string(body), "aiOperationInProgress") {
		t.Fatal("cache save was allowed across approval", string(body))
	}
	if got, _ := e.db.GetNote(note.NoteID); got.Title != "Keep" {
		t.Fatal("guard discarded the cached version")
	}
	if localAIWritePath("/api2/logout") || localAIWritePath("/api2/ai/runs/"+utils.ObjectId()+"/cancel") {
		t.Fatal("logout or cancel would wait for an approval")
	}
}

func aiRemoteUser(t *testing.T, e *testEnv, host string) (string, string) {
	t.Helper()
	userID, book := e.login(t)
	user, err := e.db.GetUser(userID)
	if err != nil {
		t.Fatal(err)
	}
	user.Host = host
	user.Token = "captured-ai-token"
	user.IsLocal = false
	if err = e.db.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	return userID, book
}

func TestClientAISaveStaysLocalAndPreservesResourceProtection(t *testing.T) {
	e := newTestEnv(t)
	_, book := aiRemoteUser(t, e, "http://127.0.0.1:1")
	id := utils.ObjectId()
	params := url.Values{"noteId": {id}, "notebookId": {book}, "isNew": {"true"}, "title": {"AI note"}, "content": {"original"}, "isMarkdown": {"true"}, "blockExternalMedia": {"true"}}
	_, body := e.post(t, "/api2/web/save", params)
	if !strings.Contains(string(body), `"Content":"original"`) {
		t.Fatal("local AI note creation failed", string(body))
	}
	note, err := e.db.GetNote(id)
	if err != nil || note == nil || !note.BlockExternalMedia || !note.IsDirty {
		t.Fatal("AI protection or pending changes not persisted", note, err)
	}
	params.Del("isNew")
	params.Set("usn", "0")
	params.Set("expectedLocalUsn", "0")
	params.Set("blockExternalMedia", "false")
	params.Set("content", "updated")
	_, body = e.post(t, "/api2/web/save", params)
	if !strings.Contains(string(body), `"Content":"updated"`) {
		t.Fatal("local AI save failed", string(body))
	}
	note, err = e.db.GetNote(id)
	if err != nil || note == nil || note.Content != "updated" || !note.BlockExternalMedia || !note.ContentIsDirty {
		t.Fatal("ordinary save removed AI protection", note, err)
	}
	params.Set("expectedLocalUsn", "1")
	params.Set("content", "stale overwrite")
	_, body = e.post(t, "/api2/web/save", params)
	if !strings.Contains(string(body), `"Msg":"conflict"`) {
		t.Fatal("stale AI save accepted", string(body))
	}
	note, _ = e.db.GetNote(id)
	if note == nil || note.Content != "updated" {
		t.Fatal("conflicting save changed content")
	}
	params.Del("expectedLocalUsn")
	params.Set("usn", "1")
	params.Set("content", "ordinary offline edit")
	_, body = e.post(t, "/api2/web/save", params)
	if !strings.Contains(string(body), `"Content":"ordinary offline edit"`) {
		t.Fatal("AI version check affected ordinary offline saves", string(body))
	}
}

func TestAIProxyUsesCapturedAccountAndKeepsJSON(t *testing.T) {
	e := newTestEnv(t)
	remoteNote := utils.ObjectId()
	var received string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer captured-ai-token" || r.URL.Query().Has("token") {
			t.Error("wrong credentials")
		}
		if r.URL.Path == "/api2/ai/sessions" {
			if r.URL.Query().Get("noteId") != remoteNote {
				t.Error("local note ID crossed wire")
			}
			w.Write([]byte(`{"Ok":true,"Sessions":[]}`))
			return
		}
		if r.Method != "PATCH" {
			t.Error("method lost")
		}
		raw, _ := io.ReadAll(r.Body)
		received = string(raw)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"Ok":true,"Profile":{"hasKey":true}}`))
	}))
	defer server.Close()
	owner, book := aiRemoteUser(t, e, server.URL)
	localNote := utils.ObjectId()
	if err := e.db.InsertNote(&models.Note{ID: utils.ObjectId(), NoteID: localNote, ServerNoteID: remoteNote, NotebookID: book, UserID: owner}); err != nil {
		t.Fatal(err)
	}
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	e.handler.Proxy.SetHost("http://127.0.0.1:1")
	body := `{"label":"model","apiKey":"fixture-only","version":2}`
	req := httptest.NewRequest(http.MethodPatch, "/api2/ai/profiles/"+utils.ObjectId(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != 200 || received != body || strings.Contains(rec.Body.String(), "fixture-only") {
		t.Fatal("unsafe profile forwarding", rec.Body.String())
	}
	_, response := e.get(t, "/api2/ai/sessions?noteId="+localNote)
	if !strings.Contains(string(response), "Sessions") {
		t.Fatal(string(response))
	}
	if allowedAIPath(http.MethodGet, "/api2/ai/profiles/../../admin") {
		t.Fatal("arbitrary proxy target allowed")
	}
	if allowedAIPath(http.MethodGet, "/api2/ai/runs/"+utils.ObjectId()+"/approve") {
		t.Fatal("unsafe GET approved")
	}
}

func TestAIPrepareRequiresSuccessfulSyncAndServerID(t *testing.T) {
	e := newTestEnv(t)
	owner, book := aiRemoteUser(t, e, "https://fixture.example")
	note := &models.Note{ID: utils.ObjectId(), NoteID: utils.ObjectId(), NotebookID: book, UserID: owner, IsDirty: true, LocalIsNew: true, Title: "local"}
	if err := e.db.InsertNote(note); err != nil {
		t.Fatal(err)
	}
	e.handler.OnSync = func() (any, error) { return map[string]interface{}{"Ok": true, "AlreadyRunning": true}, nil }
	_, body := e.post(t, "/api2/desktop/ai/prepare", url.Values{"noteId": {note.NoteID}})
	if !strings.Contains(string(body), "aiSyncRequired") {
		t.Fatal("running sync treated as completed", string(body))
	}
	remote := utils.ObjectId()
	e.handler.OnSync = func() (any, error) {
		note.ServerNoteID = remote
		note.IsDirty = false
		note.LocalIsNew = false
		note.Usn = 42
		if err := e.db.InsertNote(note); err != nil {
			return nil, err
		}
		return map[string]interface{}{"Ok": true}, nil
	}
	_, body = e.post(t, "/api2/desktop/ai/prepare", url.Values{"noteId": {note.NoteID}})
	var result struct {
		NoteID  string `json:"noteId"`
		LocalID string `json:"localNoteId"`
		USN     int64  `json:"usn"`
	}
	if json.Unmarshal(body, &result) != nil || result.NoteID != remote || result.LocalID != note.NoteID || result.USN != 42 {
		t.Fatal("wrong ID mapping", string(body))
	}
	_, body = e.post(t, "/api2/desktop/ai/refresh", url.Values{"noteId": {note.NoteID}, "resultUsn": {"43"}})
	if !strings.Contains(string(body), "aiLocalRefreshPending") {
		t.Fatal("missing download treated as complete", string(body))
	}
}

func TestAIContextNotebookForwarding(t *testing.T) {
	e := newTestEnv(t)
	remoteBook := utils.ObjectId()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer captured-ai-token" || r.URL.Query().Has("token") {
			t.Error("unsafe credentials")
		}
		if r.URL.Path == "/api2/ai/notebooks" || r.URL.Path == "/api2/ai/shared-notes" {
			if r.Method != "GET" || r.URL.Query().Get("cursor") != remoteBook || len(r.URL.Query()) != 1 {
				t.Error("incorrect cursor/query")
			}
			w.Write([]byte(`{"Ok":true,"Items":[]}`))
			return
		}
		if r.URL.Path == "/api2/ai/current-note" {
			if r.URL.Query().Get("noteId") != remoteBook || len(r.URL.Query()) != 1 {
				t.Error("selection source ID changed across bridge")
			}
			w.Write([]byte(`{"Ok":true,"Note":{},"contentDigest":"fixture"}`))
			return
		}
		var payload struct {
			Scope struct {
				NotebookIDs []string `json:"notebookIds"`
				SharedIDs   []string `json:"sharedNoteIds"`
				Include     bool     `json:"includeContent"`
			} `json:"scope"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Scope.NotebookIDs) != 1 || payload.Scope.NotebookIDs[0] != remoteBook || len(payload.Scope.SharedIDs) != 1 || payload.Scope.SharedIDs[0] != remoteBook || !payload.Scope.Include {
			t.Error("scope changed across bridge")
		}
		w.Write([]byte(`{"Ok":true,"Session":{}}`))
	}))
	defer server.Close()
	aiRemoteUser(t, e, server.URL)
	_, body := e.get(t, "/api2/ai/notebooks?cursor="+remoteBook+"&token=never-forward")
	if !strings.Contains(string(body), "Items") {
		t.Fatal(string(body))
	}
	_, body = e.get(t, "/api2/ai/shared-notes?cursor="+remoteBook+"&token=never-forward")
	if !strings.Contains(string(body), "Items") {
		t.Fatal(string(body))
	}
	_, body = e.get(t, "/api2/ai/current-note?noteId="+remoteBook+"&token=never-forward")
	if !strings.Contains(string(body), "contentDigest") {
		t.Fatal(string(body))
	}
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api2/ai/sessions", strings.NewReader(`{"scope":{"notebookIds":["`+remoteBook+`"],"sharedNoteIds":["`+remoteBook+`"],"includeContent":true}}`))
	req.Header.Set("Content-Type", "application/json")
	e.handler.ServeHTTP(recorder, req)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "Session") {
		t.Fatal(recorder.Body.String())
	}
	if allowedAIPath(http.MethodPost, "/api2/ai/notebooks") || allowedAIPath(http.MethodPost, "/api2/ai/shared-notes") {
		t.Fatal("unexpected writable scope list")
	}
}

func TestAIAccountSwitchCancelsInFlightResponse(t *testing.T) {
	e := newTestEnv(t)
	started := make(chan struct{})
	cancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(5 * time.Second):
			w.Write([]byte(`{"Ok":true,"Profiles":["OLD ACCOUNT"]}`))
		}
	}))
	defer server.Close()
	owner, _ := aiRemoteUser(t, e, server.URL)
	done := make(chan string, 1)
	go func() {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api2/ai/profiles", nil))
		done <- rec.Body.String()
	}()
	<-started
	user, _ := e.db.GetUser(owner)
	user.IsActive = false
	if err := e.db.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("old account request not cancelled")
	}
	if body := <-done; strings.Contains(body, "OLD ACCOUNT") {
		t.Fatal("late old account result delivered")
	}
}

func TestAICancellationKeepsAccountCredentials(t *testing.T) {
	e := newTestEnv(t)
	received := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("Authorization")
		w.Write([]byte(`{"Ok":true}`))
	}))
	defer server.Close()
	owner, _ := aiRemoteUser(t, e, server.URL)
	old, _ := e.db.GetUser(owner)
	newUser := *old
	newUser.ID = utils.ObjectId()
	newUser.Token = "new-account-token"
	e.handler.trackAIRuns(old, []byte(`{"Run":{"id":"507f1f77bcf86cd799439090","status":"running"}}`))
	e.handler.trackAIRuns(&newUser, []byte(`{"Run":{"id":"507f1f77bcf86cd799439091","status":"running"}}`))
	e.handler.cancelAIAccount(old)
	select {
	case auth := <-received:
		if auth != "Bearer captured-ai-token" {
			t.Fatal("wrong cancellation credentials", auth)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing captured cancellation")
	}
	e.handler.aiMu.Lock()
	remaining := len(e.handler.aiRuns)
	e.handler.aiMu.Unlock()
	if remaining != 1 {
		t.Fatal("old account cancelled new account task")
	}
	e.handler.cancelAIRuns()
	select {
	case auth := <-received:
		if auth != "Bearer new-account-token" {
			t.Fatal("wrong new-account credentials", auth)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing final cancellation")
	}
}

func TestAIHandoffPathOnlyAllowsRead(t *testing.T) {
	path := "/api2/ai/sessions/" + utils.ObjectId() + "/handoff"
	if !allowedAIPath(http.MethodGet, path) || allowedAIPath(http.MethodPost, path) || allowedAIPath(http.MethodDelete, path) || allowedAIPath(http.MethodGet, "/api2/ai/profiles/"+utils.ObjectId()+"/handoff") {
		t.Fatal("invalid handoff method/resource whitelist")
	}
}
