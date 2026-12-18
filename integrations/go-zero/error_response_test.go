package gozero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestDefaultFailureResponse checks HTTP status, public codes and backend error redaction. TestDefaultFailureResponse 验证 HTTP 状态、业务码和后端错误脱敏。
func TestDefaultFailureResponse(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cause        error
		status, code int
	}{
		{"invalid rule", derror.ErrInvalidParam, 400, CodeBadRequest},
		{"expired", derror.ErrTokenExpired, 401, CodeTokenExpired},
		{"role", derror.ErrRoleDenied, 403, CodePermissionDenied},
		{"service", derror.ErrServiceDisabled, 403, CodeAccountDisabled},
		{"manager", derror.ErrManagerNotFound, 404, CodeNotFound},
		{"storage", derror.ErrStorageUnavailable, 500, CodeStorageError},
		{"unknown", errors.New("private failure"), 500, CodeServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mw := DynamicAccessMiddleware(func(*http.Request) (RouteRule, error) {
				return RouteRule{}, fmt.Errorf("private backend: %w", tc.cause)
			})
			w := httptest.NewRecorder()
			mw(func(http.ResponseWriter, *http.Request) { t.Error("handler reached after error") })(w, httptest.NewRequest("GET", "/", nil))
			var body struct {
				Code          int
				Message, Data string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || w.Header().Get("Content-Type") != "application/json" || body.Code != tc.code || body.Message == "" || body.Message != body.Data || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("unexpected response %d %s", w.Code, w.Body)
			}
			if tc.status == 500 && body.Message != "internal server error" {
				t.Fatalf("unsafe message %q", body.Message)
			}
		})
	}
}

// TestLoginStorageFailure checks error mapping and recovery on the same protected handler. TestLoginStorageFailure 验证同一受保护接口的存储读取失败响应及恢复行为。
func TestLoginStorageFailure(t *testing.T) {
	a, store, _ := newInstance(t, "user")
	token, err := a.Manager().Login(context.Background(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	handle := AuthMiddleware(WithManager(a.Manager()))(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNoContent)
	})
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/me", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handle(w, r)
		return w
	}

	store.readErr = errors.New("private storage detail")
	w := request()
	var body struct{ Code int }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusInternalServerError || body.Code != CodeStorageError || strings.Contains(w.Body.String(), store.readErr.Error()) || calls != 0 {
		t.Fatalf("storage failure: status=%d calls=%d body=%s", w.Code, calls, w.Body)
	}
	store.readErr = nil
	if w := request(); w.Code != http.StatusNoContent || calls != 1 {
		t.Fatalf("storage recovery: status=%d calls=%d", w.Code, calls)
	}
}

// TestFailFuncReceivesOriginalError preserves resolver errors for the application callback. TestFailFuncReceivesOriginalError 验证回调收到解析器原始错误。
func TestFailFuncReceivesOriginalError(t *testing.T) {
	cause := fmt.Errorf("lookup: %w", derror.ErrStorageUnavailable)
	calls := 0
	mw := AuthMiddleware(WithManagerResolver(func(...string) (*dtoken.Manager, error) { return nil, cause }), WithFailFunc(func(w http.ResponseWriter, r *http.Request, err error) {
		calls++
		if err != cause || r.URL.Path != "/me" {
			t.Errorf("callback request or error changed: %v", err)
		}
		http.Error(w, "custom", 503)
	}))
	w := httptest.NewRecorder()
	mw(func(http.ResponseWriter, *http.Request) { t.Error("handler reached") })(w, httptest.NewRequest("GET", "/me", nil))
	if calls != 1 || w.Code != 503 || w.Body.String() != "custom\n" {
		t.Fatalf("calls=%d status=%d body=%q", calls, w.Code, w.Body)
	}
}
