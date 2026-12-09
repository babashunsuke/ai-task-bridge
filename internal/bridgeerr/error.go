// Package bridgeerr は MCP レスポンスに載せる構造化エラーを定義します。
package bridgeerr

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// Code はエラーコードです。
type Code string

const (
	CodeInvalidArgument        Code = "INVALID_ARGUMENT"
	CodeUnauthenticated        Code = "UNAUTHENTICATED"
	CodeForbidden              Code = "FORBIDDEN"
	CodeNotFound               Code = "NOT_FOUND"
	CodeConflict               Code = "CONFLICT"
	CodeInvalidStateTransition Code = "INVALID_STATE_TRANSITION"
	CodeLeaseExpired           Code = "LEASE_EXPIRED"
	CodeLeaseMismatch          Code = "LEASE_MISMATCH"
	CodeProjectNotAllowed      Code = "PROJECT_NOT_ALLOWED"
	CodeTaskTypeNotAllowed     Code = "TASK_TYPE_NOT_ALLOWED"
	CodeFileTooLarge           Code = "FILE_TOO_LARGE"
	CodePathRejected           Code = "PATH_REJECTED"
	CodeStorageQuota           Code = "STORAGE_QUOTA_EXCEEDED"
	CodeInternal               Code = "INTERNAL"
)

// Error は AI Task Bridge のドメインエラーです。
type Error struct {
	Code      Code           `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// New は新しいドメインエラーを作ります。
func New(code Code, retryable bool, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Retryable: retryable}
}

// WithDetails は詳細情報を付与します。
func (e *Error) WithDetails(kv ...any) *Error {
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	for i := 0; i+1 < len(kv); i += 2 {
		key, _ := kv[i].(string)
		e.Details[key] = kv[i+1]
	}
	return e
}

// As は error から *Error を取り出します。該当しなければ INTERNAL に包みます。
func As(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternal, Message: err.Error(), Retryable: true}
}

// JSON はエラーを JSON 文字列にします(秘匿情報は含めない)。
func (e *Error) JSON() string {
	b, err := json.Marshal(map[string]any{"error": e})
	if err != nil {
		return `{"error":{"code":"INTERNAL","message":"error serialization failed","retryable":false}}`
	}
	return string(b)
}

// HTTPStatus は認証系エラーを HTTP ステータスに変換します。
func (e *Error) HTTPStatus() int {
	switch e.Code {
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodeForbidden, CodeProjectNotAllowed, CodeTaskTypeNotAllowed:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeFileTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeInvalidArgument, CodePathRejected:
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// よく使うエラー生成ヘルパ。
func Invalid(format string, args ...any) *Error {
	return New(CodeInvalidArgument, false, format, args...)
}
func NotFound(format string, args ...any) *Error {
	return New(CodeNotFound, false, format, args...)
}
func Forbidden(format string, args ...any) *Error {
	return New(CodeForbidden, false, format, args...)
}
func Conflict(format string, args ...any) *Error {
	return New(CodeConflict, false, format, args...)
}
