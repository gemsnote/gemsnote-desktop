package main

import (
	"context"
	"sync"

	"github.com/gemsnote/gemsnote/webapi"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

type nativeAIStream struct{ cancel context.CancelFunc }
type nativeAIStreams struct {
	mu      sync.Mutex
	handler *webapi.Handler
	active  map[string]*nativeAIStream
}

func (a *App) StartAIStream(id, cursor, streamID string) map[string]any {
	return a.startNativeAIStream(streamID, func(ctx context.Context, emit func(webapi.AIStreamEvent)) (context.CancelFunc, error) {
		return a.nativeAI.handler.NativeAIStream(ctx, id, cursor, emit)
	})
}

func (a *App) StartAIProxy(payload, streamID string) map[string]any {
	return a.startNativeAIStream(streamID, func(ctx context.Context, emit func(webapi.AIStreamEvent)) (context.CancelFunc, error) {
		return a.nativeAI.handler.NativeAIProxy(ctx, payload, emit)
	})
}

func (a *App) StartAIClientSessionSave(payload, streamID string) map[string]any {
	return a.startNativeAIStream(streamID, func(ctx context.Context, emit func(webapi.AIStreamEvent)) (context.CancelFunc, error) {
		return a.nativeAI.handler.NativeSaveAIClientSession(ctx, payload, emit)
	})
}

func (a *App) StartMCPCall(payload, streamID string) map[string]any {
	return a.startNativeAIStream(streamID, func(ctx context.Context, emit func(webapi.AIStreamEvent)) (context.CancelFunc, error) {
		return a.nativeAI.handler.NativeMCPCall(ctx, payload, emit)
	})
}

func (a *App) startNativeAIStream(streamID string, start func(context.Context, func(webapi.AIStreamEvent)) (context.CancelFunc, error)) map[string]any {
	if a.ctx == nil || a.nativeAI.handler == nil {
		return map[string]any{"Ok": false, "Msg": "aiUnavailable"}
	}
	if !validNativeAIID(streamID) {
		return map[string]any{"Ok": false, "Msg": "aiInvalidTask"}
	}
	ctx, cancel := context.WithCancel(a.ctx)
	entry := &nativeAIStream{cancel: cancel}
	a.nativeAI.mu.Lock()
	if a.nativeAI.active == nil {
		a.nativeAI.active = map[string]*nativeAIStream{}
	}
	if a.nativeAI.active[streamID] != nil {
		a.nativeAI.mu.Unlock()
		cancel()
		return map[string]any{"Ok": false, "Msg": "aiInvalidTask"}
	}
	a.nativeAI.active[streamID] = entry
	a.nativeAI.mu.Unlock()
	_, err := start(ctx, func(event webapi.AIStreamEvent) {
		a.nativeAI.mu.Lock()
		current := a.nativeAI.active[streamID] == entry && ctx.Err() == nil
		if event.Type == "transportEnd" && a.nativeAI.active[streamID] == entry {
			delete(a.nativeAI.active, streamID)
		}
		a.nativeAI.mu.Unlock()
		if current {
			runtime.EventsEmit(a.ctx, "gemsnote-ai-stream:"+streamID, event)
		}
		if event.Type == "transportEnd" {
			cancel()
		}
	})
	if err != nil {
		a.CancelAIStream(streamID)
		code := err.Error()
		if code != "NOTLOGIN" && code != "aiInvalidTask" {
			code = "aiUnavailable"
		}
		return map[string]any{"Ok": false, "Msg": code}
	}
	return map[string]any{"Ok": true}
}
func validNativeAIID(id string) bool {
	if len(id) != 24 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
func (a *App) CancelAIStream(streamID string) {
	a.nativeAI.mu.Lock()
	entry := a.nativeAI.active[streamID]
	delete(a.nativeAI.active, streamID)
	a.nativeAI.mu.Unlock()
	if entry != nil {
		entry.cancel()
	}
}
func (a *App) stopNativeAIStreams() {
	a.nativeAI.mu.Lock()
	active := a.nativeAI.active
	a.nativeAI.active = nil
	a.nativeAI.mu.Unlock()
	for _, entry := range active {
		entry.cancel()
	}
}
