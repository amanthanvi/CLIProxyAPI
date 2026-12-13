package cliproxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/redisqueue"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// Only the activated service has a private maintenance socket. No management
// endpoint, credential or usage content is exposed to remote clients.
func (s *Service) serveHandoff(ctx context.Context, stop context.CancelFunc) (func(), error) {
	dir := os.Getenv("RUNTIME_DIRECTORY")
	if dir == "" {
		return func() {}, nil
	}
	info, err := os.Lstat(dir)
	if err != nil || !filepath.IsAbs(dir) || !info.IsDir() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("unsafe handoff runtime directory")
	}
	path := filepath.Join(dir, "handoff.sock")
	if old, err := os.Lstat(path); err == nil && old.Mode()&os.ModeSocket != 0 && old.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	go func() {
		for {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			s.handoff(ctx, c, stop)
			_ = c.Close()
		}
	}()
	return func() { _ = ln.Close() }, nil
}

// A dropped operator or expired lease resumes the old listener. Only a
// confirmed commit asks the service to exit under its supervisor.
func (s *Service) handoff(ctx context.Context, c net.Conn, stop context.CancelFunc) {
	reader := bufio.NewReaderSize(c, 32)
	command := func(want string) bool {
		line, err := reader.ReadSlice('\n')
		return err == nil && string(line) == want+"\n"
	}
	if c.SetDeadline(time.Now().Add(10*time.Second)) != nil {
		return
	}
	first, err := reader.ReadSlice('\n')
	if err != nil {
		return
	}
	if string(first) == "prepare\n" {
		s.server.PrepareHandoff()
		_, _ = io.WriteString(c, "preparing\n")
		return
	}
	if string(first) != "hold\n" {
		return
	}
	busy := func() { _, _ = io.WriteString(c, "busy\n") }
	if !redisqueue.BeginObservation() {
		busy()
		return
	}
	release := s.server.HoldForHandoff()
	if release == nil {
		redisqueue.EndObservation()
		busy()
		return
	}
	defer func() {
		if ctx.Err() == nil {
			release()
		}
	}()
	proofCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	err = s.coreManager.WaitAffinityIdle(proofCtx)
	if err == nil {
		err = usage.Flush(proofCtx)
	}
	hashes := redisqueue.EndObservation()
	if err != nil || hashes == nil || s.saveAffinity(true) != nil {
		busy()
		return
	}
	if _, err := io.WriteString(c, "ready\n"); err != nil || !command("proof") {
		return
	}
	if _, err := io.WriteString(c, strings.Join(hashes, " ")+"\n"); err != nil || !command("commit") {
		return
	}
	stop()
	_, _ = io.WriteString(c, "stopping\n")
}
