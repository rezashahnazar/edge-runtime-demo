//go:build integration

package server_test

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"edge-runtime-demo/internal/config"
	"edge-runtime-demo/internal/router"
	runtimepkg "edge-runtime-demo/internal/runtime"
	"edge-runtime-demo/internal/server"
)

func TestIntegrationRoutesToTwoWorkers(t *testing.T) {
	ensureDeno(t)

	tmpDir := t.TempDir()
	helloPath := filepath.Join(tmpDir, "hello.ts")
	timePath := filepath.Join(tmpDir, "time.ts")

	writeFile(t, helloPath, `
export default {
  async fetch(request) {
    const url = new URL(request.url);
    return new Response(JSON.stringify({ worker: "hello", path: url.pathname }), {
      headers: { "content-type": "application/json" },
    });
  },
};
`)
	writeFile(t, timePath, `
export default {
  async fetch() {
    return new Response(JSON.stringify({ worker: "time" }), {
      headers: { "content-type": "application/json" },
    });
  },
};
`)

	h := startHandler(t, &config.Config{
		Runtime: config.RuntimeConfig{RequestTimeoutMS: 800, PoolSizePerWorker: 1},
		Workers: []config.WorkerConfig{
			{Name: "hello", Entry: helloPath, RoutePrefix: "/hello", Permissions: config.WorkerPermissions{Net: []string{"*"}}},
			{Name: "time", Entry: timePath, RoutePrefix: "/time", Permissions: config.WorkerPermissions{Net: []string{"*"}}},
		},
	}, tmpDir)

	ts := httptest.NewServer(h)
	defer ts.Close()

	respHello, err := http.Get(ts.URL + "/hello")
	if err != nil {
		t.Fatalf("request hello: %v", err)
	}
	helloBody := readBody(t, respHello)
	if respHello.StatusCode != 200 {
		t.Fatalf("hello status = %d body=%s", respHello.StatusCode, helloBody)
	}
	if !strings.Contains(helloBody, `"worker":"hello"`) {
		t.Fatalf("unexpected hello body: %s", helloBody)
	}

	respTime, err := http.Get(ts.URL + "/time")
	if err != nil {
		t.Fatalf("request time: %v", err)
	}
	timeBody := readBody(t, respTime)
	if respTime.StatusCode != 200 {
		t.Fatalf("time status = %d body=%s", respTime.StatusCode, timeBody)
	}
	if !strings.Contains(timeBody, `"worker":"time"`) {
		t.Fatalf("unexpected time body: %s", timeBody)
	}
}

func TestIntegrationTimeoutReturnsGatewayTimeout(t *testing.T) {
	ensureDeno(t)

	tmpDir := t.TempDir()
	slowPath := filepath.Join(tmpDir, "slow.ts")
	writeFile(t, slowPath, `
export default {
  async fetch() {
    await new Promise((resolve) => setTimeout(resolve, 200));
    return new Response("ok");
  },
};
`)

	h := startHandler(t, &config.Config{
		Runtime: config.RuntimeConfig{RequestTimeoutMS: 50, PoolSizePerWorker: 1},
		Workers: []config.WorkerConfig{
			{Name: "slow", Entry: slowPath, RoutePrefix: "/slow", Permissions: config.WorkerPermissions{Net: []string{"*"}}},
		},
	}, tmpDir)

	ts := httptest.NewServer(h)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/slow")
	if err != nil {
		t.Fatalf("request slow: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("expected 504, got %d", resp.StatusCode)
	}
}

func TestIntegrationRecyclesCrashedWorker(t *testing.T) {
	ensureDeno(t)

	tmpDir := t.TempDir()
	crashPath := filepath.Join(tmpDir, "crash.ts")
	writeFile(t, crashPath, `
export default {
  async fetch(request) {
    if (request.headers.get("x-crash") === "1") {
      Deno.exit(1);
    }
    return new Response("recovered", {
      status: 200,
      headers: { "content-type": "text/plain" },
    });
  },
};
`)

	h := startHandler(t, &config.Config{
		Runtime: config.RuntimeConfig{RequestTimeoutMS: 500, PoolSizePerWorker: 1},
		Workers: []config.WorkerConfig{
			{Name: "crash", Entry: crashPath, RoutePrefix: "/crash", Permissions: config.WorkerPermissions{Net: []string{"*"}}},
		},
	}, tmpDir)

	ts := httptest.NewServer(h)
	defer ts.Close()

	client := http.Client{}
	crashReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/crash", nil)
	crashReq.Header.Set("x-crash", "1")
	respCrash, err := client.Do(crashReq)
	if err != nil {
		t.Fatalf("request crash trigger: %v", err)
	}
	_ = readBody(t, respCrash)
	if respCrash.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on crash, got %d", respCrash.StatusCode)
	}

	respHealthy, err := client.Get(ts.URL + "/crash")
	if err != nil {
		t.Fatalf("request crash recovery: %v", err)
	}
	healthyBody := readBody(t, respHealthy)
	if respHealthy.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after recycle, got %d body=%s", respHealthy.StatusCode, healthyBody)
	}
	if !strings.Contains(healthyBody, "recovered") {
		t.Fatalf("unexpected healthy body: %s", healthyBody)
	}
}

func startHandler(t *testing.T, cfg *config.Config, workDir string) http.Handler {
	t.Helper()

	logger := log.New(io.Discard, "", 0)
	bridgePath := locateBridgePath(t)

	manager, err := runtimepkg.NewPoolManager(cfg, bridgePath, workDir, logger)
	if err != nil {
		t.Fatalf("new pool manager: %v", err)
	}
	t.Cleanup(manager.Close)

	r := router.New(cfg.Workers)
	return server.NewHandler(r, manager, logger)
}

func locateBridgePath(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("cannot resolve caller path")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	bridge := filepath.Join(root, "runtime", "bridge.ts")
	if _, err := os.Stat(bridge); err != nil {
		t.Fatalf("bridge not found at %s: %v", bridge, err)
	}
	return bridge
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.TrimSpace(content)+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(body)
}

func ensureDeno(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("deno is required for integration tests")
	}
}
