package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSyncAuthenticationErrorsAreTypedAndNotRetried(t *testing.T) {
	for _, status := range []int{200, 401} {
		for _, operation := range []string{"state", "list", "body", "batch", "write"} {
			t.Run(http.StatusText(status)+"/"+operation, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.WriteHeader(status)
					w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
				}))
				defer server.Close()
				client := NewClient()
				client.SetHost(server.URL)
				client.SetToken("expired")
				var err error
				switch operation {
				case "state":
					_, err = client.GetLastSyncState()
				case "list":
					_, err = client.GetSyncNotes(0, 50)
				case "body":
					_, err = client.GetNoteContent("note")
				case "batch":
					_, err = client.GetNoteContents([]string{"note"})
				case "write":
					_, err = client.post("note/updateNote", map[string]string{"NoteId": "note"}, nil)
				}
				if !errors.Is(err, ErrNotLoggedIn) || calls.Load() != 1 {
					t.Fatalf("err=%v calls=%d", err, calls.Load())
				}
			})
		}
	}
}

func TestPermissionAndNetworkFailuresDoNotExpireLogin(t *testing.T) {
	for _, status := range []int{403, 404, 429, 500, 503} {
		if err := authenticationError(status, []byte(`{"Ok":false,"Msg":"noAuth"}`)); err != nil {
			t.Fatal(status, err)
		}
	}
}
