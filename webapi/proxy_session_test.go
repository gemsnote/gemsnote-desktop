package webapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/gemsnote/gemsnote/db"
	"github.com/gemsnote/gemsnote/models"
	"github.com/gemsnote/gemsnote/service"
	"github.com/gemsnote/gemsnote/utils"
)

func api2LoginResponse(userID string) string {
	return fmt.Sprintf(`{"Ok":true,"Token":"test-token","User":{"UserId":%q,"Username":"tester","Email":"tester@example.test","Logo":""},"Server":{"Name":"gemsnote","Version":"1.0.0","MinVersion":""}}`, userID)
}

func TestSystemVersionIsProxiedWithoutRemoteSession(t *testing.T) {
	var logins atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/system/version":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"server":"gemsnote","version":"2.0.0","app_version":"2.0.0","min_version":"1.1.0"}`))
		case "/api2/auth/login":
			logins.Add(1)
			w.Write([]byte(api2LoginResponse("admin")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	e := newTestEnv(t)
	e.db.SetConfig("host", server.URL)
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	status, body := e.get(t, "/api2/system/version")
	if status != http.StatusOK || string(body) != `{"server":"gemsnote","version":"2.0.0","app_version":"2.0.0","min_version":"1.1.0"}` {
		t.Fatalf("system version response: status=%d body=%s", status, body)
	}
	if logins.Load() != 0 {
		t.Fatalf("system version unexpectedly established a remote session: logins=%d", logins.Load())
	}
}

func TestSharedNotebooksUsesAndRenewsBearerToken(t *testing.T) {
	var logins atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/auth/login":
			logins.Add(1)
			w.Write([]byte(api2LoginResponse("admin")))
		case "/api2/system/version":
			w.Write([]byte(`{"server":"gemsnote","version":"1.0.0","min_version":""}`))
		case "/api2/web/bootstrap":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Write([]byte(`{"Ok":true,"User":null}`))
				return
			}
			w.Write([]byte(`{"Ok":true,"User":{"UserId":"admin"},"SharedNotebooks":{},"IsAdmin":true}`))
		}
	}))
	defer server.Close()

	database, err := db.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetConfig("host", server.URL)
	database.SetConfig("proxy:email", "admin")
	database.SetConfig("proxy:pwd", "secret")
	proxy := NewServerProxy(database, service.NewFileService(database))

	_, admin := proxy.SharedNotebooks(nil)
	if !admin || logins.Load() != 1 {
		t.Fatalf("initial session: admin=%v logins=%d", admin, logins.Load())
	}
	proxy.sessionOk = false
	proxy.token = ""
	_, admin = proxy.SharedNotebooks(nil)
	if !admin || logins.Load() != 2 {
		t.Fatalf("renewed session: admin=%v logins=%d", admin, logins.Load())
	}
}

func TestAccountGroupsUsesBearerToken(t *testing.T) {
	var tokenLogins atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/auth/login":
			tokenLogins.Add(1)
			w.Write([]byte(api2LoginResponse("user1")))
		case "/api2/system/version":
			w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
		case "/api2/groups":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
				return
			}
			w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	e := newTestEnv(t)
	e.db.SetConfig("host", server.URL)
	e.db.SetConfig("proxy:email", "tester")
	e.db.SetConfig("proxy:pwd", "secret")
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	_, body := e.get(t, "/api2/groups")
	if string(body) != "[]" || tokenLogins.Load() != 1 {
		t.Fatalf("account groups response=%s token logins=%d", body, tokenLogins.Load())
	}
}

