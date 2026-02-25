# Build an Edge Runtime from Scratch (Go + Deno)

This project is a hands-on tutorial for understanding how an edge runtime works internally.

You will learn how to:
- accept HTTP traffic in a runtime host,
- route requests to specific workers,
- execute workers in isolated processes,
- bridge Go and JavaScript/TypeScript with JSON-RPC over stdio,
- handle timeouts, crashes, and worker recycling.

The implementation is intentionally small, but the design mirrors real edge platforms.

## Who this tutorial is for

- Backend engineers curious about edge runtime internals
- JavaScript/TypeScript developers who want to understand runtime hosts
- Anyone building a custom function or worker platform

## What you are building

A local runtime with two layers:

1. **Go runtime host**
   - loads config
   - starts worker pools
   - routes requests
   - manages process health and failure handling

2. **Deno worker processes**
   - load JS/TS worker modules
   - execute `fetch(request, env, ctx)`
   - return serialized `Response` objects

## Project map

```text
.
├── cmd/edge-demo/main.go                 # Runtime entrypoint
├── edge.yaml                             # Runtime and worker configuration
├── runtime/bridge.ts                     # Deno bridge (JSON-RPC loop)
├── workers/
│   ├── hello.ts                          # Worker example 1
│   └── time.ts                           # Worker example 2
├── internal/
│   ├── config/config.go                  # Config schema + validation
│   ├── router/router.go                  # Prefix routing logic
│   ├── runtime/protocol.go               # JSON-RPC payload helpers
│   ├── runtime/process.go                # One Deno process lifecycle
│   ├── runtime/pool.go                   # Worker pools + recycling
│   └── server/http.go                    # HTTP handling + dispatch
├── internal/.../*_test.go                # Unit and integration tests
├── deno.json                             # Deno TypeScript config
├── .vscode/settings.json                 # Deno editor setup
└── Makefile
```

## Part 0: Prerequisites

Install tools:

```bash
brew install go deno
```

If your shell still cannot find Deno:

```bash
export PATH="/opt/homebrew/bin:$HOME/.deno/bin:$PATH"
```

Verify:

```bash
go version
deno --version
```

## Part 1: Run the runtime once

Start runtime:

```bash
go run ./cmd/edge-demo --config ./edge.yaml
```

In another terminal, send requests:

```bash
curl http://127.0.0.1:8787/__runtime/health
curl 'http://127.0.0.1:8787/hello?name=Reza'
curl http://127.0.0.1:8787/time
curl -i http://127.0.0.1:8787/unknown
```

Checkpoint:
- health returns `{"status":"ok"}`
- `/hello` returns JSON from `workers/hello.ts`
- `/time` returns JSON from `workers/time.ts`
- unknown route returns `404`

## Part 2: Follow one request end-to-end

Use `GET /hello?name=Reza` and trace the path:

1. `cmd/edge-demo/main.go`
   - boots runtime dependencies
   - starts HTTP server
2. `internal/server/http.go`
   - receives request
   - creates request ID
   - selects worker via router
3. `internal/router/router.go`
   - finds worker by `route_prefix`
4. `internal/runtime/pool.go`
   - borrows worker process from pool
5. `internal/runtime/process.go`
   - sends JSON-RPC `runtime.fetch` to Deno over stdin
6. `runtime/bridge.ts`
   - reconstructs `Request`
   - calls worker `fetch`
   - serializes `Response`
7. `internal/server/http.go`
   - writes worker response back to client

This is the core edge-runtime loop.

### Sequence diagram: one request lifecycle

```mermaid
sequenceDiagram
    participant Client
    participant GoHTTP as "Go HTTP Server (internal/server/http.go)"
    participant Router as "Router (internal/router/router.go)"
    participant Pool as "Pool Manager (internal/runtime/pool.go)"
    participant Proc as "Deno Process (internal/runtime/process.go)"
    participant Bridge as "Bridge (runtime/bridge.ts)"
    participant Worker as "Worker Module (workers/*.ts)"

    Client->>GoHTTP: HTTP request (/hello?name=Reza)
    GoHTTP->>Router: Match(path)
    Router-->>GoHTTP: worker=hello
    GoHTTP->>Pool: Dispatch(fetch payload)
    Pool->>Proc: Borrow process + send JSON-RPC
    Proc->>Bridge: runtime.fetch over stdin
    Bridge->>Worker: fetch(request, env, ctx)
    Worker-->>Bridge: Response
    Bridge-->>Proc: JSON-RPC result over stdout
    Proc-->>Pool: FetchResponsePayload
    Pool-->>GoHTTP: status + headers + body
    GoHTTP-->>Client: HTTP response
```

### Sequence diagram: runtime startup flow

```mermaid
sequenceDiagram
    participant CLI as "CLI (go run ./cmd/edge-demo)"
    participant Main as "main.go"
    participant Config as "internal/config/config.go"
    participant Pool as "internal/runtime/pool.go"
    participant Proc as "internal/runtime/process.go"
    participant Deno as "Deno + bridge.ts"
    participant HTTP as "internal/server/http.go"

    CLI->>Main: Start runtime with --config
    Main->>Config: Load + validate config
    Config-->>Main: Parsed config (defaults applied)
    Main->>Pool: NewPoolManager(cfg, bridgePath)
    loop For each worker x pool size
        Pool->>Proc: StartProcess(...)
        Proc->>Deno: Spawn deno run ... bridge.ts --worker <entry>
        Deno-->>Proc: Process ready
        Proc-->>Pool: Process handle
    end
    Pool-->>Main: Worker pools ready
    Main->>HTTP: Construct handler(router, pool)
    Main->>Main: ListenAndServe(host:port)
```

