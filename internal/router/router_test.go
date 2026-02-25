package router

import (
	"testing"

	"edge-runtime-demo/internal/config"
)

func TestRouterMatchesLongestPrefix(t *testing.T) {
	t.Parallel()

	r := New([]config.WorkerConfig{
		{Name: "root", RoutePrefix: "/"},
		{Name: "api", RoutePrefix: "/api"},
		{Name: "apiV1", RoutePrefix: "/api/v1"},
	})

	matched, ok := r.Match("/api/v1/users")
	if !ok {
		t.Fatalf("expected route match")
	}
	if matched.Name != "apiV1" {
		t.Fatalf("expected apiV1, got %s", matched.Name)
	}
}

func TestRouterNoMatch(t *testing.T) {
	t.Parallel()

	r := New([]config.WorkerConfig{{Name: "hello", RoutePrefix: "/hello"}})
	_, ok := r.Match("/world")
	if ok {
		t.Fatalf("expected no route match")
	}
}
