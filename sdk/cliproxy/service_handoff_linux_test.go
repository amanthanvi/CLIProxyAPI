package cliproxy

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHandoffControl(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RUNTIME_DIRECTORY", dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &Service{}
	if err := os.Chmod(dir, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := s.serveHandoff(ctx, cancel); err == nil {
		t.Fatal("accepted shared runtime directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	closeControl, err := s.serveHandoff(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer closeControl()
	path := filepath.Join(dir, "handoff.sock")
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unexpected control permissions")
	}
	for _, cmd := range []string{"commit\n", "hold\n", "proof\n"} {
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, _ = conn.Write([]byte(cmd))
		var b [32]byte
		n, _ := conn.Read(b[:])
		_ = conn.Close()
		if ctx.Err() != nil || (cmd == "hold\n" && string(b[:n]) != "busy\n") || (cmd != "hold\n" && n != 0) {
			t.Fatalf("unexpected response to %q", cmd)
		}
	}
}
