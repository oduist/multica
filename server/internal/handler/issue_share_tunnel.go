package handler

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Each backend replica owns its connector. Link state and revocation are shared in PostgreSQL.
type issueShareTunnel struct {
	sync.Mutex
	origin string
	done   <-chan struct{}
	cancel context.CancelFunc
}

var quickHostname = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com\b`)

func (h *Handler) startShareTunnel(ctx context.Context) (string, error) {
	t := &h.shareTunnel
	if t.origin != "" {
		select {
		case <-t.done:
		default:
			return t.origin, nil
		}
	}
	dir, err := os.MkdirTemp("", "multica-share-")
	if err != nil {
		return "", err
	}
	socket := filepath.Join(dir, "origin.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	// A private socket keeps a surviving connector isolated even if the backend crashes.
	// --url selects Quick Tunnel mode. The explicit ingress routes to the socket.
	config := filepath.Join(dir, "config.yml")
	err = os.WriteFile(config, []byte("ingress:\n  - service: unix:"+socket+"\n"), 0600)
	if err != nil {
		listener.Close()
		os.RemoveAll(dir)
		return "", err
	}
	run, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(run, "cloudflared", "tunnel", "--config", config, "--no-autoupdate", "--metrics", "127.0.0.1:0", "--url", "http://127.0.0.1:0")
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	output, err := cmd.StderrPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		listener.Close()
		os.RemoveAll(dir)
		return "", err
	}
	ready := make(chan string, 1)
	done := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(h.publicIssuePage), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second}
	go func() { _ = server.Serve(listener) }()
	go func() {
		scanner := bufio.NewScanner(output)
		announced := ""
		connected := false
		for scanner.Scan() {
			if announced == "" {
				announced = quickHostname.FindString(scanner.Text())
			}
			if !connected && announced != "" && strings.Contains(scanner.Text(), "Registered tunnel connection") {
				connected = true
				ready <- announced
			}
		}
		_ = cmd.Wait()
		_ = server.Close()
		os.RemoveAll(dir)
		cancel()
		close(done)
		if announced != "" {
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_, _ = h.DB.Exec(cleanup, "DELETE FROM issue_public_link WHERE origin=$1", announced)
		}
	}()
	select {
	case origin := <-ready:
		t.origin, t.done, t.cancel = origin, done, cancel
		go h.maintainShareTunnel(run, origin, cancel)
		return origin, nil
	case <-done:
		return "", errors.New("cloudflared stopped")
	case <-ctx.Done():
		cancel()
		return "", ctx.Err()
	case <-time.After(25 * time.Second):
		cancel()
		return "", errors.New("cloudflared startup timed out")
	}
}

func (h *Handler) maintainShareTunnel(ctx context.Context, origin string, cancel context.CancelFunc) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		t := &h.shareTunnel
		t.Lock()
		check, stop := context.WithTimeout(ctx, 5*time.Second)
		tag, err := h.DB.Exec(check, `UPDATE issue_public_link SET lease_until=now()+interval '1 minute'
   WHERE origin=$1 AND expires_at>now() AND lease_until>now()`, origin)
		stop()
		idle := err != nil || tag.RowsAffected() == 0
		if idle && t.origin == origin {
			t.origin = ""
		}
		t.Unlock()
		if idle {
			return
		}
	}
}

// CloseIssueShareTunnel releases the child process before the backend exits.
func (h *Handler) CloseIssueShareTunnel() {
	t := &h.shareTunnel
	t.Lock()
	defer t.Unlock()
	if t.cancel != nil {
		t.cancel()
		<-t.done
	}
}
