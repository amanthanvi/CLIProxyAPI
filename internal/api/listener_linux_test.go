package api

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSystemdSocketKeepsBacklogAcrossRestarts(t *testing.T) {
	// systemd's default listener uses TCP, while Go defaults to Multipath TCP on Linux.
	var config net.ListenConfig
	config.SetMultipathTCP(false)
	owner, errListen := config.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if errListen != nil {
		t.Fatal(errListen)
	}
	t.Cleanup(func() { _ = owner.Close() })
	file, errFile := owner.(*net.TCPListener).File()
	if errFile != nil {
		t.Fatal(errFile)
	}
	t.Cleanup(func() { _ = file.Close() })
	addr := owner.Addr().String()

	for i := 0; i < 2; i++ {
		// The client connects while only the socket owner is running.
		conn, errDial := net.DialTimeout("tcp", addr, 3*time.Second)
		if errDial != nil {
			t.Fatal(errDial)
		}
		t.Cleanup(func() { _ = conn.Close() })
		runSystemdSocketChild(t, file, addr, "serve")
		if errDeadline := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); errDeadline != nil {
			t.Fatal(errDeadline)
		}
		body, errRead := io.ReadAll(conn)
		if errRead != nil || string(body) != "ready" {
			t.Fatalf("backlog request body = %q, error = %v", body, errRead)
		}
	}
}

func TestSystemdSocketRejectsMismatches(t *testing.T) {
	owner, errListen := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if errListen != nil {
		t.Fatal(errListen)
	}
	t.Cleanup(func() { _ = owner.Close() })
	file, errFile := owner.File()
	if errFile != nil {
		t.Fatal(errFile)
	}
	t.Cleanup(func() { _ = file.Close() })
	data, errData := os.CreateTemp(t.TempDir(), "not-a-socket")
	if errData != nil {
		t.Fatal(errData)
	}
	t.Cleanup(func() { _ = data.Close() })

	conn, errDial := net.DialTimeout("tcp", owner.Addr().String(), 3*time.Second)
	if errDial != nil {
		t.Fatal(errDial)
	}
	t.Cleanup(func() { _ = conn.Close() })
	connected, errCopy := conn.(*net.TCPConn).File()
	if errCopy != nil {
		t.Fatal(errCopy)
	}
	t.Cleanup(func() { _ = connected.Close() })

	for _, test := range []struct {
		mode, addr string
		file       *os.File
	}{
		{"wrong-pid", owner.Addr().String(), file},
		{"wrong-count", owner.Addr().String(), file},
		{"wrong-address", net.JoinHostPort("127.0.0.2", strconv.Itoa(owner.Addr().(*net.TCPAddr).Port)), file},
		{"wrong-type", owner.Addr().String(), data},
		{"connected", conn.LocalAddr().String(), connected},
	} {
		t.Run(test.mode, func(t *testing.T) {
			runSystemdSocketChild(t, test.file, test.addr, test.mode)
		})
	}
}

func runSystemdSocketChild(t *testing.T, file *os.File, addr, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSystemdSocketChild$")
	cmd.Env = append(os.Environ(), "TEST_SYSTEMD_SOCKET_MODE="+mode, "TEST_SYSTEMD_SOCKET_ADDR="+addr)
	cmd.ExtraFiles = []*os.File{file}
	if output, errRun := cmd.CombinedOutput(); errRun != nil {
		t.Fatalf("socket activation child failed: %v\n%s", errRun, output)
	}
}

func TestSystemdSocketChild(t *testing.T) {
	mode := os.Getenv("TEST_SYSTEMD_SOCKET_MODE")
	if mode == "" {
		t.Skip("socket activation subprocess")
	}
	pid, count := strconv.Itoa(os.Getpid()), "1"
	switch mode {
	case "wrong-pid":
		pid = strconv.Itoa(os.Getppid())
	case "wrong-count":
		count = "2"
	}
	t.Setenv("LISTEN_PID", pid)
	t.Setenv("LISTEN_FDS", count)
	t.Setenv("LISTEN_FDNAMES", "cliproxyapi.socket")
	listener, activated, errListen := listenTCP(os.Getenv("TEST_SYSTEMD_SOCKET_ADDR"))
	for _, key := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		if _, present := os.LookupEnv(key); present {
			t.Errorf("%s was not consumed", key)
		}
	}
	if listener != nil {
		defer func() { _ = listener.Close() }()
	}
	if mode != "serve" {
		want := map[string]string{
			"wrong-pid":     "for this process",
			"wrong-count":   "exactly one descriptor",
			"wrong-address": "does not match the configured bind address",
			"wrong-type":    "requires a listening TCP socket",
			"connected":     "requires a listening TCP socket",
		}[mode]
		if errListen == nil || !strings.Contains(errListen.Error(), want) || listener != nil || activated {
			t.Fatalf("activation result = %v, %v, %v", listener, activated, errListen)
		}
		return
	}
	if errListen != nil || !activated {
		t.Fatalf("activation result = %v, %v, %v", listener, activated, errListen)
	}
	conn, errAccept := listener.Accept()
	if errAccept != nil {
		t.Fatal(errAccept)
	}
	defer func() { _ = conn.Close() }()
	if _, errWrite := io.WriteString(conn, "ready"); errWrite != nil {
		t.Fatal(errWrite)
	}
}
