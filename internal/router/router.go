package router

import (
	"sort"
	"strings"

	"edge-runtime-demo/internal/config"
)

type Router struct {
	workers []config.WorkerConfig
}

func New(workers []config.WorkerConfig) *Router {
	cloned := make([]config.WorkerConfig, len(workers))
	copy(cloned, workers)
	sort.Slice(cloned, func(i, j int) bool {
		return len(cloned[i].RoutePrefix) > len(cloned[j].RoutePrefix)
	})
	return &Router{workers: cloned}
}

func (r *Router) Match(path string) (config.WorkerConfig, bool) {
	for _, worker := range r.workers {
		if hasRoutePrefix(path, worker.RoutePrefix) {
			return worker, true
		}
	}
	return config.WorkerConfig{}, false
}

func hasRoutePrefix(path, prefix string) bool {
	if prefix == "/" {
		return true
	}
	if path == prefix {
		return true
	}
	if strings.HasPrefix(path, prefix+"/") {
		return true
	}
	return false
}
