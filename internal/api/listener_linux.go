package api

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func listenTCP(addr string) (net.Listener, bool, error) {
	pid, hasPID := os.LookupEnv("LISTEN_PID")
	count, hasCount := os.LookupEnv("LISTEN_FDS")
	_, hasNames := os.LookupEnv("LISTEN_FDNAMES")
	if !hasPID && !hasCount && !hasNames {
		listener, errListen := net.Listen("tcp", addr)
		return listener, false, errListen
	}
	// The descriptor belongs to this start only. Never pass activation to a child.
	_ = os.Unsetenv("LISTEN_PID")
	_ = os.Unsetenv("LISTEN_FDS")
	_ = os.Unsetenv("LISTEN_FDNAMES")

	if pid != strconv.Itoa(os.Getpid()) {
		return nil, false, fmt.Errorf("systemd socket activation requires LISTEN_PID for this process")
	}
	if count != "1" {
		return nil, false, fmt.Errorf("systemd socket activation requires exactly one descriptor")
	}
	expected, errParse := netip.ParseAddrPort(addr)
	if errParse != nil {
		return nil, false, fmt.Errorf("systemd socket activation requires a numeric bind address")
	}
	const fd = 3 // SD_LISTEN_FDS_START
	listening, errListening := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	protocol, errProtocol := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if errListening != nil || listening != 1 || errProtocol != nil ||
		(protocol != unix.IPPROTO_TCP && protocol != unix.IPPROTO_MPTCP) {
		return nil, false, fmt.Errorf("systemd socket activation requires a listening TCP socket")
	}

	unix.CloseOnExec(fd)
	file := os.NewFile(fd, "systemd-listener")
	// FileListener duplicates the descriptor. Closing either of our copies
	// leaves systemd's copy and its backlog intact.
	listener, errListen := net.FileListener(file)
	errClose := file.Close()
	if errListen != nil {
		return nil, false, fmt.Errorf("open systemd listener: %w", errListen)
	}
	if errClose != nil {
		_ = listener.Close()
		return nil, false, fmt.Errorf("close inherited systemd descriptor: %w", errClose)
	}
	tcpListener, isTCP := listener.(*net.TCPListener)
	if !isTCP || tcpListener.Addr().(*net.TCPAddr).AddrPort() != expected {
		_ = listener.Close()
		return nil, false, fmt.Errorf("systemd listener does not match the configured bind address")
	}
	return listener, true, nil
}
