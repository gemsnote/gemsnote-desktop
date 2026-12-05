package webapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gemsnote/gemsnote/utils"
)

func TestMCPBridgeAllowlistAndCapturedIdentity(t *testing.T) {
	e := newTestEnv(t)
	id := utils.ObjectId()
	requests := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") == "" || r.URL.RawQuery != "" {
			t.Error("missing captured token or query forwarded")
		}
		if r.Method == http.MethodPut {
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"credential":"test-only"`) {
				t.Error("JSON credential modified")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"Ok":true,"Services":[]}`)
	}))
	defer remote.Close()
	aiRemoteUser(t, e, remote.URL)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api2/mcp/services", ""}, {"POST", "/api2/mcp/tools", `{}`}, {"PUT", "/api2/mcp/services/" + id + "/connection", `{"credential":"test-only","enabled":true,"version":1}`}, {"DELETE", "/api2/mcp/services/" + id + "/credential", `{}`}, {"GET", "/api2/mcp/calls/" + id, ""}, {"POST", "/api2/mcp/calls/" + id + "/cancel", `{}`},
	} {
		r := httptest.NewRequest(tc.method, tc.path+"?token=untrusted&userId=other", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), `"Ok":true`) {
			t.Fatalf("%s: %s", tc.path, w.Body.String())
		}
	}
	if requests != 6 {
		t.Fatal("wrong number of remote requests", requests)
	}
	for _, path := range []string{"/api2/mcp/services/" + id + "/cancel", "/api2/mcp/calls/" + id + "/credential", "/api2/mcp/calls/not-an-id", "/api2/mcp/../admin/mcp/services"} {
		if allowedMCPPath(http.MethodPost, path) {
			t.Fatal("unsafe path accepted", path)
		}
	}
	if allowedMCPPath(http.MethodGet, "/api2/admin/mcp/services") {
		t.Fatal("admin endpoint allowed")
	}
}

func TestMCPCancelUsesOriginalAccount(t *testing.T) {
	e := newTestEnv(t)
	id := utils.ObjectId()
	started := make(chan struct{})
	cancelled := make(chan string, 1)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			cancelled <- r.Header.Get("Authorization")
			io.WriteString(w, `{"Ok":true}`)
			return
		}
		io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	}))
	defer remote.Close()
	aiRemoteUser(t, e, remote.URL)
	user := e.handler.activeUser()
	ctx, cancel := context.WithCancel(context.Background())
	body, _ := json.Marshal(map[string]any{"id": id})
	r := httptest.NewRequest("POST", "/api2/mcp/calls", strings.NewReader(string(body))).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); e.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("call did not start")
	}
	cancel()
	select {
	case token := <-cancelled:
		if token != "Bearer "+user.Token {
			t.Error("wrong cancellation identity")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cancel not forwarded")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("call did not stop")
	}
}

func TestNativeMCPResultAndAccountCancellation(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(map[bool]string{false: "result", true: "account-switch"}[revoke], func(t *testing.T) {
			e := newTestEnv(t)
			id := utils.ObjectId()
			started := make(chan struct{}, 1)
			cancelled := make(chan string, 1)
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/cancel") {
					cancelled <- r.Header.Get("Authorization")
					io.WriteString(w, `{"Ok":true}`)
					return
				}
				io.Copy(io.Discard, r.Body)
				started <- struct{}{}
				if revoke {
					<-r.Context().Done()
					return
				}
				io.WriteString(w, `{"Ok":true,"Call":{"status":"completed","result":{"text":"native result"}}}`)
			}))
			defer remote.Close()
			owner, _ := aiRemoteUser(t, e, remote.URL)
			user, _ := e.db.GetUser(owner)
			events := make(chan AIStreamEvent, 4)
			payload, _ := json.Marshal(map[string]string{"id": id})
			cancel, err := e.handler.NativeMCPCall(context.Background(), string(payload), func(event AIStreamEvent) { events <- event })
			if err != nil {
				t.Fatal(err)
			}
			defer cancel()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("native call did not start")
			}
			if revoke {
				original := user.Token
				user.Token = "changed"
				if err := e.db.UpdateUser(user); err != nil {
					t.Fatal(err)
				}
				select {
				case token := <-cancelled:
					if token != "Bearer "+original {
						t.Fatal("cancel borrowed next credential")
					}
				case <-time.After(3 * time.Second):
					t.Fatal("account switch did not cancel MCP")
				}
			}
			select {
			case event := <-events:
				if revoke && event.Type != "transportEnd" {
					t.Fatal("late account data emitted", event.Type)
				}
				if !revoke && (event.Type != "result" || !strings.Contains(string(event.Data), "native result")) {
					t.Fatal("missing native result")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("native call did not finish")
			}
		})
	}
}
