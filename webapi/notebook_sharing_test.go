package webapi

import (
	"encoding/json"
	"github.com/gemsnote/gemsnote/utils"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNotebookSharingBridgeTranslatesOwnedIDs(t *testing.T) {
	e := newTestEnv(t)
	_, local := e.login(t)
	e.db.SetConfig("host", "https://example.test")
	book, _ := e.db.GetNotebook(local)
	book.ServerNotebookID = utils.ObjectId()
	book.LocalIsNew = false
	e.db.InsertNotebook(book)
	proxy := NewServerProxy(e.db, e.handler.Files)
	proxy.sessionOk = true
	e.handler.Proxy = proxy
	source, target := utils.ObjectId(), utils.ObjectId()
	for _, action := range []string{"share", "shareMembers", "unshare", "copyShared"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			proxy.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api2/bootstrap" || r.URL.Path == "/api2/web/bootstrap" {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}
				calls++
				if r.URL.Path != "/api2/notebook/"+action || r.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("wrong route %s", r.URL.Path)
				}
				var body map[string]any
				json.NewDecoder(r.Body).Decode(&body)
				if action == "copyShared" {
					if body["notebookId"] != source || body["parentNotebookId"] != book.ServerNotebookID || body["targetId"] != target || body["copyMode"] != "update" || body["usn"] != float64(7) {
						t.Fatalf("copy IDs or policy changed: %v", body)
					}
				} else if body["notebookId"] != book.ServerNotebookID {
					t.Fatalf("local ID leaked: %v", body)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"Ok":true,"Users":[]}`))}, nil
			})}
			payload := map[string]any{"notebookId": local}
			if action == "copyShared" {
				payload = map[string]any{"notebookId": source, "parentNotebookId": local, "copyMode": "update", "targetId": target, "usn": 7}
			}
			raw, _ := json.Marshal(payload)
			req := httptest.NewRequest("POST", "/api2/notebook/"+action, strings.NewReader(string(raw)))
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			e.handler.ServeHTTP(response, req)
			var result map[string]any
			json.Unmarshal(response.Body.Bytes(), &result)
			if result["Ok"] != true || calls != 1 {
				t.Fatalf("failed: %s calls=%d", response.Body.String(), calls)
			}
		})
	}
}

func TestCopySharedNoteForwardsPolicyAndServerFailure(t *testing.T) {
	e := newTestEnv(t)
	uid, bid := e.login(t)
	user, _ := e.db.GetUser(uid)
	user.Host = "https://example.test"
	e.db.InsertUser(user)
	e.db.SetConfig("host", user.Host)
	book, _ := e.db.GetNotebook(bid)
	book.ServerNotebookID = utils.ObjectId()
	book.LocalIsNew = false
	e.db.InsertNotebook(book)
	proxy := NewServerProxy(e.db, e.handler.Files)
	proxy.sessionOk = true
	e.handler.Proxy = proxy
	proxy.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.ParseForm()
		if r.Form.Get("notebookId") != book.ServerNotebookID || r.Form.Get("copyMode") != "update" || r.Form.Get("targetId") != "remote-target" || r.Form.Get("usn") != "7" {
			t.Fatalf("lost policy: %v", r.Form)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"Ok":false,"Msg":"conflict"}`))}, nil
	})}
	var result map[string]any
	e.postJSON(t, "/api2/note/copySharedNote", url.Values{"notebookId": {bid}, "copyMode": {"update"}, "targetId": {"remote-target"}, "usn": {"7"}}, &result)
	if result["Msg"] != "conflict" {
		t.Fatalf("server error hidden: %v", result)
	}
}

func TestNotebookCopyDoesNotSyncIncompleteBatches(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	e.db.SetConfig("host", "https://example.test")
	proxy := NewServerProxy(e.db, e.handler.Files)
	proxy.sessionOk = true
	e.handler.Proxy = proxy
	proxy.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api2/notebook/copyShared" {
			t.Fatalf("unnecessary request for incomplete batch: %s", r.URL.Path)
		}
		var payload map[string]any
		json.NewDecoder(r.Body).Decode(&payload)
		if payload["copyId"] != "job" || payload["batchSize"] != float64(100) {
			t.Fatalf("lost batch identity: %v", payload)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"Ok":true,"Complete":false,"CopyId":"job","CopiedNotes":100,"TotalNotes":1101}`))}, nil
	})}
	e.handler.OnSync = func() (any, error) { t.Fatal("sync ran before notebook copy completed"); return nil, nil }
	req := httptest.NewRequest("POST", "/api2/notebook/copyShared", strings.NewReader(`{"notebookId":"source","ownerId":"owner","copyId":"job","batchSize":100}`))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	e.handler.ServeHTTP(response, req)
	var result map[string]any
	json.Unmarshal(response.Body.Bytes(), &result)
	if result["Complete"] != false || result["CopiedNotes"] != float64(100) {
		t.Fatal("batch progress lost", response.Body.String())
	}
}

func TestNotebookCopyControlsDoNotSyncOrBootstrap(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	e.db.SetConfig("host", "https://example.test")
	proxy := NewServerProxy(e.db, e.handler.Files)
	proxy.sessionOk = true
	e.handler.Proxy = proxy
	e.handler.OnSync = func() (any, error) { t.Fatal("control request triggered sync"); return nil, nil }
	for _, action := range []string{"cancelCopy", "resumeCopy"} {
		calls := 0
		proxy.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Path != "/api2/notebook/"+action {
				t.Fatalf("unexpected request %s", r.URL.Path)
			}
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if len(body) != 1 || body["copyId"] != "job" {
				t.Fatalf("control identity changed: %v", body)
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"Ok":true,"CopyId":"job","Cancelled":true,"CopiedNotes":1,"TotalNotes":2,"Complete":false}`))}, nil
		})}
		req := httptest.NewRequest("POST", "/api2/notebook/"+action, strings.NewReader(`{"copyId":"job"}`))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		e.handler.ServeHTTP(response, req)
		if calls != 1 || !strings.Contains(response.Body.String(), `"Cancelled":true`) {
			t.Fatalf("control response lost %s", response.Body.String())
		}
	}
}
