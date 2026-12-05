package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gemsnote/gemsnote/models"
)

var mcpResource = regexp.MustCompile(`^/api2/mcp/(services|calls)/[a-fA-F0-9]{24}(?:/(connection|credential|cancel))?$`)

// Only account operations and single tool calls cross the native bridge.
// Global administrator endpoints, arbitrary URLs and query credentials do not.
func allowedMCPPath(method, path string) bool {
	if path == "/api2/mcp/services" {
		return method == http.MethodGet
	}
	if path == "/api2/mcp/tools" || path == "/api2/mcp/calls" {
		return method == http.MethodPost
	}
	match := mcpResource.FindStringSubmatch(path)
	if match == nil {
		return false
	}
	// Keep the resource and suffix coupled; calls/credential is never valid.

	switch match[1] + "/" + match[2] {
	case "services/connection":
		return method == http.MethodPut
	case "services/credential":
		return method == http.MethodDelete
	case "calls/":
		return method == http.MethodGet
	case "calls/cancel":
		return method == http.MethodPost
	}
	return false
}

func (h *Handler) cancelCapturedMCP(user models.User, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	response, err := h.aiRemote(ctx, &user, http.MethodPost, "/api2/mcp/calls/"+id+"/cancel", "", []byte(`{}`))
	if err == nil {
		response.Body.Close()
	}
}

// Native cancellation does not depend on WebKit cancelling a custom-scheme
// fetch. Reuse the bounded Wails event lifecycle, with one captured account.
func (h *Handler) NativeMCPCall(ctx context.Context, payload string, emit func(AIStreamEvent)) (context.CancelFunc, error) {
	var call struct {
		ID string `json:"id"`
	}
	if len(payload) > 1<<20 || json.Unmarshal([]byte(payload), &call) != nil || !aiObjectID.MatchString(call.ID) || emit == nil {
		return nil, errors.New("aiInvalidTask")
	}
	user := h.activeUser()
	if user == nil || user.IsLocal || user.Token == "" {
		return nil, errors.New("NOTLOGIN")
	}
	operation, cancel := h.aiAccountContext((&http.Request{}).WithContext(ctx), user)
	go func() {
		defer cancel()
		defer emit(AIStreamEvent{Type: "transportEnd", Data: json.RawMessage(`{}`)})
		stop := context.AfterFunc(operation, func() { h.cancelCapturedMCP(*user, call.ID) })
		defer func() {
			if operation.Err() == nil {
				stop()
			}
		}()
		fail := func(code string) {
			if operation.Err() == nil && h.sameAIAccount(user) {
				raw, _ := json.Marshal(map[string]string{"code": code})
				emit(AIStreamEvent{Type: "error", Data: raw})
			}
		}
		response, err := h.aiRemote(operation, user, http.MethodPost, "/api2/mcp/calls", "", []byte(payload))
		if err != nil {
			fail("mcpRemoteUnavailable")
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
		if err != nil || len(body) > 1<<20 || !json.Valid(body) {
			fail("mcpRemoteUnavailable")
			return
		}
		if operation.Err() != nil || !h.sameAIAccount(user) {
			return
		}
		if response.StatusCode != http.StatusOK {
			var result struct{ Msg string }
			json.Unmarshal(body, &result)
			if result.Msg != "NOTLOGIN" && !strings.HasPrefix(result.Msg, "mcp") {
				result.Msg = "mcpRemoteUnavailable"
			}
			fail(result.Msg)
			return
		}
		emit(AIStreamEvent{Type: "result", Data: body})
	}()
	return cancel, nil
}
