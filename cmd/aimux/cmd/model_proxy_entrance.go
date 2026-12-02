package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/modelproxy"
	"github.com/zanetworker/aimux/internal/toolgateway"
)

// sandboxEntrance is the model proxy's sandbox entrance while it runs: its listener's address and its control
// socket's path.
type sandboxEntrance struct {
	Addr, Socket string
	close        func()
}

// Close stops both listeners.
func (e *sandboxEntrance) Close() { e.close() }

// loginCacheFor is how long the owner's login is kept in memory before it is read again.
const loginCacheFor = 5 * time.Minute

// startSandboxEntrance opens the sandbox entrance on addr in front of next, and the lease control socket
// ~/.aimux/model-proxy.sock under home, only this user's. login reads the owner's login; it is read when first
// needed and kept for loginCacheFor. Both close when ctx ends or Close is called.
func startSandboxEntrance(ctx context.Context, home, addr string, next http.Handler, key string, login func(context.Context) (string, error)) (*sandboxEntrance, error) {
	leases := modelproxy.NewLeases()
	entrance, err := modelproxy.NewEntrance(next, leases, key, cachedLogin(ctx, login))
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(home, ".aimux", "model-proxy.sock")
	control, err := toolgateway.ListenOwnSocket(socket, "model proxy")
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		_ = control.Close()
		return nil, fmt.Errorf("listen for sandboxes on %s: %w", addr, err)
	}
	servers := []*http.Server{
		{Handler: modelproxy.LeaseControl(leases), ReadHeaderTimeout: 5 * time.Second},
		// A caller without a lease is refused before its body is read; one with a lease may stream for long.
		{Handler: entrance, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }},
	}
	go func() { _ = servers[0].Serve(control) }()
	go func() { _ = servers[1].Serve(ln) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			for _, s := range servers {
				_ = s.Close()
			}
		})
	}
	context.AfterFunc(ctx, stop)
	return &sandboxEntrance{Addr: ln.Addr().String(), Socket: socket, close: stop}, nil
}

// cachedLogin is login read once and kept for loginCacheFor; a failed read is not kept.
func cachedLogin(ctx context.Context, login func(context.Context) (string, error)) func() (string, error) {
	var mu sync.Mutex
	var value string
	var at time.Time
	return func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if value != "" && time.Since(at) < loginCacheFor {
			return value, nil
		}
		read, err := login(ctx)
		if err != nil {
			return "", err
		}
		if read == "" {
			return "", errors.New("the owner's login is empty")
		}
		value, at = read, time.Now()
		return value, nil
	}
}
