package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	defaultHost              = "127.0.0.1"
	defaultPort              = 8787
	defaultRequestTimeoutMS  = 3000
	defaultPoolSizePerWorker = 2
)

type Config struct {
	Server  ServerConfig   `yaml:"server"`
	Runtime RuntimeConfig  `yaml:"runtime"`
	Workers []WorkerConfig `yaml:"workers"`
}

type ServerConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type RuntimeConfig struct {
	RequestTimeoutMS  int `yaml:"request_timeout_ms"`
	PoolSizePerWorker int `yaml:"pool_size_per_worker"`
}

type WorkerConfig struct {
	Name        string            `yaml:"name"`
	Entry       string            `yaml:"entry"`
	RoutePrefix string            `yaml:"route_prefix"`
	Env         map[string]string `yaml:"env"`
	Permissions WorkerPermissions `yaml:"permissions"`
}

type WorkerPermissions struct {
	Net []string `yaml:"net"`
}

func Load(path string) (*Config, error) {
	bytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(bytes, &cfg); err != nil {
		return nil, fmt.Errorf("parse config yaml: %w", err)
	}

	applyDefaults(&cfg)
	configDir := filepath.Dir(path)
	if err := normalizeAndValidate(&cfg, configDir); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Server.Host == "" {
		cfg.Server.Host = defaultHost
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = defaultPort
	}
	if cfg.Runtime.RequestTimeoutMS <= 0 {
		cfg.Runtime.RequestTimeoutMS = defaultRequestTimeoutMS
	}
	if cfg.Runtime.PoolSizePerWorker <= 0 {
		cfg.Runtime.PoolSizePerWorker = defaultPoolSizePerWorker
	}
	for i := range cfg.Workers {
		if cfg.Workers[i].Env == nil {
			cfg.Workers[i].Env = map[string]string{}
		}
		if len(cfg.Workers[i].Permissions.Net) == 0 {
			cfg.Workers[i].Permissions.Net = []string{"*"}
		}
	}
}

func normalizeAndValidate(cfg *Config, configDir string) error {
	if len(cfg.Workers) == 0 {
		return errors.New("at least one worker must be configured")
	}

	if cfg.Server.Port < 1 || cfg.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535, got %d", cfg.Server.Port)
	}

	seenNames := map[string]struct{}{}
	seenPrefixes := map[string]struct{}{}

	for i := range cfg.Workers {
		w := &cfg.Workers[i]
		if strings.TrimSpace(w.Name) == "" {
			return errors.New("worker.name cannot be empty")
		}
		if _, exists := seenNames[w.Name]; exists {
			return fmt.Errorf("worker.name must be unique, duplicate: %s", w.Name)
		}
		seenNames[w.Name] = struct{}{}

		if strings.TrimSpace(w.Entry) == "" {
			return fmt.Errorf("worker.entry cannot be empty for worker %s", w.Name)
		}
		if !filepath.IsAbs(w.Entry) {
			w.Entry = filepath.Clean(filepath.Join(configDir, w.Entry))
		}

		if !strings.HasPrefix(w.RoutePrefix, "/") {
			return fmt.Errorf("worker.route_prefix must start with '/', got %q for worker %s", w.RoutePrefix, w.Name)
		}
		if _, exists := seenPrefixes[w.RoutePrefix]; exists {
			return fmt.Errorf("worker.route_prefix must be unique, duplicate: %s", w.RoutePrefix)
		}
		seenPrefixes[w.RoutePrefix] = struct{}{}
	}

	sort.Slice(cfg.Workers, func(i, j int) bool {
		return len(cfg.Workers[i].RoutePrefix) > len(cfg.Workers[j].RoutePrefix)
	})

	return nil
}
