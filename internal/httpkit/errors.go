// Package httpkit writes JSON responses and server-sent events for HTTP handlers.
package httpkit

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

// ErrorBody is the standard JSON error envelope across Mochy HTTP APIs:
// Code carries a stable machine-readable code under "error" and Message
// carries human-readable text under "message". Domain error bodies with
// extra fields embed ErrorBody so the envelope stays flat and uniform.
type ErrorBody struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

// StatusCode returns a canonical snake_case error code for an HTTP status.
func StatusCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusConflict:
		return "conflict"
	case http.StatusGone:
		return "gone"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusUnsupportedMediaType:
		return "unsupported_media_type"
	case http.StatusUnprocessableEntity:
		return "unprocessable_entity"
	case http.StatusTooManyRequests:
		return "too_many_requests"
	case http.StatusBadGateway:
		return "bad_gateway"
	case http.StatusServiceUnavailable:
		return "service_unavailable"
	default:
		if status >= 400 && status < 500 {
			return "bad_request"
		}
		return "internal_error"
	}
}

// WriteError writes status with the standard JSON error envelope. An empty
// code defaults to StatusCode(status) and an empty message defaults to
// http.StatusText(status) (or "error") so clients never lose the machine
// code when parsing {error, message}.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	if strings.TrimSpace(code) == "" {
		code = StatusCode(status)
	}
	if strings.TrimSpace(message) == "" {
		message = http.StatusText(status)
		if message == "" {
			message = "error"
		}
	}
	WriteJSON(w, status, ErrorBody{Code: code, Message: message})
}

// WriteJSON encodes before committing the status. Invalid response data
// must never look like an empty success to the client.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		slog.Error("httpkit: response does not encode", "status", status, "err", err)
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"error":"internal_server_error","message":"Internal Server Error"}` + "\n")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(buf.Bytes()); err != nil {
		slog.Debug("httpkit: write response", "status", status, "err", err)
	}
}
