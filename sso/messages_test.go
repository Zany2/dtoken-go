package sso

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// messageTestHTTP connects a sender to one in-memory Gin receiver. messageTestHTTP 将发送端连接到指定的内存 Gin 接收端。
func messageTestHTTP(t *testing.T, host string, router *gin.Engine) *http.Client {
	t.Helper()
	return &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.Host != host || r.URL.RawQuery != "" || r.Method != http.MethodPost {
			t.Fatalf("unexpected message target %s %s", r.Method, r.URL)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Result(), nil
	})}
}

// TestProfileDeployments covers mapped subjects, live grants and explicit offline synchronization. TestProfileDeployments 覆盖账号映射、有效授权及显式离线同步。
func TestProfileDeployments(t *testing.T) {
	for _, tc := range []struct {
		mode             Deployment
		lightweightStore bool
	}{{DeploymentSharedCookie, false}, {DeploymentSharedStore, false}, {DeploymentSharedStore, true}, {DeploymentHTTP, false}} {
		mode := tc.mode
		name := string(mode)
		if tc.lightweightStore {
			name += "-uuid"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			store := NewMemoryStorage()
			server := NewServer(WithStorage(store))
			defer server.Close()
			cookie := CookieOptions{SecretKey: "center-cookie"}
			newCenter := NewCenterOptions
			if mode == DeploymentSharedCookie {
				cookie = CookieOptions{Domain: "example.com"}
			} else if tc.lightweightStore {
				newCenter, cookie = NewSharedStoreCenterOptions, CookieOptions{}
			}
			opts, err := newCenter(SessionBackendOptions{Storage: store}, cookie)
			if err != nil {
				t.Fatal(err)
			}
			app := Application{ClientID: "orders", SecretKey: "orders-key", ClientSecret: "orders-secret", Deployment: mode}
			host := "orders.test"
			if mode == DeploymentSharedCookie {
				host = "orders.example.com"
			}
			origin := "https://" + host
			app.CallbackURL, app.MessageURL = origin+"/callback", origin+"/events"
			if mode == DeploymentSharedCookie {
				app.Origin, app.CallbackURL = origin, ""
			}
			if mode == DeploymentHTTP {
				app.LogoutCallbackURL = origin + "/notify"
			}
			registration, err := app.Registration()
			if err != nil {
				t.Fatal(err)
			}
			opts.Clients[app.ClientID] = registration
			router := gin.New()
			opts.MessageHTTPClient = messageTestHTTP(t, host, router)
			loads, allowed := 0, true
			opts.AuthorizationPolicy = func(_ context.Context, r AuthorizationRequest) (AuthorizationDecision, error) {
				if r.LoginID != "alice" || r.Phase != AuthorizationInspect || r.Deployment != mode {
					t.Fatalf("unexpected policy input: %+v", r)
				}
				return AuthorizationDecision{Allowed: allowed}, nil
			}
			opts.LoadUser = func(_ context.Context, id, subject string) (map[string]any, error) {
				loads++
				if id != app.ClientID || subject != "alice" {
					t.Fatalf("unexpected user %s/%s", id, subject)
				}
				return map[string]any{"version": int64(9007199254740993)}, nil
			}
			center, err := NewHTTPServerChecked(server, opts)
			if err != nil {
				t.Fatal(err)
			}
			local := NewMemoryStorage()
			options := ApplicationOptions{
				Storage: local, ServerURL: "https://login.example.com",
				Cookie: CookieOptions{SecretKey: "local"}, StateCookie: CookieOptions{SecretKey: "state"},
				HTTPClient: messageTestHTTP(t, "login.example.com", center.Handler()),
			}
			switch mode {
			case DeploymentSharedCookie:
				options.Sessions, options.Cookie = opts.Sessions, opts.Cookie
			case DeploymentSharedStore:
				options.Sessions = opts.Sessions
				exchange := DefaultExchangeOptions()
				if tc.lightweightStore {
					options.Cookie = CookieOptions{}
					exchange.ReplayProtection = opts.ReplayProtection
				}
				options.ExchangeService, err = NewExchangeService(server, exchange)
				if err != nil {
					t.Fatal(err)
				}
			}
			browser, err := app.NewBrowserClient(options)
			if err != nil {
				t.Fatal(err)
			}
			var synced UserProfile
			var syncErr error
			receivers := &ClientMessages{SyncUser: func(_ context.Context, p UserProfile) error {
				synced = p
				return syncErr
			}}
			if err := browser.RegisterRoutes(router, BrowserRoutes{Messages: receivers}); err != nil {
				t.Fatal(err)
			}
			login, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
			if err != nil {
				t.Fatal(err)
			}
			terminal := login
			grant := &SessionGrant{ClientID: app.ClientID, CenterID: "alice", CenterSessionID: login.CenterSessionID, Independent: mode == DeploymentHTTP}
			if mode != DeploymentSharedCookie && !tc.lightweightStore {
				subject := "alice"
				if mode == DeploymentHTTP {
					subject = "mapped-local-account"
				}
				terminal, err = browser.shared.Sessions.Create(ctx, SessionCreate{ClientID: app.ClientID, LoginID: subject, Grant: grant})
				if err != nil {
					t.Fatal(err)
				}
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, origin+"/", nil)
			if _, err := browser.CurrentUser(c); !errors.Is(err, ErrSessionRevoked) {
				t.Fatalf("missing login: %v", err)
			}
			if usesSharedTokens(browser.shared.Sessions) {
				c.Request.AddCookie(&http.Cookie{Name: browser.shared.Cookie.Name, Value: terminal.Token})
			} else {
				c.Request.AddCookie(sharedTestCookie(browser.shared.Cookie, terminal.Token))
			}
			if mode == DeploymentHTTP {
				if _, err := browser.CurrentUser(c); !errors.Is(err, ErrAuthorizationDenied) || loads != 0 {
					t.Fatalf("missing independent application binding: %v", err)
				}
				if _, err := server.registerClientSession(ctx, "alice", app.ClientID, app.LogoutCallbackURL, grant, 0); err != nil {
					t.Fatal(err)
				}
			}
			profile, err := browser.CurrentUser(c)
			if err != nil || profile.CenterID != "alice" || profile.Attributes["version"] != json.Number("9007199254740993") || loads != 1 || synced.CenterID != "" {
				t.Fatalf("profile: %+v, %v", profile, err)
			}
			allowed = false
			_, err = browser.CurrentUser(c)
			var failure *MessageError
			if !errors.Is(err, ErrAuthorizationDenied) || !errors.As(err, &failure) || failure.StatusCode != 403 || failure.Code != 403 || loads != 1 {
				t.Fatalf("remote policy denial: %v", err)
			}
			allowed = true
			if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: login.Token}); err != nil {
				t.Fatal(err)
			}
			if _, err := browser.CurrentUser(c); !errors.Is(err, ErrSessionRevoked) || loads != 1 {
				t.Fatalf("revoked login: %v", err)
			}
			allowed = false
			if err := center.PushUser(ctx, app.ClientID, "alice"); !errors.Is(err, ErrAuthorizationDenied) || loads != 1 {
				t.Fatalf("profile policy: %v", err)
			}
			allowed = true
			if err := center.PushUser(ctx, app.ClientID, "alice"); err != nil || synced.CenterID != "alice" || synced.Attributes["version"] != json.Number("9007199254740993") {
				t.Fatalf("offline sync: %+v, %v", synced, err)
			}
			syncErr = errors.Join(ErrStorageUnavailable, ErrSessionRevoked, errors.New("private storage detail"))
			err = center.PushUser(ctx, app.ClientID, "alice")
			if !errors.Is(err, ErrStorageUnavailable) || errors.Is(err, ErrSessionRevoked) || !errors.As(err, &failure) || failure.StatusCode != 500 || strings.Contains(err.Error(), "private") {
				t.Fatalf("remote storage failure: %v", err)
			}
			syncErr = errors.New("private storage detail")
			if err := center.PushUser(ctx, app.ClientID, "alice"); err == nil || strings.Contains(err.Error(), syncErr.Error()) {
				t.Fatalf("unexpected failure response: %v", err)
			}
		})
	}
}