## Part 3: Understand configuration (`edge.yaml`)

Current config:

```yaml
server:
  host: 127.0.0.1
  port: 8787

runtime:
  request_timeout_ms: 3000
  pool_size_per_worker: 2

workers:
  - name: hello
    entry: ./workers/hello.ts
    route_prefix: /hello
    env:
      GREETING: Hello from edge runtime
    permissions:
      net:
        - "*"

  - name: time
    entry: ./workers/time.ts
    route_prefix: /time
    env: {}
    permissions:
      net:
        - "*"
```

Key behaviors from `internal/config/config.go`:
- missing values get defaults (host, port, timeout, pool size)
- relative worker entry paths are resolved to absolute paths
- worker names and route prefixes must be unique
- routes are sorted by longest prefix for deterministic matching

### JSON config support

This runtime uses `gopkg.in/yaml.v3`, so JSON files are also accepted.

If you prefer JSON, you can pass:

```bash
go run ./cmd/edge-demo --config ./edge.json
```

Keep config near project root (or adjust relative paths accordingly).

## Part 4: How routing works

`internal/router/router.go` uses prefix matching with longest-prefix precedence.

Examples:
- `/api/v1/users` matches `/api/v1` before `/api`
- `/hello` matches exact `/hello`
- `/hello/abc` also matches `/hello`

This is similar to route matching rules in many edge platforms.

## Part 5: Process model and isolation

Each worker gets a process pool (`pool_size_per_worker`).

For each instance, Go starts Deno with flags similar to:

```bash
deno run --quiet \
  --allow-net \
  --allow-read=<bridge.ts>,<worker.ts> \
  runtime/bridge.ts --worker <worker.ts>
```

Why this matters:
- one worker cannot directly share in-memory state with another worker process
- crashes are contained at process boundary
- runtime can recycle dead processes without restarting everything

## Part 6: JSON-RPC contract between Go and Deno

Request envelope (Go to Deno):

```json
{"jsonrpc":"2.0","id":"<uuid>","method":"runtime.fetch","params":{...}}
```

Response envelope (Deno to Go):

```json
{"jsonrpc":"2.0","id":"<uuid>","result":{"status":200,"headers":{},"body_base64":"..."}}
```

Where defined:
- Go protocol types: `internal/runtime/protocol.go`
- Deno bridge implementation: `runtime/bridge.ts`

Transport details:
- newline-delimited JSON messages
- stdio pipes (stdin/stdout)
- body bytes encoded as base64

## Part 7: Worker contract

Worker modules should export `default.fetch` (or named `fetch`).

Example contract:

```ts
export default {
  async fetch(request: Request, env: Record<string, string>, ctx: {
    waitUntil: (p: Promise<unknown>) => void;
    passThroughOnException: () => void;
  }): Promise<Response> {
    return new Response("ok");
  },
};
```

Current `ctx` methods are no-op placeholders in this MVP.

## Part 8: Add your own worker (exercise)

Create `workers/echo.ts`:

```ts
export default {
  async fetch(request: Request): Promise<Response> {
    const data = {
      worker: "echo",
      method: request.method,
      url: request.url,
    };
    return new Response(JSON.stringify(data), {
      headers: { "content-type": "application/json" },
    });
  },
};
```

Add to `edge.yaml`:

```yaml
  - name: echo
    entry: ./workers/echo.ts
    route_prefix: /echo
    env: {}
    permissions:
      net:
        - "*"
```

Restart runtime and test:

```bash
curl http://127.0.0.1:8787/echo
```

## Part 9: Failure behavior to understand

From `internal/server/http.go`, `internal/runtime/pool.go`, and `internal/runtime/process.go`:

- No route match -> `404`
- worker protocol/process failure -> `502`
- worker timeout (`request_timeout_ms`) -> `504`
- failed process is recycled and replaced

This makes the runtime resilient even when worker code is unstable.

## Part 10: Test like a platform engineer

Unit tests:

```bash
go test ./...
```

Integration tests (require Deno):

```bash
go test -tags=integration ./...
```

What integration tests verify (`internal/server/integration_test.go`):
- routing across multiple workers
- timeout behavior returns `504`
- crash then recycle then recover flow

Deno type check:

```bash
deno check runtime/bridge.ts workers/hello.ts workers/time.ts
```

## Part 11: Build and run in binary mode

Build:

```bash
go build -o edge-runtime ./cmd/edge-demo
```

Run:

```bash
./edge-runtime --config ./edge.yaml
```

Or use Make:

```bash
make run
make test
make test-integration
```

## Part 12: Current scope and next upgrades

Implemented in this tutorial:
- request routing by prefix
- multi-process worker pools
- JSON-RPC bridge over stdio
- timeout and crash handling
- structured request logging

Not yet implemented:
- streaming responses
- hot reload
- KV/state APIs
- CPU/memory quotas
- multi-region orchestration

Good next steps:
1. Add streaming support in bridge and HTTP writer.
2. Add per-worker permission profiles beyond `net`.
3. Add metrics endpoint for latency, failures, recycle count.
4. Add development watch mode for workers/config.

---

If you complete every part above, you will not only run this demo, you will understand how a runtime host and worker engine cooperate under the hood.
