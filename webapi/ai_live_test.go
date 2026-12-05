package webapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gemsnote/gemsnote/api"
	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/service"
	personalsync "github.com/gemsnote/gemsnote/sync"
	"github.com/gemsnote/gemsnote/utils"
)

// This test is driven by the server's disposable test-ai.py fixture. It never
// opens the user's cache, reads credentials from disk, or calls a real model.
func TestAILiveServerBridgeAndSQLite(t *testing.T) {
	manifestPath := os.Getenv("GEMSNOTE_AI_LIVE_MANIFEST")
	if os.Getenv("GEMSNOTE_AI_E2E") != "1" || manifestPath == "" {
		t.Skip("requires the disposable server AI fixture")
	}
	if runtime.GOOS != "linux" {
		t.Skip("isolated XDG/browser fixture currently targets Linux")
	}
	var fixture struct {
		Base, Token, UserID, NoteID, RichNoteID, InitialContent, ModelURL, APIStyle, ModelID, Reasoning, MCPServiceID string
		Browser                                                                                                       bool
	}
	file, err := os.Open(manifestPath)
	if err != nil {
		t.Fatal("cannot open disposable fixture manifest")
	}
	err = json.NewDecoder(io.LimitReader(file, 16384)).Decode(&fixture)
	file.Close()
	base, baseErr := url.Parse(fixture.Base)
	model, modelErr := url.Parse(fixture.ModelURL)
	if (fixture.APIStyle != "openai-chat" && fixture.APIStyle != "anthropic-messages") || err != nil || baseErr != nil || modelErr != nil || base.Scheme != "http" || model.Scheme != "http" || base.Hostname() != "127.0.0.1" || model.Hostname() != "127.0.0.1" || base.User != nil || model.User != nil || fixture.Token == "" || !aiObjectID.MatchString(fixture.NoteID) || !strings.HasPrefix(fixture.InitialContent, "# DESKTOP_AI_LIVE_") {
		t.Fatal("refusing a non-isolated AI fixture")
	}
	ctx, stop := context.WithTimeout(context.Background(), 150*time.Second)
	defer stop()
	client := &http.Client{Timeout: 30 * time.Second}
	jsonCall := func(origin, token, path, method string, body any) (int, map[string]any) {
		t.Helper()
		var encoded []byte
		if body != nil {
			var e error
			encoded, e = json.Marshal(body)
			if e != nil {
				t.Fatal(e)
			}
		}
		r, e := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(encoded))
		if e != nil {
			t.Fatal("cannot create fixture request")
		}
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		response, e := client.Do(r)
		if e != nil {
			t.Fatalf("fixture request failed at %s", path)
		}
		defer response.Body.Close()
		var value map[string]any
		if json.NewDecoder(io.LimitReader(response.Body, 4*1024*1024)).Decode(&value) != nil {
			t.Fatalf("non-JSON fixture response at %s", path)
		}
		return response.StatusCode, value
	}
	remoteDocument := func() map[string]any {
		_, value := jsonCall(fixture.Base, fixture.Token, "/api2/document", http.MethodPost, map[string]any{"noteId": fixture.NoteID})
		return value
	}
	initial := remoteDocument()
	initialNote, ok := initial["Note"].(map[string]any)
	if !ok || initial["Content"] != fixture.InitialContent || initialNote["UserId"] != fixture.UserID {
		t.Fatal("fixture note does not belong to the isolated test")
	}

	cache := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(cache, "config"))
	database, err := db.New(filepath.Join(cache, "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	files := service.NewFileService(database)
	proxy := NewServerProxy(database, files)
	syncer := personalsync.NewSyncService(database, api.NewClient())
	syncer.SetContext(ctx)
	defer syncer.StopBackgroundDownloads()
	var syncMu sync.Mutex
	handler := &Handler{DB: database, Files: files, Proxy: proxy, Version: api.ClientVersion}
	handler.OnSync = func() (any, error) {
		syncMu.Lock()
		defer syncMu.Unlock()
		_, e := syncer.IncrSync()
		return map[string]any{"Ok": e == nil}, e
	}
	handler.OnLogin = func(bool) (any, error) { return map[string]any{"ResetSyncRequired": true}, nil }
	dist := filepath.Join("..", "frontend", "dist")
	if fixture.Browser {
		if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
			t.Fatal("build the shared Desktop frontend before live UI validation")
		}
		handler.Dist = os.DirFS(dist)
	}
	// Wails serves embedded assets before dispatching requests to Handler.
	// Reproduce that layer for a normal browser without launching a user's app.
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fixture.Browser && !strings.HasPrefix(r.URL.Path, "/api2/") {
			if info, e := fs.Stat(handler.Dist, strings.TrimPrefix(r.URL.Path, "/")); e == nil && !info.IsDir() {
				http.FileServer(http.FS(handler.Dist)).ServeHTTP(w, r)
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer bridge.Close()
	bridgeCall := func(path, method string, body any) map[string]any {
		t.Helper()
		status, value := jsonCall(bridge.URL, "", path, method, body)
		if status != 200 || value["Ok"] == false {
			t.Fatalf("bridge rejected %s: status=%d code=%v", path, status, value["Msg"])
		}
		return value
	}
	bridgeCall("/api2/auth/session", http.MethodPost, map[string]any{"email": "ai-other", "pwd": "fixture-password", "host": fixture.Base})
	active, err := database.GetActiveUser()
	if err != nil || active == nil || active.ServerUserID() != fixture.UserID {
		t.Fatal("bridge adopted the wrong remote identity")
	}
	if fixture.MCPServiceID != "" {
		services := bridgeCall("/api2/mcp/services", http.MethodGet, nil)["Services"].([]any)
		var definition map[string]any
		for _, v := range services {
			item := v.(map[string]any)["service"].(map[string]any)
			if item["id"] == fixture.MCPServiceID {
				definition = item
				break
			}
		}
		if definition == nil {
			t.Fatal("live MCP definition missing")
		}
		bridgeCall("/api2/mcp/services/"+fixture.MCPServiceID+"/connection", http.MethodPut, map[string]any{"enabled": true, "version": definition["version"]})
		tools := bridgeCall("/api2/mcp/tools", http.MethodPost, map[string]any{"serviceIds": []string{fixture.MCPServiceID}})["Tools"].([]any)
		tool := tools[0].(map[string]any)
		payload, _ := json.Marshal(map[string]any{"id": utils.ObjectId(), "serviceId": fixture.MCPServiceID, "tool": tool["name"], "revision": tool["revision"], "arguments": map[string]string{"text": "Desktop live MCP"}})
		events := make(chan AIStreamEvent, 4)
		cancel, e := handler.NativeMCPCall(ctx, string(payload), func(event AIStreamEvent) { events <- event })
		if e != nil {
			t.Fatal(e)
		}
		defer cancel()
		select {
		case event := <-events:
			if event.Type != "result" || !strings.Contains(string(event.Data), "synthetic response") {
				t.Fatal("live native MCP failed", event.Type)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("live native MCP timed out")
		}
		t.Log("MCP live Desktop: account enable, discovery and native call through the real API2 gateway passed")
	}
	// Fresh caches may reuse remote IDs. Seed valid distinct mappings to prove
	// the real bridge/sync preserve an existing local identity instead of
	// accidentally relying on local IDs always equalling server IDs.
	mappedBook, mappedNote := utils.ObjectId(), utils.ObjectId()
	if err = database.InsertNotebook(&models.Notebook{ID: utils.ObjectId(), NotebookID: mappedBook, ServerNotebookID: initialNote["NotebookId"].(string), UserID: active.ID, Title: "Stale fixture book", Usn: -1}); err != nil {
		t.Fatal(err)
	}
	if err = database.InsertNote(&models.Note{ID: utils.ObjectId(), NoteID: mappedNote, ServerNoteID: fixture.NoteID, NotebookID: mappedBook, UserID: active.ID, Title: "Stale fixture note", IsMarkdown: true, Usn: -1}); err != nil {
		t.Fatal(err)
	}
	if _, err = syncer.FreshSync(); err != nil {
		t.Fatal("initial real sync failed", err)
	}
	local, err := database.GetNoteByServerID(fixture.NoteID)
	if err != nil || local == nil || local.NoteID == fixture.NoteID || local.Content != fixture.InitialContent {
		t.Fatal("real sync did not preserve distinct local/server IDs and body", err)
	}
	localID := local.NoteID
	profile := bridgeCall("/api2/ai/profiles", http.MethodPost, map[string]any{"label": "Desktop live profile", "apiStyle": fixture.APIStyle, "model": fixture.ModelID, "baseUrl": fixture.ModelURL + "/v1", "reasoning": fixture.Reasoning, "contextLimit": 32768, "default": true, "apiKey": "fixture-model-key"})["Profile"].(map[string]any)
	bridgeCall("/api2/save", http.MethodPost, map[string]any{"noteId": localID, "notebookId": local.NotebookID, "title": "Desktop local edit", "content": "# Dirty desktop body", "tags": "desktop-live", "isMarkdown": true})
	if remoteDocument()["Content"] != fixture.InitialContent {
		t.Fatal("local save unexpectedly bypassed sync")
	}
	prepared := bridgeCall("/api2/desktop/ai/prepare", http.MethodPost, map[string]any{"noteId": localID})
	if prepared["noteId"] != fixture.NoteID || prepared["localNoteId"] != localID || remoteDocument()["Content"] != "# Dirty desktop body" {
		t.Fatal("AI preparation did not upload and map local data")
	}
	session := bridgeCall("/api2/ai/sessions", http.MethodPost, map[string]any{"noteId": prepared["noteId"], "profileId": profile["id"], "profileVersion": profile["version"], "scope": map[string]any{"notebookIds": []string{}, "includeContent": false}})["Session"].(map[string]any)
	start := func(message string) map[string]any {
		t.Helper()
		ready := bridgeCall("/api2/desktop/ai/prepare", http.MethodPost, map[string]any{"noteId": localID})
		value := bridgeCall("/api2/ai/sessions/"+session["id"].(string)+"/runs", http.MethodPost, map[string]any{"requestId": utils.ObjectId(), "message": message, "usn": ready["usn"], "includeContent": true})
		run := value["Run"].(map[string]any)
		deadline := time.Now().Add(25 * time.Second)
		for time.Now().Before(deadline) {
			run = bridgeCall("/api2/ai/runs/"+run["id"].(string), http.MethodGet, nil)["Run"].(map[string]any)
			if run["status"] == "awaiting_approval" || message == "CONTINUE_HANDOFF_FIXTURE" && run["status"] == "completed" || message == "WAIT_FIXTURE" && run["status"] == "running" {
				return run
			}
			if run["status"] == "failed" || run["status"] == "cancelled" {
				t.Fatalf("live AI run ended: %v %v", run["status"], run["error"])
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatal("live AI run did not reach its expected state")
		return nil
	}
	run := start("Review the uploaded desktop note")
	bridgeCall("/api2/save", http.MethodPost, map[string]any{"noteId": localID, "notebookId": local.NotebookID, "title": "Desktop local edit", "content": "# Local edit while proposal waits", "tags": "desktop-live", "isMarkdown": true})
	_, rejected := jsonCall(bridge.URL, "", "/api2/ai/runs/"+run["id"].(string)+"/approve", http.MethodPost, map[string]any{"digest": run["proposalDigest"]})
	if rejected["Ok"] != false || rejected["Msg"] != "aiNoteChanged" || remoteDocument()["Content"] != "# Dirty desktop body" {
		t.Fatal("approval overwrote local dirty data")
	}
	bridgeCall("/api2/ai/runs/"+run["id"].(string)+"/reject", http.MethodPost, map[string]any{})
	run = start("Review the new uploaded desktop note")
	path := "/api2/ai/runs/" + run["id"].(string) + "/approve"
	approved := bridgeCall(path, http.MethodPost, map[string]any{"digest": run["proposalDigest"]})["Run"].(map[string]any)
	replayed := bridgeCall(path, http.MethodPost, map[string]any{"digest": run["proposalDigest"]})["Run"].(map[string]any)
	if approved["resultUsn"] != replayed["resultUsn"] {
		t.Fatal("approval replay created another version")
	}
	bridgeCall("/api2/desktop/ai/refresh", http.MethodPost, map[string]any{"noteId": localID, "resultNoteId": fixture.NoteID, "resultUsn": approved["resultUsn"]})
	local, err = database.GetNote(localID)
	if err != nil || local.Content != "# AI HTTP body" || local.Title != "AI HTTP title" || local.IsDirty || local.ContentIsDirty || !local.BlockExternalMedia {
		t.Fatal("approved body/version/policy did not return to SQLite", err)
	}
	// The same production bridge must preserve rich HTML and format in SQLite.
	richLocal, e := database.GetNoteByServerID(fixture.RichNoteID)
	if e != nil || richLocal == nil || richLocal.IsMarkdown {
		t.Fatal("rich fixture not synchronized", e)
	}
	originalRich := richLocal.Content
	previousID, previousSession := localID, session
	localID = richLocal.NoteID
	session = bridgeCall("/api2/ai/sessions", http.MethodPost, map[string]any{"noteId": fixture.RichNoteID, "profileId": profile["id"], "profileVersion": profile["version"]})["Session"].(map[string]any)
	richRun := start("RICH_HTTP_FIXTURE")
	if len(richRun["proposal"].(map[string]any)["richTextChanges"].([]any)) != 2 {
		t.Fatal("rich changes lost in bridge")
	}
	richApproved := bridgeCall("/api2/ai/runs/"+richRun["id"].(string)+"/approve", http.MethodPost, map[string]any{"digest": richRun["proposalDigest"]})["Run"].(map[string]any)
	bridgeCall("/api2/desktop/ai/refresh", http.MethodPost, map[string]any{"noteId": localID, "resultNoteId": fixture.RichNoteID, "resultUsn": richApproved["resultUsn"]})
	richLocal, e = database.GetNote(localID)
	expectedRich := strings.Replace(originalRich, "Original rich text", "Reviewed &lt;literal&gt; &amp; text", 1) + "<p>Appended paragraph</p>"
	if e != nil || richLocal.Content != expectedRich || richLocal.IsMarkdown || !richLocal.BlockExternalMedia || richLocal.IsDirty || richLocal.ContentIsDirty {
		t.Fatal("rich cache refresh changed source/format/policy", e)
	}
	localID, session = previousID, previousSession
	if fixture.Browser {
		command := exec.CommandContext(ctx, "node", filepath.Join("..", "tests", "ai-live.mjs"))
		command.Env = append(os.Environ(), "GEMSNOTE_AI_DESKTOP_BASE="+bridge.URL, "GEMSNOTE_AI_DESKTOP_LOCAL_NOTE="+localID, "GEMSNOTE_AI_DESKTOP_REMOTE_NOTE="+fixture.NoteID, "GEMSNOTE_AI_DESKTOP_SERVER="+fixture.Base, "GEMSNOTE_AI_DESKTOP_TOKEN="+fixture.Token)
		command.Stdout, command.Stderr = os.Stdout, os.Stderr
		if err = command.Run(); err != nil {
			t.Fatal("real Desktop bridge/browser validation failed")
		}
	}
	// Carry only a reviewed summary across a different native protocol.
	handoffStyle, handoffReasoning := "anthropic-messages", "off"
	if fixture.APIStyle == "anthropic-messages" {
		handoffStyle, handoffReasoning = "openai-chat", "default"
	}
	handoffProfile := bridgeCall("/api2/ai/profiles", http.MethodPost, map[string]any{"label": "Desktop handoff target", "apiStyle": handoffStyle, "model": "handoff-fixture", "baseUrl": fixture.ModelURL + "/v1", "reasoning": handoffReasoning, "contextLimit": 32768, "apiKey": "fixture-model-key"})["Profile"].(map[string]any)
	draft := bridgeCall("/api2/ai/sessions/"+session["id"].(string)+"/handoff", http.MethodGet, nil)["Handoff"].(map[string]any)
	carrySession := bridgeCall("/api2/ai/sessions", http.MethodPost, map[string]any{"noteId": fixture.NoteID, "profileId": handoffProfile["id"], "profileVersion": handoffProfile["version"], "scope": draft["scope"], "handoff": map[string]any{"sourceSessionId": session["id"], "digest": draft["digest"], "text": "USER_CONFIRMED_HANDOFF_HTTP", "requestId": utils.ObjectId()}})["Session"].(map[string]any)
	if carrySession["handoff"].(map[string]any)["includeContent"] != true {
		t.Fatal("bridge lost handoff source body grant")
	}
	oldSession := session
	session = carrySession
	carriedRun := start("CONTINUE_HANDOFF_FIXTURE")
	if carriedRun["answer"] != "HANDOFF_CONFIRMED" {
		t.Fatal("cross-protocol handoff failed")
	}
	session = oldSession
	// Switching account cancels tracked old runs using the captured old token.
	run = start("WAIT_FIXTURE")
	streamRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, bridge.URL+"/api2/ai/runs/"+run["id"].(string)+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	streamRequest.Header.Set("Content-Type", "application/json")
	stream, err := client.Do(streamRequest)
	if err != nil || stream.StatusCode != http.StatusOK || !strings.Contains(stream.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal("live bridge SSE did not open")
	}
	defer stream.Body.Close()
	ended := make(chan struct{}, 1)
	go func() { io.Copy(io.Discard, io.LimitReader(stream.Body, 4*1024*1024)); ended <- struct{}{} }()
	bridgeCall("/api2/auth/session", http.MethodPost, map[string]any{"email": "admin", "pwd": "gemsnote", "host": fixture.Base})
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("old-account SSE survived account switch")
	}
	current, _ := database.GetActiveUser()
	if current == nil || current.ID == active.ID {
		t.Fatal("local identity did not change on login")
	}
	_, oldDocument := jsonCall(bridge.URL, "", "/api2/document", http.MethodPost, map[string]any{"noteId": localID})
	if oldDocument["Ok"] != false {
		t.Fatal("new account could read old local note")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, value := jsonCall(fixture.Base, fixture.Token, "/api2/ai/runs/"+run["id"].(string), http.MethodGet, nil)
		if value["Run"].(map[string]any)["status"] == "cancelled" {
			t.Log("real bridge login, SQLite, dirty upload/approval guard, approved refresh, account cancellation and old SSE termination passed")
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("old-account task was not cancelled")
}