// failingProfileSessions supplies a storage failure with a session-related cause. failingProfileSessions 模拟内部包含会话错误的存储故障。
type failingProfileSessions struct {
	SessionBackend
	cause error
}

// ResolveCenterSession returns the backend diagnostic for classification. ResolveCenterSession 返回待分类的后端诊断。
func (s failingProfileSessions) ResolveCenterSession(context.Context, string) (*SessionInfo, error) {
	return nil, s.cause
}

// TestProfileStorageFailure preserves the original diagnostic and the storage classification. TestProfileStorageFailure 保留原始诊断及存储错误分类。
func TestProfileStorageFailure(t *testing.T) {
	for _, cause := range []error{ErrSessionRevoked, ErrSharedSession} {
		h := &HTTPServer{options: HTTPOptions{Sessions: failingProfileSessions{cause: cause}}}
		_, err := h.currentUser(context.Background(), &Client{ClientID: "app", SharedStore: true}, json.RawMessage(`{"centerId":"alice","centerSessionId":"login"}`))
		if !errors.Is(err, ErrStorageUnavailable) || !errors.Is(err, cause) || statusFromError(err) != http.StatusInternalServerError {
			t.Fatalf("lost storage failure wrapping %v: %v", cause, err)
		}
	}
}

// TestMessageDispatch checks direction, replay, custom paths and handler snapshots. TestMessageDispatch 检查消息方向、防重放、自定义路径以及处理器快照。
func TestMessageDispatch(t *testing.T) {
	ctx := context.Background()
	server := NewServer()
	defer server.Close()
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: NewMemoryStorage()}, CookieOptions{SecretKey: "cookie"})
	if err != nil {
		t.Fatal(err)
	}
	opts.Params.Message, opts.Endpoints.Message = "payload", "/events"
	opts.Clients["app"] = Client{SecretKey: "key", RedirectURIs: []string{"https://app.test/login"}, MessageURL: "https://app.test/events"}
	calls := 0
	echo := func(_ context.Context, id string, data json.RawMessage) (any, error) {
		calls++
		if id != "app" {
			t.Fatal("wrong application")
		}
		return data, nil
	}
	handlers := map[string]MessageHandler{"echo": echo}
	opts.Messages = handlers
	appRouter := gin.New()
	opts.MessageHTTPClient = messageTestHTTP(t, "app.test", appRouter)
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultClientConfig()
	cfg.ClientID, cfg.SecretKey, cfg.ServerURL = "app", "key", "https://center.test"
	cfg.Params, cfg.Endpoints, cfg.ReplayProtection = opts.Params, opts.Endpoints, opts.ReplayProtection
	router := center.Handler()
	cfg.HTTPClient = messageTestHTTP(t, "center.test", router)
	app := NewClientApp(cfg)
	receiver, err := app.MessageHandler(ClientMessages{Handlers: handlers})
	if err != nil {
		t.Fatal(err)
	}
	appRouter.POST("/events", receiver)
	delete(handlers, "echo")
	var reply string
	if err := app.SendMessage(ctx, "echo", "request", &reply); err != nil || reply != "request" {
		t.Fatalf("application message: %s %v", reply, err)
	}
	if err := center.SendMessage(ctx, "app", "echo", "reply", &reply); err != nil || reply != "reply" {
		t.Fatalf("center message: %s %v", reply, err)
	}
	if err := app.SendMessage(ctx, "other", nil, nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unknown message: %v", err)
	}
	if err := center.SendMessage(ctx, "app", messageSyncUser, nil, nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("reserved operation: %v", err)
	}
	p := cfg.Params
	form, err := app.signRequest(url.Values{p.Client: {"app"}, p.Name: {"echo"}, p.Message: {"123"}}, actionToCenter)
	if err != nil {
		t.Fatal(err)
	}
	post := func(target *gin.Engine, form url.Values, status int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		target.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("got %d, want %d", w.Code, status)
		}
	}
	post(appRouter, form, 400)
	modified := cloneValues(form)
	modified.Set(p.Message, "321")
	post(router, modified, 401)
	post(router, form, 200)
	post(router, form, 401)
	if calls != 3 {
		t.Fatalf("unexpected deliveries: %d", calls)
	}
}

