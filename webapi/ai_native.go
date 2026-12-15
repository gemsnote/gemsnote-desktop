package webapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var aiEventCursor = regexp.MustCompile(`^[0-9]{1,20}-[0-9]{1,20}$`)
var errAIStream = errors.New("aiEventsUnavailable")

type AIStreamEvent struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Save full session snapshots through Wails bindings instead of relying on
// the WebView's custom-scheme request body.
func (h *Handler) NativeSaveAIClientSession(ctx context.Context, payload string, emit func(AIStreamEvent)) (context.CancelFunc, error) {
	if len(payload) == 0 || len(payload) > 9<<20 || emit == nil {
		return nil, errors.New("aiInvalidTask")
	}
	user := h.activeUser()
	if user == nil || user.IsLocal || user.Token == "" {
		return nil, errors.New("NOTLOGIN")
	}
	base, err := url.Parse(user.Host)
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, errors.New("aiUnavailable")
	}
	operation, cancel := h.aiAccountContext((&http.Request{}).WithContext(ctx), user)
	go func() {
		defer cancel()
		defer emit(AIStreamEvent{Type: "transportEnd", Data: json.RawMessage(`{}`)})
		send := func(kind string, data json.RawMessage) {
			if operation.Err() == nil && h.sameAIAccount(user) {
				emit(AIStreamEvent{Type: kind, Data: data})
			}
		}
		fail := func(code string) {
			raw, _ := json.Marshal(map[string]string{"code": code})
			send("error", raw)
		}
		body, msg := h.aiClientSessionBody(user, []byte(payload))
		if msg != "" {
			fail(msg)
			return
		}
		if operation.Err() != nil || !h.sameAIAccount(user) {
			return
		}
		response, err := h.aiRemote(operation, user, http.MethodPost, "/api2/ai/client-sessions", "", body)
		if err != nil {
			fail("aiUnavailable")
			return
		}
		defer response.Body.Close()
		var result struct {
			OK  bool   `json:"Ok"`
			Msg string `json:"Msg"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&result) != nil {
			fail("aiUnavailable")
			return
		}
		if response.StatusCode != http.StatusOK || !result.OK {
			switch result.Msg {
			case "NOTLOGIN", "invalidJSON", "aiInvalidClientSession", "aiUnavailable", "aiOperationFailed":
				fail(result.Msg)
			default:
				fail("aiUnavailable")
			}
			return
		}
		send("result", json.RawMessage(`{"Ok":true}`))
	}()
	return cancel, nil
}

// Native WebKit buffers custom-scheme fetch bodies. Read the same authenticated
// API2 SSE in Go and publish its neutral events through the Wails runtime.
// Capture the account before starting the goroutine; never borrow later login
// credentials or put them in a URL/event payload.
func (h *Handler) NativeAIStream(ctx context.Context, id, cursor string, emit func(AIStreamEvent)) (context.CancelFunc, error) {
	if !aiObjectID.MatchString(id) || !aiEventCursor.MatchString(cursor) || emit == nil {
		return nil, errors.New("aiInvalidTask")
	}
	user := h.activeUser()
	if user == nil || user.IsLocal || user.Token == "" {
		return nil, errors.New("NOTLOGIN")
	}
	request := (&http.Request{}).WithContext(ctx)
	streamCtx, cancel := h.aiAccountContext(request, user)
	go func() {
		defer cancel()
		defer emit(AIStreamEvent{Type: "transportEnd", Data: json.RawMessage(`{}`)})
		send := func(event AIStreamEvent) error {
			if streamCtx.Err() != nil || !h.sameAIAccount(user) {
				return context.Canceled
			}
			if event.Type == "snapshot" {
				h.trackAIRuns(user, append(append([]byte(`{"Run":`), event.Data...), '}'))
			}
			emit(event)
			return nil
		}
		fail := func(code string) {
			raw, _ := json.Marshal(map[string]string{"code": code})
			_ = send(AIStreamEvent{Type: "error", Data: raw})
		}
		response, err := h.aiRemote(streamCtx, user, http.MethodGet, "/api2/ai/runs/"+id+"/events", url.Values{"cursor": []string{cursor}}.Encode(), nil)
		if err != nil {
			if streamCtx.Err() == nil {
				fail("aiEventsUnavailable")
			}
			return
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			var body struct{ Msg string }
			if json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&body) != nil {
				fail("aiEventsUnavailable")
				return
			}
			switch body.Msg {
			case "NOTLOGIN", "aiTaskNotFound", "aiEventsExpired", "aiTaskLimit", "aiEventsUnavailable", "aiUnavailable", "aiContextChanged":
				fail(body.Msg)
			default:
				fail("aiEventsUnavailable")
			}
			return
		}
		if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			fail("aiEventsUnavailable")
			return
		}
		if err = readNativeAIEvents(response.Body, send); err != nil && streamCtx.Err() == nil {
			fail("aiEventsUnavailable")
		}
	}()
	return cancel, nil
}

// NativeAIProxy streams one client-agent model round through Wails events.
// It executes no note tools; those remain local bridge requests after consent.
func (h *Handler) NativeAIProxy(ctx context.Context, payload string, emit func(AIStreamEvent)) (context.CancelFunc, error) {
	if len(payload) == 0 || len(payload) > 2*1024*1024 || !json.Valid([]byte(payload)) || emit == nil {
		return nil, errors.New("aiInvalidTask")
	}
	user := h.activeUser()
	if user == nil || user.IsLocal || user.Token == "" {
		return nil, errors.New("NOTLOGIN")
	}
	streamCtx, cancel := h.aiAccountContext((&http.Request{}).WithContext(ctx), user)
	go func() {
		defer cancel()
		defer emit(AIStreamEvent{Type: "transportEnd", Data: json.RawMessage(`{}`)})
		send := func(event AIStreamEvent) error {
			if streamCtx.Err() != nil || !h.sameAIAccount(user) {
				return context.Canceled
			}
			emit(event)
			return nil
		}
		fail := func(code string) {
			raw, _ := json.Marshal(map[string]string{"code": code})
			_ = send(AIStreamEvent{Type: "error", Data: raw})
		}
		response, err := h.aiRemote(streamCtx, user, http.MethodPost, "/api2/ai/proxy", "", []byte(payload))
		if err != nil {
			if streamCtx.Err() == nil {
				fail("aiProviderUnavailable")
			}
			return
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			if response.StatusCode == http.StatusUnauthorized {
				fail("NOTLOGIN")
				return
			}
			var result struct{ Msg string }
			_ = json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&result)
			switch result.Msg {
			case "aiTaskLimit", "aiDailyQuotaExceeded", "aiConcurrencyExceeded", "aiRoundQuotaExceeded", "aiContextCapacityExceeded", "aiCompactionFailed", "aiProfileConflict", "aiInvalidProfile", "aiContextTooLarge", "aiUnavailable", "aiProviderUnavailable", "NOTLOGIN":
				fail(result.Msg)
			default:
				fail("aiProviderUnavailable")
			}
			return
		}
		if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			fail("aiInvalidProviderResponse")
			return
		}
		if err = readNativeAIEvents(response.Body, send); err != nil && streamCtx.Err() == nil {
			fail("aiEventsUnavailable")
		}
	}()
	return cancel, nil
}
func readNativeAIEvents(reader io.Reader, emit func(AIStreamEvent) error) error {
	const limit = 4 * 1024 * 1024
	limited := &io.LimitedReader{R: reader, N: limit + 1}
	scan := bufio.NewScanner(limited)
	scan.Buffer(make([]byte, 8192), limit+1)
	event := AIStreamEvent{}
	data := []string{}
	total := 0
	for scan.Scan() {
		line := scan.Text()
		total += len(line) + 1
		if total > limit {
			return errAIStream
		}
		if line == "" {
			if len(data) > 0 {
				event.Data = json.RawMessage(strings.Join(data, "\n"))
				if !json.Valid(event.Data) {
					return errAIStream
				}
				switch event.Type {
				case "status", "delta", "tool", "snapshot", "end", "error", "result":
				default:
					return errAIStream
				}
				if event.ID != "" && !aiEventCursor.MatchString(event.ID) {
					return errAIStream
				}
				if err := emit(event); err != nil {
					return err
				}
			}
			event = AIStreamEvent{}
			data = nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			event.ID = value
		case "event":
			event.Type = value
		case "data":
			data = append(data, value)
		}
	}
	if scan.Err() != nil || limited.N == 0 || len(data) > 0 {
		return errAIStream
	}
	return nil
}
