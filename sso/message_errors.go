package sso

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// MessageError reports a rejected message without copying the remote response body. MessageError 表示消息请求被拒绝，不携带远端响应正文。
type MessageError struct {
	// StatusCode is the HTTP response status. StatusCode 是 HTTP 响应状态码。
	StatusCode int
	// Code is the protocol code, zero when absent or unreadable. Code 是协议业务码，缺失或无法解析时为零。
	Code int
	kind error
}

// Error returns only the response codes and a known public classification. Error 仅返回响应码和已知公开分类。
func (e *MessageError) Error() string {
	text := fmt.Sprintf("SSO message failed (HTTP %d, code %d)", e.StatusCode, e.Code)
	if e.kind != nil {
		return text + ": " + e.kind.Error()
	}
	return text
}

// Unwrap supports errors.Is for recognized remote failures. Unwrap 允许通过 errors.Is 判断已识别的远端错误。
func (e *MessageError) Unwrap() error { return e.kind }

// Stable wire names distinguish failures sharing a status without matching human-readable text. 稳定的协议标识区分相同状态码的错误，不依赖可读文案。
var messageReasons = map[string]error{
	"session_revoked":      ErrSessionRevoked,
	"authorization_denied": ErrAuthorizationDenied,
	"policy_unavailable":   ErrAuthorizationPolicyUnavailable,
	"storage_unavailable":  ErrStorageUnavailable,
	"invalid_request":      ErrInvalidRequest,
	"invalid_client":       ErrInvalidClientCredentials,
	"client_mismatch":      ErrClientMismatch,
	"client_not_found":     ErrClientNotFound,
	"invalid_sign":         ErrInvalidSign,
	"request_expired":      ErrRequestExpired,
	"request_replayed":     ErrRequestReplayed,
	"request_too_large":    ErrRequestTooLarge,
}

// messageErrorKind preserves infrastructure precedence and scopes session expiry to messages. messageErrorKind 保持基础设施错误优先，仅对消息单独分类会话失效。
func messageErrorKind(err error) (int, error) {
	status, kind := protocolErrorKind(err)
	if kind == nil && errors.Is(err, ErrSessionRevoked) {
		return http.StatusUnauthorized, ErrSessionRevoked
	}
	return status, kind
}

// messageErrorResponse shares the same public contract in both directions. messageErrorResponse 在两个方向使用同一公开错误约定。
func messageErrorResponse(err error) Response {
	status, kind := messageErrorKind(err)
	if kind == nil {
		return ErrorResponse(status, "SSO operation failed")
	}
	response := ErrorResponse(status, kind.Error())
	for reason, known := range messageReasons {
		if kind == known {
			response.Extra = map[string]any{"reason": reason}
			break
		}
	}
	return response
}

// newMessageError trusts a classification only when both codes match its protocol status. newMessageError 仅在两个状态码均符合协议时恢复错误分类。
func newMessageError(status, code int, extra json.RawMessage) *MessageError {
	failure := &MessageError{StatusCode: status, Code: code}
	var detail struct {
		Reason string `json:"reason"`
	}
	if code != status || json.Unmarshal(extra, &detail) != nil {
		return failure
	}
	if kind := messageReasons[detail.Reason]; kind != nil {
		if expected, _ := messageErrorKind(kind); expected == status {
			failure.kind = kind
		}
	}
	return failure
}
