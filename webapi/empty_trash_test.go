package webapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmptyTrashConfirmationAndSyncOrder(t *testing.T) {
	for _, tc := range []struct {
		name, body           string
		syncFail, serverFail bool
		syncs, calls         int
		ok                   bool
	}{
		{"unconfirmed", `{"confirmed":false}`, false, false, 0, 0, false},
		{"missing confirmation", `{}`, false, false, 0, 0, false},
		{"wrong confirmation type", `{"confirmed":"true"}`, false, false, 0, 0, false},
		{"upload failure", `{"confirmed":true}`, true, false, 1, 0, false},
		{"server failure", `{"confirmed":true}`, false, true, 1, 1, false},
		{"confirmed", `{"confirmed":true}`, false, false, 2, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEnv(t)
			e.login(t)
			e.db.SetConfig("host", "https://example.test")
			proxy := NewServerProxy(e.db, e.handler.Files)
			proxy.sessionOk = true
			e.handler.Proxy = proxy
			syncs, calls := 0, 0
			e.handler.OnSync = func() (any, error) {
				syncs++
				if tc.syncFail {
					return nil, fmt.Errorf("offline")
				}
				return nil, nil
			}
			proxy.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "POST" || r.URL.Path != "/api2/trash/empty" || syncs != 1 {
					t.Fatal("incorrect sync/request order", r.URL.Path, syncs)
				}
				var p map[string]any
				json.NewDecoder(r.Body).Decode(&p)
				if len(p) != 1 || p["confirmed"] != true {
					t.Fatal("confirmation missing", p)
				}
				body := `{"Ok":true,"DeletedNotes":3,"DeletedNotebooks":2}`
				if tc.serverFail {
					body = `{"Ok":false,"Msg":"saveFailed"}`
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			// A GET can never invoke the clearing hook.
			response := httptest.NewRecorder()
			e.handler.ServeHTTP(response, httptest.NewRequest("GET", "/api2/trash/empty", nil))
			if calls != 0 || syncs != 0 {
				t.Fatal("GET mutated trash")
			}
			req := httptest.NewRequest("POST", "/api2/trash/empty", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			response = httptest.NewRecorder()
			e.handler.ServeHTTP(response, req)
			var result struct{ Ok bool }
			json.Unmarshal(response.Body.Bytes(), &result)
			if result.Ok != tc.ok || syncs != tc.syncs || calls != tc.calls {
				t.Fatal("unexpected clear result", response.Body.String(), syncs, calls)
			}
		})
	}
}
