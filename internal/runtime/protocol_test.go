package runtime

import (
	"encoding/json"
	"testing"
)

func TestNewFetchRPCRequestAndParseResponse(t *testing.T) {
	t.Parallel()

	requestBytes, err := NewFetchRPCRequest("id-1", FetchRequestPayload{
		Method: "GET",
		URL:    "http://localhost/test",
		Headers: map[string][]string{
			"accept": {"application/json"},
		},
	})
	if err != nil {
		t.Fatalf("new fetch request: %v", err)
	}
	if len(requestBytes) == 0 || requestBytes[len(requestBytes)-1] != '\n' {
		t.Fatalf("request must be newline-delimited")
	}

	result, _ := json.Marshal(FetchResponsePayload{Status: 200, Headers: map[string][]string{"content-type": {"text/plain"}}})
	responseLine, _ := json.Marshal(JSONRPCResponse{JSONRPC: "2.0", ID: "id-1", Result: result})
	parsed, err := ParseJSONRPCResponse(responseLine)
	if err != nil {
		t.Fatalf("parse response: %v", err)
	}
	if parsed.ID != "id-1" {
		t.Fatalf("unexpected response id: %s", parsed.ID)
	}
}

func TestEncodeDecodeBody(t *testing.T) {
	t.Parallel()

	encoded := EncodeBody([]byte("hello"))
	decoded, err := DecodeBody(encoded)
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if string(decoded) != "hello" {
		t.Fatalf("unexpected body: %s", string(decoded))
	}
}