func TestAccountUpdateUsesBearerAndPreservesJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/auth/login":
			w.Write([]byte(api2LoginResponse("user1")))
		case "/api2/system/version":
			w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
		case "/api2/user/updateUsername":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
				return
			}
			var payload struct {
				Username string
				Count    int
			}
			if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Username != "renamed" || payload.Count != 2 {
				w.Write([]byte(`{"Ok":false,"Msg":"badRequest"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"Ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	e := newTestEnv(t)
	e.db.SetConfig("host", server.URL)
	e.db.SetConfig("proxy:email", "tester")
	e.db.SetConfig("proxy:pwd", "secret")
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	req := httptest.NewRequest(http.MethodPost, "/api2/user/updateUsername", bytes.NewBufferString(`{"username":"renamed","count":2}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || rec.Body.String() != `{"Ok":true}` {
		t.Fatalf("account JSON forward: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUpdatePasswordCachesOnlyConfirmedRemoteChange(t *testing.T) {
	e := newTestEnv(t)
	userID, _ := e.login(t)
	var allow atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/auth/login":
			w.Write([]byte(api2LoginResponse(userID)))
		case "/api2/system/version":
			w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
		case "/api2/user/updatePwd":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
				return
			}
			if !allow.Load() {
				w.Write([]byte(`{"Ok":false,"Msg":"wrongPassword"}`))
				return
			}
			w.Write([]byte(`{"Ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	e.db.SetConfig("host", server.URL)
	e.db.SetConfig("proxy:email", "tester")
	e.db.SetConfig("proxy:pwd", "secret")
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	_, body := e.post(t, "/api2/user/updatePwd", url.Values{"oldPwd": {"wrong"}, "pwd": {"new-secret"}})
	if !bytes.Contains(body, []byte("wrongPassword")) {
		t.Fatalf("rejected password response: %s", body)
	}
	user, _ := e.db.GetUser(userID)
	if user.Pwd != utils.MD5WithSalt("secret", userID) {
		t.Fatalf("local password changed after remote rejection")
	}
	allow.Store(true)
	_, body = e.post(t, "/api2/user/updatePwd", url.Values{"oldPwd": {"secret"}, "pwd": {"new-secret"}})
	if !bytes.Contains(body, []byte(`"Ok":true`)) {
		t.Fatalf("accepted password response: %s", body)
	}
	user, _ = e.db.GetUser(userID)
	if user.Pwd != utils.MD5WithSalt("new-secret", userID) {
		t.Fatalf("local password not updated after remote acceptance")
	}
}

func TestAvatarUploadForwardsAjaxHeader(t *testing.T) {
	e := newTestEnv(t)
	userID, _ := e.login(t)
	var receivedUpload atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/auth/login":
			w.Write([]byte(api2LoginResponse(userID)))
		case "/api2/system/version":
			w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
		case "/api2/avatar":
			if r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
				w.Write([]byte(`{"Ok":false,"Msg":"invalidRequest"}`))
				return
			}
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
				return
			}
			if file, _, err := r.FormFile("file"); err == nil {
				file.Close()
				receivedUpload.Store(true)
			}
			w.Write([]byte(`{"Ok":true,"Id":"0123456789abcdef01234567"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	e.db.SetConfig("host", server.URL)
	e.db.SetConfig("proxy:email", "tester")
	e.db.SetConfig("proxy:pwd", "secret")
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("avatar image")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api2/avatar", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	var result struct {
		Ok bool
		Id string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !receivedUpload.Load() || !result.Ok || result.Id == "" || result.Id == "0123456789abcdef01234567" {
		t.Fatalf("avatar upload was not forwarded successfully: %s", rec.Body.String())
	}
	logo, _ := e.db.GetConfig("logo:" + userID)
	if logo != "/api2/file/getImage?fileId="+result.Id {
		t.Fatalf("uploaded avatar is not available from the local image route: %q", logo)
	}
}

func TestProfileAvatarUsesTokenAndCachesImage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/auth/login":
			w.Write([]byte(api2LoginResponse("user1")))
		case "/api2/system/version":
			w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
		case "/api2/user/info":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.Write([]byte(`{"Ok":false,"Msg":"NOTLOGIN"}`))
				return
			}
			w.Write([]byte(`{"UserId":"user1","Username":"tester","Logo":"public/upload/avatar.jpeg"}`))
		case "/public/upload/avatar.jpeg":
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write([]byte("image bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	database, err := db.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.InsertUser(&models.User{ID: "user1", Username: "tester", Host: server.URL, IsActive: true}); err != nil {
		t.Fatal(err)
	}
	database.SetCurrentUser("user1")
	database.SetConfig("host", server.URL)
	files := service.NewFileService(database)
	files.SetDataDir(t.TempDir())
	proxy := NewServerProxy(database, files)
	if ok, msg := proxy.LoginServer("tester", "secret"); !ok {
		t.Fatalf("login failed: %s", msg)
	}
	if !proxy.RefreshUserProfile() {
		t.Fatal("profile refresh failed")
	}
	logo, _ := database.GetConfig("logo:user1")
	if logo == "" || logo == "public/upload/avatar.jpeg" {
		t.Fatalf("avatar not cached locally: %q", logo)
	}
}

func TestRemoteLoginReportsWhetherAccountCacheExists(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		withCache, wantCache bool
		savedHost            string
	}{
		{name: "fresh account"},
		{name: "cached account", withCache: true, wantCache: true},
		{name: "cache with missing saved host is isolated", withCache: true, savedHost: "missing"},
		{name: "same remote user ID on another server is isolated", withCache: true, savedHost: "https://old-address.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authCalls, profileCalls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api2/auth/login":
					authCalls++
					w.Write([]byte(api2LoginResponse("user1")))
				case "/api2/system/version":
					w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
				case "/api2/user/info":
					profileCalls++
					w.Write([]byte(`{"UserId":"user1","Username":"tester"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			e := newTestEnv(t)
			if tc.withCache {
				host := server.URL
				if tc.savedHost != "" {
					host = tc.savedHost
				}
				if host == "missing" {
					host = ""
				}
				if err := e.db.InsertUser(&models.User{ID: "user1", Username: "previous-name", Host: host}); err != nil {
					t.Fatal(err)
				}
				if err := e.db.InsertNotebook(&models.Notebook{ID: "book1", NotebookID: "book1", UserID: "user1", Title: "Cached"}); err != nil {
					t.Fatal(err)
				}
			}
			proxy := NewServerProxy(e.db, e.handler.Files)
			proxy.SetHost(server.URL)
			e.handler.Proxy = proxy
			var hookCache bool
			var sessionLive bool
			e.handler.OnSessionChanged = func(live bool) { sessionLive = live }
			e.handler.OnLogin = func(hasLocalCache bool) (any, error) {
				hookCache = hasLocalCache
				return map[string]any{"SyncChoiceRequired": hasLocalCache}, nil
			}
			var result map[string]any
			e.postJSON(t, "/api2/auth/session", url.Values{"email": {"tester"}, "pwd": {"secret"}}, &result)
			if result["Ok"] != true || !sessionLive || hookCache != tc.wantCache || (result["SyncChoiceRequired"] == true) != tc.wantCache {
				t.Fatalf("login cache decision mismatch: result=%v sessionLive=%v hookCache=%v", result, sessionLive, hookCache)
			}
			if authCalls != 1 || profileCalls != 0 {
				t.Fatalf("login performed redundant requests: auth=%d profile=%d", authCalls, profileCalls)
			}
			active, err := e.db.GetActiveUser()
			if err != nil || active == nil {
				t.Fatalf("active account: %+v %v", active, err)
			}
			if paused, err := e.db.GetConfig("sync:paused:" + active.ID); err != nil || paused != "true" {
				t.Fatalf("auto sync must remain paused until the user decides: paused=%s err=%v", paused, err)
			}
			if tc.withCache && !tc.wantCache {
				if active.ID == "user1" || active.ServerUserID() != "user1" {
					t.Fatalf("remote account was not host-scoped: %+v", active)
				}
				if count, err := e.db.CountAllNotes(active.ID); err != nil || count != 0 {
					t.Fatalf("new server exposed previous cache: count=%d err=%v", count, err)
				}
				if books, err := e.db.GetNotebooks(active.ID); err != nil || len(books) != 0 {
					t.Fatalf("new server exposed previous notebooks: books=%+v err=%v", books, err)
				}
				old, err := e.db.GetUser("user1")
				if err != nil || old == nil || (old.Host != tc.savedHost && tc.savedHost != "missing") {
					t.Fatalf("previous account was overwritten: old=%+v err=%v", old, err)
				}
			}
		})
	}
}

func TestLoginCacheReadFailureDoesNotStartSync(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/auth/login" {
			t.Errorf("unexpected login-time request %s", r.URL.Path)
		}
		w.Write([]byte(api2LoginResponse("user1")))
	}))
	defer server.Close()
	e := newTestEnv(t)
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	e.handler.Proxy.SetHost(server.URL)
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a cache/schema read error only inside the test's memory DB.
	if _, err := tx.Exec("DROP TABLE images"); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	e.handler.OnLogin = func(bool) (any, error) {
		t.Error("failed cache detection must not call the initial-sync hook")
		return nil, nil
	}
	var result map[string]any
	e.postJSON(t, "/api2/auth/session", url.Values{"email": {"tester"}, "pwd": {"secret"}}, &result)
	if result["Ok"] != false || result["Msg"] == "" {
		t.Fatalf("cache read failure was ignored: %v", result)
	}
	if user, err := e.db.GetActiveUser(); err != nil || user != nil {
		t.Fatalf("failed login exposed an active account: %+v, %v", user, err)
	}
}

func TestProfileRefreshAcceptsDefaultOrMissingAvatar(t *testing.T) {
	for _, avatar := range []string{"/images/blog/default_avatar.png", "/missing/avatar.png"} {
		t.Run(avatar, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api2/auth/login":
					w.Write([]byte(api2LoginResponse("user1")))
				case "/api2/system/version":
					w.Write([]byte(`{"server":"gemsnote","version":"1.0.0"}`))
				case "/api2/user/info":
					w.Write([]byte(`{"UserId":"user1","Username":"tester","Logo":"` + avatar + `"}`))
				case "/images/blog/default_avatar.png":
					w.Header().Set("Content-Type", "image/png")
					w.Write([]byte("image bytes"))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			database, err := db.NewInMemory()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if err := database.InsertUser(&models.User{ID: "user1", Username: "tester", Host: server.URL, IsActive: true}); err != nil {
				t.Fatal(err)
			}
			database.SetCurrentUser("user1")
			database.SetConfig("host", server.URL)
			files := service.NewFileService(database)
			files.SetDataDir(t.TempDir())
			proxy := NewServerProxy(database, files)
			if ok, msg := proxy.LoginServer("tester", "secret"); !ok {
				t.Fatalf("login failed: %s", msg)
			}
			if !proxy.RefreshUserProfile() {
				t.Fatal("valid profile was rejected because its avatar could not be cached")
			}
		})
	}
}

func TestLoginStopsOldSessionBeforeChangingServer(t *testing.T) {
	e := newTestEnv(t)
	userID, _ := e.login(t)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("old server was contacted after account switch")
		http.NotFound(w, r)
	}))
	defer old.Close()
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api2/auth/login" {
			w.Write([]byte(api2LoginResponse(userID)))
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("new session token was not used")
		}
		w.Write([]byte(`{"Ok":true}`))
	}))
	defer next.Close()
	e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
	e.handler.Proxy.SetHost(old.URL)
	e.db.UpdateUserHost(userID, old.URL)
	stopped := false
	e.handler.OnBeforeLogin = func() {
		host, _ := e.db.GetConfig("host")
		if host != old.URL {
			t.Error("server changed before old sync writers stopped")
		}
		stopped = true
	}
	e.handler.OnSessionChanged = func(live bool) {
		if !live || !stopped {
			t.Error("new session resumed before old workers stopped")
		}
		active, _ := e.db.GetActiveUser()
		if active == nil || active.Host != next.URL || active.Token != "test-token" {
			t.Error("new session adopted stale credentials")
		}
	}
	var result map[string]any
	e.postJSON(t, "/api2/auth/session", url.Values{"host": {next.URL}, "email": {"tester"}, "pwd": {"secret"}}, &result)
	if result["Ok"] != true {
		t.Fatal(result)
	}
	if _, _, _, err := e.handler.Proxy.call(http.MethodGet, "/api2/user/info", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGroupMemberIdentityIsForwardedUnchanged(t *testing.T) {
	for _, identity := range []string{"alice", "member@example.test", "abcdef0123456789abcdef01"} {
		t.Run(identity, func(t *testing.T) {
			var forwarded bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api2/auth/login":
					w.Write([]byte(api2LoginResponse("user1")))
				case "/api2/system/version":
					w.Write([]byte(`{"server":"gemsnote","version":"1.1.0"}`))
				case "/api2/member/group/addUser":
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-token" {
						t.Error("missing POST/Bearer authentication")
					}
					if err := r.ParseForm(); err != nil {
						t.Fatal(err)
					}
					if r.Form.Get("email") != identity || r.Form.Get("groupId") != "server-group" {
						t.Errorf("unexpected group payload: %v", r.Form)
					}
					forwarded = true
					w.Write([]byte(`{"Ok":true}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			e := newTestEnv(t)
			e.db.SetConfig("host", server.URL)
			e.db.SetConfig("proxy:email", "tester")
			e.db.SetConfig("proxy:pwd", "secret")
			e.handler.Proxy = NewServerProxy(e.db, e.handler.Files)
			_, body := e.post(t, "/api2/member/group/addUser", url.Values{"groupId": {"server-group"}, "email": {identity}})
			if !forwarded || string(body) != `{"Ok":true}` {
				t.Fatalf("forwarded=%v response=%s", forwarded, body)
			}
		})
	}
}
