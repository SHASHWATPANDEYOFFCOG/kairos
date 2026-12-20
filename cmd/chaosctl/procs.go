package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// proc is a restartable child process (a kairos-server node or a chaos
// worker). kill is abrupt: on Linux SIGKILL, on Windows TerminateProcess,
// either way no deferred cleanup, no lease release, no drain.
type proc struct {
	name string
	path string
	args []string
	env  []string
	log  string

	mu      sync.Mutex
	cmd     *exec.Cmd
	exited  chan struct{}
	running bool
}

func (p *proc) start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return nil
	}
	f, err := os.OpenFile(p.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(p.path, p.args...)
	cmd.Env = append(os.Environ(), p.env...)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return fmt.Errorf("start %s: %w", p.name, err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); _ = f.Close(); close(exited) }()
	p.cmd, p.exited, p.running = cmd, exited, true
	return nil
}

// kill terminates the process immediately and waits for it to be gone.
func (p *proc) kill() {
	p.mu.Lock()
	cmd, exited, running := p.cmd, p.exited, p.running
	p.running = false
	p.mu.Unlock()
	if !running {
		return
	}
	_ = cmd.Process.Kill()
	<-exited
}

// stop asks for a graceful exit (os.Interrupt is not deliverable on Windows,
// so this falls back to kill there) and waits up to d.
func (p *proc) stop(d time.Duration) {
	p.mu.Lock()
	cmd, exited, running := p.cmd, p.exited, p.running
	p.mu.Unlock()
	if !running {
		return
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		p.kill()
		return
	}
	select {
	case <-exited:
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
	case <-time.After(d):
		p.kill()
	}
}

func (p *proc) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running {
		return false
	}
	select {
	case <-p.exited:
		p.running = false
		return false
	default:
		return true
	}
}

// node is one kairos-server replica with its own database proxy.
type node struct {
	*proc
	id    string
	url   string
	proxy *pgProxy
}

func newNode(i int, bin, outDir, apiURL, schedURL, jwtKey string, proxy *pgProxy, port int) *node {
	id := fmt.Sprintf("node-%d", i)
	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	return &node{
		id: id, url: url, proxy: proxy,
		proc: &proc{
			name: id, path: filepath.Join(bin, exe("kairos-server")), log: filepath.Join(outDir, id+".log"),
			env: []string{
				"NODE_ID=" + id,
				fmt.Sprintf("HTTP_ADDR=127.0.0.1:%d", port),
				"RPC_ADVERTISE_ADDR=" + url,
				"DATABASE_URL_API=" + viaProxy(apiURL, proxy.addr()),
				"DATABASE_URL_SCHEDULER=" + viaProxy(schedURL, proxy.addr()),
				"JWT_SIGNING_KEY=" + jwtKey,
				"CHAOS_MODE=true",
				"ENQUEUE_RATE_PER_KEY=1000",
			},
		},
	}
}

func (n *node) waitReady(ctx context.Context, d time.Duration) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, n.url+"/readyz", nil)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("%s not ready after %v (see %s)", n.id, d, n.log)
}

// pause makes the node's scheduler a zombie for d via the CHAOS_MODE endpoint.
func (n *node) pause(d time.Duration) error {
	resp, err := http.Post(fmt.Sprintf("%s/chaos/pause?seconds=%d", n.url, int(d.Seconds())), "text/plain", nil)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("pause %s: HTTP %d", n.id, resp.StatusCode)
	}
	return nil
}
