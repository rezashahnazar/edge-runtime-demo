package runtime

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"edge-runtime-demo/internal/config"
)

type PoolManager struct {
	requestTimeout time.Duration
	pools          map[string]*workerPool
	logger         *log.Logger
}

type workerPool struct {
	worker     config.WorkerConfig
	available  chan *Process
	bridgePath string
	workDir    string
	logger     *log.Logger
	nextProcID uint64

	mu        sync.Mutex
	closed    bool
	processes map[string]*Process
}

func NewPoolManager(cfg *config.Config, bridgePath string, workDir string, logger *log.Logger) (*PoolManager, error) {
	if _, err := exec.LookPath("deno"); err != nil {
		return nil, fmt.Errorf("deno binary not found in PATH. install with: brew install deno")
	}

	absBridgePath, err := filepath.Abs(bridgePath)
	if err != nil {
		return nil, fmt.Errorf("resolve bridge path: %w", err)
	}

	manager := &PoolManager{
		requestTimeout: time.Duration(cfg.Runtime.RequestTimeoutMS) * time.Millisecond,
		pools:          map[string]*workerPool{},
		logger:         logger,
	}

	for _, worker := range cfg.Workers {
		pool, err := newWorkerPool(worker, cfg.Runtime.PoolSizePerWorker, absBridgePath, workDir, logger)
		if err != nil {
			manager.Close()
			return nil, fmt.Errorf("init worker pool %s: %w", worker.Name, err)
		}
		manager.pools[worker.Name] = pool
	}

	return manager, nil
}

func (m *PoolManager) Dispatch(ctx context.Context, worker config.WorkerConfig, payload FetchRequestPayload) (FetchResponsePayload, string, error) {
	pool, ok := m.pools[worker.Name]
	if !ok {
		return FetchResponsePayload{}, "", fmt.Errorf("worker pool not found for %s", worker.Name)
	}

	process, err := pool.borrow(ctx)
	if err != nil {
		return FetchResponsePayload{}, "", fmt.Errorf("borrow worker process: %w", err)
	}
	processID := process.ID()

	response, err := process.Fetch(ctx, payload, m.requestTimeout)
	if err != nil {
		replacement, recycleErr := pool.recycle(process)
		if recycleErr != nil {
			if m.logger != nil {
				m.logger.Printf("component=pool worker=%s process_id=%s recycle_error=%q", worker.Name, processID, recycleErr.Error())
			}
			return FetchResponsePayload{}, processID, err
		}
		pool.release(replacement)
		return FetchResponsePayload{}, processID, err
	}

	pool.release(process)
	return response, processID, nil
}

func (m *PoolManager) Close() {
	for _, pool := range m.pools {
		pool.close()
	}
}

func newWorkerPool(worker config.WorkerConfig, size int, bridgePath string, workDir string, logger *log.Logger) (*workerPool, error) {
	pool := &workerPool{
		worker:     worker,
		available:  make(chan *Process, size),
		bridgePath: bridgePath,
		workDir:    workDir,
		logger:     logger,
		processes:  map[string]*Process{},
	}

	for i := 0; i < size; i++ {
		process, err := pool.startProcess()
		if err != nil {
			pool.close()
			return nil, err
		}
		pool.available <- process
	}

	return pool, nil
}

func (p *workerPool) startProcess() (*Process, error) {
	idNum := atomic.AddUint64(&p.nextProcID, 1)
	processID := fmt.Sprintf("%s-%d", p.worker.Name, idNum)

	process, err := StartProcess(
		p.worker.Name,
		processID,
		p.worker.Entry,
		p.bridgePath,
		p.worker.Permissions.Net,
		p.worker.Env,
		p.workDir,
		p.logger,
	)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		process.Close()
		return nil, fmt.Errorf("worker pool is closed")
	}
	p.processes[process.ID()] = process
	return process, nil
}

func (p *workerPool) borrow(ctx context.Context) (*Process, error) {
	select {
	case process := <-p.available:
		if process == nil {
			return nil, fmt.Errorf("worker pool unavailable")
		}
		return process, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *workerPool) release(process *Process) {
	if process == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		process.Close()
		return
	}
	p.available <- process
}

func (p *workerPool) recycle(dead *Process) (*Process, error) {
	dead.Close()

	p.mu.Lock()
	delete(p.processes, dead.ID())
	p.mu.Unlock()

	fresh, err := p.startProcess()
	if err != nil {
		return nil, fmt.Errorf("restart worker process after failure: %w", err)
	}
	return fresh, nil
}

func (p *workerPool) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	all := make([]*Process, 0, len(p.processes))
	for _, process := range p.processes {
		all = append(all, process)
	}
	p.processes = map[string]*Process{}
	p.mu.Unlock()

	for _, process := range all {
		process.Close()
	}
}
