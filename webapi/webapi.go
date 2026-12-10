package webapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/service"
)

const pageSize = 100

type Handler struct {
	aiMutationMu sync.RWMutex
	aiMu         sync.Mutex
	aiRuns       map[string]aiTrackedRun
	DB           *db.Database
	Files        *service.FileService
	Proxy        *ServerProxy
	Version      string
	Dist         fs.FS
	// OnLogin decides how to initialize a successfully authenticated remote
	// account. hasLocalCache is determined before any login-time sync runs.
	OnLogin       func(hasLocalCache bool) (any, error)
	OnBeforeLogin func()
	// OnSessionChanged prevents background jobs from outliving a local login
	// session. It is called for remote and explicitly local accounts.
	OnSessionChanged func(loggedIn bool)
	// OnSync / OnFullSync run a blocking incremental or full sync on behalf of
	// the SPA's account menu (/web/sync, /web/fullSync). The returned value is
	// written as the JSON response; a non-nil error becomes {Ok:false,Msg}.
	OnSync           func() (any, error)
	OnFullSync       func() (any, error)
	OnResetSync      func() (any, error)
	OnInitialSync    func() (any, error)
	OnCancelSync     func(uint64) map[string]interface{}
	OnSyncProgress   func() models.SyncProgress
	OnWaitForImage   func(context.Context, string)
	OnDownloadStatus func() models.DownloadStatus
	OnSharedDownload func()
	OnExportNote     func(filename, content, language string) (bool, error)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api2/mcp/") || strings.HasPrefix(r.URL.Path, "/api2/ai/") || strings.HasPrefix(r.URL.Path, "/api2/desktop/ai/") {
		r.Body = http.MaxBytesReader(w, r.Body, 2*1024*1024)
	}
	if r.Method == http.MethodGet && !isGetApiPath(r.URL.Path) {
		h.serveApp(w, r)
		return
	}

	if r.URL.Path == "/api2/desktop/exportFile" {
		r.Body = http.MaxBytesReader(w, r.Body, 180*1024*1024)
	}
	if err := r.ParseForm(); err != nil {
		h.writeJSON(w, map[string]any{"Ok": false, "Msg": "invalidForm"})
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var payload map[string]any
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			h.writeJSON(w, map[string]any{"Ok": false, "Msg": "invalidJSON"})
			return
		}
		// The shared SPA sends its API2 JSON header on bodyless GETs too.
		// Keep writes strict, and still reject malformed non-empty GET bodies.
		if len(raw) == 0 && r.Method == http.MethodGet {
			payload = map[string]any{}
		} else if json.Unmarshal(raw, &payload) != nil || payload == nil {
			h.writeJSON(w, map[string]any{"Ok": false, "Msg": "invalidJSON"})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if r.Form == nil {
			r.Form = make(url.Values)
		}
		for key, value := range payload {
			switch v := value.(type) {
			case []any:
				for i, item := range v {
					r.Form.Set(fmt.Sprintf("%s[%d]", key, i), fmt.Sprint(item))
				}
			default:
				r.Form.Set(key, fmt.Sprint(v))
			}
		}
	}

	if r.Method != http.MethodGet && localAIWritePath(r.URL.Path) {
		if !h.aiMutationMu.TryRLock() {
			h.fail(w, "aiOperationInProgress")
			return
		}
		defer h.aiMutationMu.RUnlock()
	}
	if h.route(w, r) {
		return
	}
	log.Printf("webapi: unhandled %s %s", r.Method, r.URL.Path)
	h.writeJSON(w, map[string]any{"Ok": false, "Msg": "notFound"})
}

// Serialize supported cache mutations with the AI approval check/request.
// Account changes and cancellation stay usable while a remote request waits.
func localAIWritePath(path string) bool {
	for _, prefix := range []string{"/api2/notebook/", "/api2/note/", "/api2/tag/", "/api2/trash/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	switch path {
	case "/api2/save", "/api2/web/save", "/api2/restore", "/api2/web/restore", "/api2/star", "/api2/web/star",
		"/api2/attachments/upload", "/api2/attachments/delete", "/api2/attach/uploadAttach", "/api2/attach/deleteAttach",
		"/api2/file/pasteImage", "/api2/noteContentHistory/restore", "/api2/shared/move":
		return true
	}
	return false
}

