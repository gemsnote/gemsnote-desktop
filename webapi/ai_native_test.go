package webapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gemsnote/gemsnote/utils"
)

func TestNativeAIFrameValidation(t *testing.T) {
	data := "event: status\ndata: {\"status\":\"running\"}\n\nid: 1-0\r\nevent: delta\r\ndata: {\"text\":\"世界😀\"}\r\n\r\nevent: end\ndata: {}\n\n"
	events := []AIStreamEvent{}
	if err := readNativeAIEvents(strings.NewReader(data), func(e AIStreamEvent) error { events = append(events, e); return nil }); err != nil || len(events) != 3 || events[0].Type != "status" || events[1].ID != "1-0" || !strings.Contains(string(events[1].Data), "世界😀") {
		t.Fatal("native SSE lost UTF-8/frame boundaries", err)
	}
	for _, bad := range []string{"event: delta\ndata: {}", "event: delta\ndata: invalid\n\n", "event: arbitrary\ndata: {}\n\n", "id: token=secret\nevent: delta\ndata: {}\n\n", strings.Repeat(":comment\r\n", 450000)} {
		if readNativeAIEvents(strings.NewReader(bad), func(AIStreamEvent) error { return nil }) == nil {
			t.Fatal("malformed or oversized native SSE accepted")
		}
	}
}

func TestNativeClientProxyStreamsAndCancelsOnAccountSwitch(t *testing.T) {
	e := newTestEnv(t)
	started, stopped := make(chan struct{}, 1), make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/ai/proxy" || r.Method != "POST" || r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Authorization") == "" {
			t.Error("invalid proxy request")
		}
		var payload map[string]any
		if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["conversationId"] != "fixture" {
			t.Error("proxy changed JSON body")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: delta\ndata: {\"text\":\"partial\"}\n\n")
		w.(http.Flusher).Flush()
		started <- struct{}{}
		<-r.Context().Done()
		stopped <- struct{}{}
	}))
	defer server.Close()
	uid, _ := aiRemoteUser(t, e, server.URL)
	events := make(chan AIStreamEvent, 8)
	cancel, err := e.handler.NativeAIProxy(context.Background(), `{"conversationId":"fixture","messages":[]}`, func(event AIStreamEvent) { events <- event })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	select {
	case event := <-events:
		if event.Type != "delta" {
			t.Fatal(event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy buffered streaming output")
	}
	<-started
	u, _ := e.db.GetUser(uid)
	u.Token = "renewed"
	e.db.UpdateUser(u)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy survived account change")
	}
	select {
	case event := <-events:
		if event.Type != "transportEnd" {
			t.Fatal(event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("native proxy never completed")
	}
}

func TestNativeClientProxyAcceptsFinalResultAfterHeartbeat(t *testing.T) {
	e := newTestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keep-alive\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "event: result\ndata: {\"message\":{\"role\":\"assistant\",\"content\":\"complete\"}}\n\n")
	}))
	defer server.Close()
	aiRemoteUser(t, e, server.URL)
	events := make(chan AIStreamEvent, 4)
	cancel, err := e.handler.NativeAIProxy(context.Background(), `{"messages":[]}`, func(event AIStreamEvent) { events <- event })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	select {
	case event := <-events:
		if event.Type != "result" || !strings.Contains(string(event.Data), "complete") {
			t.Fatal(event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing proxy result")
	}
}
func TestNativeAIStreamsBeforeEOFAndCancelsOnAccountChange(t *testing.T) {
	e := newTestEnv(t)
	requested := make(chan struct{}, 1)
	disconnected := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/ai/runs/507f1f77bcf86cd799439011/events" || r.URL.Query().Get("cursor") != "0-0" || r.URL.Query().Has("token") || r.Header.Get("Authorization") == "" {
			t.Error("native stream borrowed an invalid request")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: 1-0\nevent: delta\ndata: {\"text\":\"partial\"}\n\n")
		w.(http.Flusher).Flush()
		requested <- struct{}{}
		<-r.Context().Done()
		disconnected <- struct{}{}
	}))
	defer server.Close()
	owner, _ := aiRemoteUser(t, e, server.URL)
	events := make(chan AIStreamEvent, 8)
	cancel, err := e.handler.NativeAIStream(context.Background(), "507f1f77bcf86cd799439011", "0-0", func(event AIStreamEvent) { events <- event })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	select {
	case event := <-events:
		if event.Type != "delta" || string(event.Data) != `{"text":"partial"}` {
			t.Fatal("native stream did not forward partial text")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("native stream buffered until EOF")
	}
	<-requested
	next, err := e.db.GetUser(owner)
	if err != nil {
		t.Fatal(err)
	}
	next.Token = "next-token"
	next.Host = "http://127.0.0.1:1"
	if err = e.db.UpdateUser(next); err != nil {
		t.Fatal(err)
	}
	select {
	case <-disconnected:
	case <-time.After(2 * time.Second):
		t.Fatal("account switch left native request running")
	}
	select {
	case event := <-events:
		if event.Type != "transportEnd" {
			t.Fatal("old account data survived switch")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("native stream failed to terminate")
	}
}
func TestNativeAIProviderErrorsAreSanitized(t *testing.T) {
	e := newTestEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		fmt.Fprint(w, `{"Msg":"raw secret token=private"}`)
	}))
	defer server.Close()
	aiRemoteUser(t, e, server.URL)
	events := make(chan AIStreamEvent, 4)
	cancel, err := e.handler.NativeAIStream(context.Background(), utils.ObjectId(), "0-0", func(event AIStreamEvent) { events <- event })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	select {
	case event := <-events:
		var data map[string]string
		json.Unmarshal(event.Data, &data)
		if event.Type != "error" || data["code"] != "aiEventsUnavailable" || strings.Contains(string(event.Data), "private") {
			t.Fatal("raw native error escaped")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("native error did not reach client")
	}
	if _, err = e.handler.NativeAIStream(context.Background(), utils.ObjectId(), "bad?token=secret", func(AIStreamEvent) {}); err == nil {
		t.Fatal("native cursor accepted injected query")
	}
}
