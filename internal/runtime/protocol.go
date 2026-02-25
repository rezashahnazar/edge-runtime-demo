package runtime

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const jsonRPCVersion = "2.0"

type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

type JSONRPCError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

type FetchRequestPayload struct {
	Method     string              `json:"method"`
	URL        string              `json:"url"`
	Headers    map[string][]string `json:"headers"`
	BodyBase64 string              `json:"body_base64,omitempty"`
	Env        map[string]string   `json:"env,omitempty"`
}

type FetchResponsePayload struct {
	Status     int                 `json:"status"`
	Headers    map[string][]string `json:"headers"`
	BodyBase64 string              `json:"body_base64,omitempty"`
}

func NewFetchRPCRequest(id string, payload FetchRequestPayload) ([]byte, error) {
	params, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal fetch params: %w", err)
	}

	request := JSONRPCRequest{
		JSONRPC: jsonRPCVersion,
		ID:      id,
		Method:  "runtime.fetch",
		Params:  params,
	}

	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("marshal json-rpc request: %w", err)
	}
	return append(encoded, '\n'), nil
}

func ParseJSONRPCResponse(line []byte) (JSONRPCResponse, error) {
	var response JSONRPCResponse
	if err := json.Unmarshal(line, &response); err != nil {
		return JSONRPCResponse{}, fmt.Errorf("decode json-rpc response: %w", err)
	}
	if response.JSONRPC != jsonRPCVersion {
		return JSONRPCResponse{}, fmt.Errorf("unexpected json-rpc version %q", response.JSONRPC)
	}
	if response.ID == "" {
		return JSONRPCResponse{}, fmt.Errorf("missing json-rpc id")
	}
	if response.Error == nil && len(response.Result) == 0 {
		return JSONRPCResponse{}, fmt.Errorf("json-rpc response has neither result nor error")
	}
	return response, nil
}

func EncodeBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(body)
}

func DecodeBody(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode base64 body: %w", err)
	}
	return decoded, nil
}