// isGetApiPath lists GET endpoints served by the handler; every other GET is an
// SPA route rendered via index.html fallback.
func isGetApiPath(path string) bool {
	for _, prefix := range []string{
		"/api2/ai/",
		"/api2/mcp/",
		"/api2/desktop/about",
		"/api2/bootstrap",
		"/api2/web/bootstrap",
		"/api2/web/sync",
		"/api2/web/fullSync",
		"/api2/web/resetSync",
		"/api2/web/syncProgress",
		"/api2/web/cancelSync",
		"/api2/web/downloadStatus",
		"/api2/captcha/",
		"/captcha/",
		"/api2/attach/download",
		"/api2/attachments/download",
		"/api2/file/getImage",
		"/api2/file/getAttach",
		"/api2/system/version",
		"/api2/user/getSyncState",
		"/api2/user/info",
		"/api2/groups",
		"/api2/web/groups",
		"/api2/notebook/getSyncNotebooks",
		"/api2/note/getSyncNotes",
		"/api2/note/getNoteContent",
		"/api2/note/getNote",
		"/api2/note/getHistories",
		"/api2/note/getHistoryContent",
		"/api2/tag/getSyncTags",
		"/api2/shared/",
		"/api2/logout",
	} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func (h *Handler) route(w http.ResponseWriter, r *http.Request) bool {
	path, method := r.URL.Path, r.Method
	if h.rejectSharedWrite(w, r, path) {
		return true
	}

	switch {
	case strings.HasPrefix(path, "/api2/ai/"), strings.HasPrefix(path, "/api2/mcp/"):
		h.aiForward(w, r)
	case path == "/api2/desktop/ai/prepare" && method == http.MethodPost:
		h.aiPrepare(w, r, false)
	case path == "/api2/desktop/ai/refresh" && method == http.MethodPost:
		h.aiPrepare(w, r, true)
	case path == "/api2/desktop/exportFile" && method == http.MethodPost:
		h.exportFile(w, r)
	case path == "/api2/desktop/attachments/retry" && method == http.MethodPost:
		h.retryAttachment(w, r)
	case path == "/api2/desktop/about" && method == http.MethodGet:
		h.writeJSON(w, DesktopAbout(h.Version))
	case path == "/api2/bootstrap" && method == http.MethodGet:
		h.bootstrap(w)
	case path == "/api2/notes":
		h.notes(w, r)
	case path == "/api2/star":
		h.star(w, r)
	case path == "/api2/document":
		h.document(w, r)
	case path == "/api2/save":
		h.save(w, r)
	case path == "/api2/restore":
		h.restore(w, r)
	case path == "/api2/attachments":
		h.getAttachs(w, r)
	case path == "/api2/attachments/upload":
		h.uploadAttach(w, r)
	case path == "/api2/attachments/delete":
		h.deleteAttach(w, r)
	case path == "/api2/attachments/download" && method == http.MethodGet:
		h.downloadAttach(w, r)
	case path == "/api2/avatar":
		h.routeProxied(w, r)
	case path == "/api2/web/bootstrap" && method == http.MethodGet:
		h.bootstrap(w)
	case path == "/api2/web/notes":
		h.notes(w, r)
	case path == "/api2/web/star":
		h.star(w, r)
	case path == "/api2/web/sync" && method == http.MethodPost:
		h.syncNow(w, h.OnSync)
	case path == "/api2/web/fullSync" && method == http.MethodPost:
		h.syncNow(w, h.OnFullSync)
	case path == "/api2/web/cancelSync" && method == http.MethodPost:
		if h.requireUser(w) == nil {
			return true
		}
		runID, err := strconv.ParseUint(h.form(r, "runId"), 10, 64)
		if err != nil || runID == 0 || h.OnCancelSync == nil {
			h.fail(w, "invalidRequest")
			return true
		}
		h.writeJSON(w, h.OnCancelSync(runID))
	case path == "/api2/web/syncProgress" && method == http.MethodGet:
		w.Header().Set("Cache-Control", "no-store")
		if h.requireUser(w) != nil {
			if h.OnSyncProgress == nil {
				h.writeJSON(w, models.SyncProgress{})
			} else {
				h.writeJSON(w, h.OnSyncProgress())
			}
		}
	case path == "/api2/web/resetSync" && method == http.MethodPost:
		if h.form(r, "initial") == "true" {
			h.syncNow(w, h.OnInitialSync)
			return true
		}
		if h.form(r, "confirm") != "true" {
			h.fail(w, "confirmationRequired")
			return true
		}
		h.syncNow(w, h.OnResetSync)
	case path == "/api2/web/downloadStatus" && method == http.MethodGet:
		w.Header().Set("Cache-Control", "no-store")
		if h.requireUser(w) != nil {
			if h.OnDownloadStatus == nil {
				h.writeJSON(w, models.DownloadStatus{})
			} else {
				h.writeJSON(w, h.OnDownloadStatus())
			}
		}
	case path == "/api2/web/logout" && method == http.MethodPost:
		h.logoutJSON(w, r)
	case path == "/api2/logout" && method == http.MethodPost:
		h.logoutJSON(w, r)
	case path == "/api2/web/document":
		h.document(w, r)
	case path == "/api2/shared/move" && method == http.MethodPost:
		h.moveSharedNote(w, r)
	case path == "/api2/share/listShareNotes":
		h.sharedNotes(w, r)
	case path == "/api2/web/save":
		h.save(w, r)
	case path == "/api2/web/restore":
		h.restore(w, r)
	case path == "/api2/notebook/addNotebook":
		h.addNotebook(w, r)
	case path == "/api2/notebook/private" && method == http.MethodPost:
		h.setPrivate(w, r, "notebook")
	case path == "/api2/note/private" && method == http.MethodPost:
		h.setPrivate(w, r, "note")
	case path == "/api2/notebook/updateNotebookTitle":
		h.renameNotebook(w, r)
	case path == "/api2/notebook/reorder" && method == http.MethodPost:
		h.reorderNotebooks(w, r)
	case path == "/api2/notebook/moveNotebook" && method == http.MethodPost:
		h.moveNotebook(w, r)
	case path == "/api2/trash/restoreNote" && method == http.MethodPost:
		h.restoreTrashNote(w, r)
	case path == "/api2/trash/empty" && method == http.MethodPost:
		h.emptyTrash(w, r)
	case (path == "/api2/notebook/restore" || path == "/api2/notebook/deleteTrash") && method == http.MethodPost:
		h.notebookTrashAction(w, r)
	case path == "/api2/notebook/deleteNotebook":
		h.deleteNotebook(w, r)
	case path == "/api2/note/deleteNote":
		h.deleteNote(w, r)
	case path == "/api2/note/deleteTrash":
		h.deleteTrashNote(w, r)
	case path == "/api2/note/moveNote":
		h.moveNote(w, r)
	case path == "/api2/note/copyNote":
		h.copyNote(w, r)
	case (path == "/api2/notebook/share" || path == "/api2/notebook/unshare" || path == "/api2/notebook/shareMembers" || path == "/api2/notebook/copyShared" || path == "/api2/notebook/cancelCopy" || path == "/api2/notebook/resumeCopy") && method == http.MethodPost:
		h.notebookSharing(w, r)
	case path == "/api2/note/copySharedNote":
		h.copySharedNote(w, r)
	case path == "/api2/noteContentHistory/restore" && method == http.MethodPost:
		h.restoreHistory(w, r)
	case path == "/api2/noteContentHistory/listHistories":
		h.listHistories(w, r)
	case path == "/api2/attach/getAttachs":
		h.getAttachs(w, r)
	case path == "/api2/attach/uploadAttach":
		h.uploadAttach(w, r)
	case path == "/api2/attach/deleteAttach":
		h.deleteAttach(w, r)
	case path == "/api2/attach/queueSharedDownload":
		h.queueSharedDownload(w, r)
	case path == "/api2/attach/download" && method == http.MethodGet:
		h.downloadAttach(w, r)
	case path == "/api2/file/pasteImage":
		h.pasteImage(w, r)
	case path == "/api2/file/getImage":
		h.serveImage(w, r)
	case path == "/api2/file/getAttach" && method == http.MethodGet:
		h.downloadAttach(w, r)
	case path == "/api2/auth/session":
		h.doLogin(w, r)
	case path == "/api2/auth/register":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"Ok": false, "Msg": "registrationDisabled"})
	case path == "/api2/logout" && method == http.MethodGet:
		h.logout(w, r)
	default:
		return h.routeProxied(w, r)
	}
	return true
}

func (h *Handler) serveApp(w http.ResponseWriter, r *http.Request) {
	if h.Dist == nil {
		http.NotFound(w, r)
		return
	}
	index, err := fs.ReadFile(h.Dist, "index.html")
	if err != nil {
		http.Error(w, "前端尚未构建，请运行 bash build-frontend.sh", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(index)
}

func (h *Handler) writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(body)
}

func (h *Handler) ok(w http.ResponseWriter) {
	h.writeJSON(w, map[string]any{"Ok": true})
}

func (h *Handler) fail(w http.ResponseWriter, msg string) {
	h.writeJSON(w, map[string]any{"Ok": false, "Msg": msg})
}

func (h *Handler) form(r *http.Request, key string) string {
	return strings.TrimSpace(r.FormValue(key))
}