// TestMessageCancellation rejects late acknowledgments while keeping the accepted nonce consumed. TestMessageCancellation 拒绝取消后的成功确认，保留已消费的随机值。
func TestMessageCancellation(t *testing.T) {
	server := NewServer()
	defer server.Close()
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: NewMemoryStorage()}, CookieOptions{SecretKey: "cookie"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultClientConfig()
	cfg.ClientID, cfg.SecretKey, cfg.ReplayProtection = "app", "key", opts.ReplayProtection
	opts.Clients[cfg.ClientID] = Client{SecretKey: cfg.SecretKey}
	app := NewClientApp(cfg)

	var cancel context.CancelFunc
	var observed error
	calls := 0
	opts.OnHTTPError = func(_ *http.Request, _ int, err error) { observed = err }
	opts.Messages = map[string]MessageHandler{"echo": func(context.Context, string, json.RawMessage) (any, error) {
		calls++
		cancel()
		return "late reply", nil
	}}
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := app.MessageHandler(ClientMessages{
		Handlers: opts.Messages,
		SyncUser: func(context.Context, UserProfile) error {
			calls++
			cancel()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		action, name string
		handler      gin.HandlerFunc
	}{
		{actionToCenter, "echo", center.handleMessage},
		{actionToClient, "echo", receiver},
		{actionToClient, messageSyncUser, receiver},
	} {
		t.Run(tc.action+"/"+tc.name, func(t *testing.T) {
			p := cfg.Params
			form, err := app.signRequest(url.Values{p.Client: {cfg.ClientID}, p.Name: {tc.name}, p.Message: {`{"centerId":"alice"}`}}, tc.action)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			cancel, calls, observed = stop, 0, nil
			post := func(ctx context.Context, want int) {
				t.Helper()
				r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/sso/messages", strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				w := httptest.NewRecorder()
				ginTestHandler(tc.handler)(w, r)
				var reply Response
				if w.Code != want || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != want || reply.Data != nil || calls != 1 {
					t.Fatalf("status=%d want=%d calls=%d body=%s", w.Code, want, calls, w.Body.String())
				}
			}
			post(ctx, http.StatusInternalServerError)
			if tc.action == actionToCenter && !errors.Is(observed, context.Canceled) {
				t.Fatalf("missing cancellation diagnostic: %v", observed)
			}
			post(context.Background(), http.StatusUnauthorized)
		})
	}
}

// TestMessageErrorFallback keeps response codes without inferring a cause from text or status alone. TestMessageErrorFallback 保留响应码，不从文案或状态码单独推断错误原因。
func TestMessageErrorFallback(t *testing.T) {
	cfg := DefaultClientConfig()
	cfg.ClientID, cfg.SecretKey, cfg.ServerURL = "app", "key", "https://center.test"
	cfg.ReplayProtection = newReplayTestProtection(t, NewMemoryStorage())
	for _, tc := range []struct {
		status int
		body   string
		code   int
	}{
		{502, "private gateway detail", 0},
		{403, `{"code":403,"message":"SSO authorization denied"}`, 403},
		{403, `{"code":401,"extra":{"reason":"authorization_denied"}}`, 401},
		{500, `{"code":500,"extra":{"reason":"authorization_denied"}}`, 500},
		{200, `{"code":701,"message":"private business detail"}`, 701},
	} {
		cfg.HTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			w := httptest.NewRecorder()
			w.WriteHeader(tc.status)
			_, _ = w.WriteString(tc.body)
			return w.Result(), nil
		})}
		err := NewClientApp(cfg).SendMessage(context.Background(), "echo", nil, nil)
		var failure *MessageError
		if !errors.As(err, &failure) || failure.StatusCode != tc.status || failure.Code != tc.code || failure.Unwrap() != nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected classification for HTTP %d: %v", tc.status, err)
		}
	}
}

