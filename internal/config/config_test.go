package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAppliesDefaultsAndNormalizesEntryPath(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "edge.yaml")
	if err := os.WriteFile(configPath, []byte(`
workers:
  - name: hello
    entry: ./workers/hello.ts
    route_prefix: /hello
`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.Server.Host != "127.0.0.1" {
		t.Fatalf("unexpected host: %s", cfg.Server.Host)
	}
	if cfg.Server.Port != 8787 {
		t.Fatalf("unexpected port: %d", cfg.Server.Port)
	}
	if cfg.Runtime.RequestTimeoutMS != 3000 {
		t.Fatalf("unexpected timeout: %d", cfg.Runtime.RequestTimeoutMS)
	}
	if cfg.Runtime.PoolSizePerWorker != 2 {
		t.Fatalf("unexpected pool size: %d", cfg.Runtime.PoolSizePerWorker)
	}
	if len(cfg.Workers) != 1 {
		t.Fatalf("unexpected worker count: %d", len(cfg.Workers))
	}
	if !filepath.IsAbs(cfg.Workers[0].Entry) {
		t.Fatalf("worker entry path should be absolute: %s", cfg.Workers[0].Entry)
	}
	if len(cfg.Workers[0].Permissions.Net) != 1 || cfg.Workers[0].Permissions.Net[0] != "*" {
		t.Fatalf("unexpected default net permissions: %#v", cfg.Workers[0].Permissions.Net)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "edge.yaml")
	if err := os.WriteFile(configPath, []byte(`
server:
  port: 70000
workers:
  - name: bad
    entry: ./workers/bad.ts
    route_prefix: bad-prefix
`), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	_, err := Load(configPath)
	if err == nil {
		t.Fatalf("expected validation error")
	}
	if !strings.Contains(err.Error(), "server.port") && !strings.Contains(err.Error(), "route_prefix") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}
