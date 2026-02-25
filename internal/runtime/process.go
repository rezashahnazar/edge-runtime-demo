package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	errKindTimeout  = "timeout"
	errKindProtocol = "protocol"
	errKindIO       = "io"
)

type FetchError struct {
	Kind string
	Err  error
}

func (e *FetchError) Error() string {
	return e.Err.Error()
}

func (e *FetchError) Unwrap() error {
	return e.Err
}

func IsTimeoutError(err error) bool {
	var fetchErr *FetchError
	if errors.As(err, &fetchErr) {
		return fetchErr.Kind == errKindTimeout
	}
	return false
}

type Process struct {
	id         string
	workerName string
	entryPath  string
	bridgePath string
	allowNet   []string
	env        map[string]string
	workDir    string
	logger     *log.Logger

	mu     sync.Mutex
	closed bool

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

func StartProcess(
	workerName string,
	id string,
	entryPath string,
	bridgePath string,
	allowNet []string,
	env map[string]string,
	workDir string,
	logger *log.Logger,
) (*Process, error) {
	p := &Process{
		id:         id,
		workerName: workerName,
		entryPath:  entryPath,
		bridgePath: bridgePath,
		allowNet:   append([]string{}, allowNet...),
		env:        copyEnv(env),
		workDir:    workDir,
		logger:     logger,
	}

	if err := p.startLocked(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Process) ID() string {
	return p.id
}

func (p *Process) Fetch(ctx context.Context, payload FetchRequestPayload, timeout time.Duration) (FetchResponsePayload, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return FetchResponsePayload{}, &FetchError{Kind: errKindIO, Err: errors.New("worker process is closed")}
	}
	if p.cmd == nil || p.cmd.Process == nil {
		return FetchResponsePayload{}, &FetchError{Kind: errKindIO, Err: errors.New("worker process is not running")}
	}

	id := uuid.NewString()
	encodedReq, err := NewFetchRPCRequest(id, payload)
	if err != nil {
		return FetchResponsePayload{}, &FetchError{Kind: errKindProtocol, Err: err}
	}

	if _, err := p.stdin.Write(encodedReq); err != nil {
		return FetchResponsePayload{}, &FetchError{Kind: errKindIO, Err: fmt.Errorf("write json-rpc request: %w", err)}
	}

	line, err := p.readResponseLine(ctx, timeout)
	if err != nil {
		return FetchResponsePayload{}, err
	}

	response, err := ParseJSONRPCResponse(line)
	if err != nil {
		return FetchResponsePayload{}, &FetchError{Kind: errKindProtocol, Err: err}
	}
	if response.ID != id {
		return FetchResponsePayload{}, &FetchError{Kind: errKindProtocol, Err: fmt.Errorf("json-rpc id mismatch: expected %s, got %s", id, response.ID)}
	}
	if response.Error != nil {
		return FetchResponsePayload{}, &FetchError{Kind: errKindProtocol, Err: fmt.Errorf("worker error code=%d message=%s", response.Error.Code, response.Error.Message)}
	}

	var fetchResp FetchResponsePayload
	if err := strictUnmarshal(response.Result, &fetchResp); err != nil {
		return FetchResponsePayload{}, &FetchError{Kind: errKindProtocol, Err: fmt.Errorf("decode fetch result: %w", err)}
	}
	if fetchResp.Status == 0 {
		fetchResp.Status = 200
	}
	if fetchResp.Headers == nil {
		fetchResp.Headers = map[string][]string{}
	}

	return fetchResp, nil
}

func (p *Process) readResponseLine(ctx context.Context, timeout time.Duration) ([]byte, error) {
	type readResult struct {
		line []byte
		err  error
	}

	ch := make(chan readResult, 1)
	go func() {
		line, err := p.stdout.ReadBytes('\n')
		ch <- readResult{line: line, err: err}
	}()

	select {
	case <-ctx.Done():
		return nil, &FetchError{Kind: errKindIO, Err: fmt.Errorf("request context canceled: %w", ctx.Err())}
	case <-time.After(timeout):
		return nil, &FetchError{Kind: errKindTimeout, Err: fmt.Errorf("worker request exceeded timeout %s", timeout)}
	case result := <-ch:
		if result.err != nil {
			return nil, &FetchError{Kind: errKindIO, Err: fmt.Errorf("read json-rpc response: %w", result.err)}
		}
		return bytesTrimSpace(result.line), nil
	}
}

func (p *Process) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return
	}
	p.closed = true

	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
	}
}

func (p *Process) startLocked() error {
	args := []string{"run", "--quiet"}
	args = append(args, denoAllowNetArg(p.allowNet))
	args = append(args, denoAllowReadArg(p.bridgePath, p.entryPath))
	args = append(args, p.bridgePath, "--worker", p.entryPath)

	cmd := exec.Command("deno", args...)
	cmd.Dir = p.workDir
	cmd.Env = append(cmd.Environ(), flattenEnv(p.env)...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("create stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start deno process: %w", err)
	}

	p.cmd = cmd
	p.stdin = stdin
	p.stdout = bufio.NewReader(stdout)

	go p.streamStderr(stderr)
	go func() {
		_ = cmd.Wait()
	}()

	return nil
}

func (p *Process) streamStderr(stderr io.Reader) {
	scanner := bufio.NewScanner(stderr)
	for scanner.Scan() {
		if p.logger != nil {
			p.logger.Printf("component=deno_stderr worker=%s process_id=%s message=%q", p.workerName, p.id, scanner.Text())
		}
	}
	if err := scanner.Err(); err != nil && p.logger != nil {
		p.logger.Printf("component=deno_stderr worker=%s process_id=%s stream_error=%q", p.workerName, p.id, err.Error())
	}
}

func denoAllowNetArg(hosts []string) string {
	if len(hosts) == 0 {
		return "--allow-net"
	}
	if len(hosts) == 1 && hosts[0] == "*" {
		return "--allow-net"
	}
	return "--allow-net=" + strings.Join(hosts, ",")
}

func denoAllowReadArg(paths ...string) string {
	cleaned := make([]string, 0, len(paths))
	seen := map[string]struct{}{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, exists := seen[p]; exists {
			continue
		}
		seen[p] = struct{}{}
		cleaned = append(cleaned, p)
	}
	if len(cleaned) == 0 {
		return "--allow-read"
	}
	return "--allow-read=" + strings.Join(cleaned, ",")
}

func copyEnv(env map[string]string) map[string]string {
	copied := make(map[string]string, len(env))
	for k, v := range env {
		copied[k] = v
	}
	return copied
}

func flattenEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func bytesTrimSpace(input []byte) []byte {
	start := 0
	end := len(input)
	for start < end {
		if input[start] != ' ' && input[start] != '\n' && input[start] != '\r' && input[start] != '\t' {
			break
		}
		start++
	}
	for end > start {
		if input[end-1] != ' ' && input[end-1] != '\n' && input[end-1] != '\r' && input[end-1] != '\t' {
			break
		}
		end--
	}
	return input[start:end]
}

func strictUnmarshal(input []byte, target interface{}) error {
	decoder := json.NewDecoder(strings.NewReader(string(input)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}