// TestMessageConfiguration checks opt-in routes and rejects invalid wiring before registration. TestMessageConfiguration 检查按需挂载及登记前的配置校验。
func TestMessageConfiguration(t *testing.T) {
	server := NewServer()
	defer server.Close()
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: NewMemoryStorage()}, CookieOptions{SecretKey: "cookie"})
	if err != nil {
		t.Fatal(err)
	}
	opts.Endpoints.Message = "/sso/%74oken"
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil || len(center.centerRoutes()) != 6 {
		t.Fatalf("disabled receiver: %v", err)
	}
	opts.Clients["app"] = Client{SecretKey: "key"}
	handler := func(context.Context, string, json.RawMessage) (any, error) { return nil, nil }
	opts.Messages = map[string]MessageHandler{"example": handler}
	invalid := NewHTTPServer(server, opts)
	router := gin.New()
	invalid.Register(router)
	if !errors.Is(invalid.InitializationError(), ErrSSOConfig) || len(router.Routes()) != 0 {
		t.Fatal("duplicate center path registered")
	}
	opts.Endpoints.Message = "/inbox"
	for _, change := range []func(*HTTPOptions){
		func(o *HTTPOptions) { o.ReplayProtection = nil },
		func(o *HTTPOptions) { o.CheckSign = false },
		func(o *HTTPOptions) { o.Params.Message = o.Params.Sign },
		func(o *HTTPOptions) { o.Messages = map[string]MessageHandler{messageCurrentUser: handler} },
		func(o *HTTPOptions) { o.Messages = map[string]MessageHandler{"broken": nil} },
	} {
		bad := opts
		change(&bad)
		if _, err := NewHTTPServerChecked(server, bad); !errors.Is(err, ErrSSOConfig) {
			t.Fatalf("accepted invalid message configuration: %v", err)
		}
	}
	if _, err := server.GetClient("app"); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("registration before validation: %v", err)
	}
	app := Application{Deployment: DeploymentHTTP, ClientID: "app", SecretKey: "key", CallbackURL: "https://app.test/login", LogoutCallbackURL: "https://app.test/notify"}
	for _, target := range []string{"https://other.test/events", "https://app.test/events?x=1", "https://app.test/%6eotify", "https://app.test/:id"} {
		app.MessageURL = target
		if _, err := app.Registration(); !errors.Is(err, ErrInvalidCallbackURL) {
			t.Fatalf("unexpected message target validation: %v", err)
		}
	}
}
