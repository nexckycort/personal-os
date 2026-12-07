package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// JSON-RPC 2.0 error codes used by MCP.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
	codeNotInitialized = -32002
)

// maxMessageBytes bounds a single newline-delimited message from the client.
const maxMessageBytes = 8 << 20

// message is a JSON-RPC 2.0 request, notification or response.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("jsonrpc %d: %s", e.Code, e.Message) }

func newRPCError(code int, format string, args ...any) *rpcError {
	return &rpcError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// isRequest reports whether m expects a response.
func (m *message) isRequest() bool {
	return m.Method != "" && len(m.ID) > 0 && !bytes.Equal(m.ID, []byte("null"))
}

// isNotification reports whether m is a notification (no id).
func (m *message) isNotification() bool { return m.Method != "" && len(m.ID) == 0 }

// decodeMessage parses one line of the stdio transport. Batches are not part
// of MCP since 2025-06-18 and are rejected.
func decodeMessage(line []byte) (*message, *rpcError) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil, nil
	}
	if line[0] != '{' {
		return nil, newRPCError(codeParseError, "expected a JSON object")
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, newRPCError(codeParseError, "parse error: %v", err)
	}
	if m.JSONRPC != "2.0" {
		return &m, newRPCError(codeInvalidRequest, `jsonrpc must be "2.0"`)
	}
	if len(m.ID) > 0 && !validID(m.ID) {
		return &m, newRPCError(codeInvalidRequest, "id must be a string or number")
	}
	if m.Method == "" && len(m.ID) == 0 {
		return &m, newRPCError(codeInvalidRequest, "missing method")
	}
	return &m, nil
}

func validID(id json.RawMessage) bool {
	var v any
	if json.Unmarshal(id, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

// idKey canonicalizes an id for lookup (cancellation).
func idKey(id json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, id); err != nil {
		return string(id)
	}
	return buf.String()
}

// decodeParams strictly decodes params into v; absent params decode as {}.
func decodeParams(raw json.RawMessage, v any) *rpcError {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		if ute, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			return newRPCError(codeInvalidParams, "invalid params: field %q has the wrong type", ute.Field)
		}
		return newRPCError(codeInvalidParams, "invalid params: %v", err)
	}
	return nil
}
