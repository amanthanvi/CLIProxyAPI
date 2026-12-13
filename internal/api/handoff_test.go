package api

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

func newHandoffTestServer(t *testing.T) *Server {
	t.Helper()
	listener, errListen := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if errListen != nil {
		t.Fatal(errListen)
	}
	s := &Server{
		server:          &http.Server{},
		muxBaseListener: listener,
		muxHTTPListener: newMuxListener(listener.Addr(), 1),
		handoff:         &handoffGate{listener: listener},
	}
	t.Cleanup(func() { _ = s.Stop(t.Context()) })
	return s
}

func handoffTestDial(t *testing.T, addr net.Addr) net.Conn {
	t.Helper()
	conn, errDial := net.DialTimeout("tcp", addr.String(), 3*time.Second)
	if errDial != nil {
		t.Fatal(errDial)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if errDeadline := conn.SetDeadline(time.Now().Add(3 * time.Second)); errDeadline != nil {
		t.Fatal(errDeadline)
	}
	return conn
}

func TestHandoffUnavailableWithoutActivatedListener(t *testing.T) {
	for name, s := range map[string]*Server{"nil": nil, "standalone": {server: &http.Server{}}} {
		t.Run(name, func(t *testing.T) {
			if release := s.HoldForHandoff(); release != nil {
				defer release()
				t.Fatal("handoff available without an activated listener")
			}
		})
	}
}

func TestHandoffBusyPreservesKeepAlive(t *testing.T) {
	s := newHandoffTestServer(t)
	idle := make(chan struct{}, 1)
	s.server.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateIdle {
			select {
			case idle <- struct{}{}:
			default:
			}
		}
	}
	s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Method)
	})
	listener, mux, gate := s.muxBaseListener, s.muxHTTPListener, s.handoff
	go func() { _ = s.acceptMuxConnections(listener, mux, gate) }()
	go func() { _ = s.server.Serve(mux) }()

	conn := handoffTestDial(t, listener.Addr())
	reader := bufio.NewReader(conn)
	request := func(method string) {
		t.Helper()
		if _, errWrite := fmt.Fprintf(conn, "%s / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 0\r\n\r\n", method); errWrite != nil {
			t.Fatal(errWrite)
		}
		resp, errResponse := http.ReadResponse(reader, nil)
		if errResponse != nil {
			t.Fatal(errResponse)
		}
		body, errBody := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || string(body) != method || errBody != nil {
			t.Fatalf("response status = %d, body = %q, error = %v", resp.StatusCode, body, errBody)
		}
	}
	request("GET")
	select {
	case <-idle:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP connection did not become idle")
	}

	if release := s.HoldForHandoff(); release != nil {
		defer release()
		t.Fatal("hold succeeded while a connection was still open")
	}
	request("POST")
}

func TestHandoffAbortResumesAccepting(t *testing.T) {
	s := newHandoffTestServer(t)
	release := s.HoldForHandoff()
	if release == nil {
		t.Fatal("idle listener rejected handoff")
	}
	defer release()
	gate, done := s.handoff, s.muxHTTPListener.closeCh
	accepted := make(chan error, 1)
	go func() {
		conn, err := gate.accept(done)
		if conn != nil {
			defer func() { _ = conn.Close() }()
			_, err = io.WriteString(conn, "resumed")
		}
		accepted <- err
	}()
	client := handoffTestDial(t, s.muxBaseListener.Addr())
	release()
	release()

	body, errRead := io.ReadAll(client)
	if errRead != nil || string(body) != "resumed" {
		t.Fatalf("resumed connection body = %q, error = %v", body, errRead)
	}
	if errAccept := <-accepted; errAccept != nil {
		t.Fatal(errAccept)
	}
}

func TestHandoffCloseLeavesQueuedConnectionForReplacement(t *testing.T) {
	s := newHandoffTestServer(t)
	file, errFile := s.handoff.listener.File()
	if errFile != nil {
		t.Fatal(errFile)
	}
	copy, errCopy := net.FileListener(file)
	_ = file.Close()
	if errCopy != nil {
		t.Fatal(errCopy)
	}
	t.Cleanup(func() { _ = copy.Close() })

	release := s.HoldForHandoff()
	if release == nil {
		t.Fatal("idle listener rejected handoff")
	}
	defer release()

	listener, mux, gate := s.muxBaseListener, s.muxHTTPListener, s.handoff
	client := handoffTestDial(t, listener.Addr())
	if _, errWrite := io.WriteString(client, "queued"); errWrite != nil {
		t.Fatal(errWrite)
	}
	// Delay closing the raw listener to test a late-scheduled accept loop.
	mux.inFlight.Add(1)
	finishClose := sync.OnceFunc(mux.inFlight.Done)
	defer finishClose()
	stopDone := make(chan error, 1)
	go func() { stopDone <- s.Stop(t.Context()) }()
	select {
	case <-mux.closeCh:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not close mux listener")
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- s.acceptMuxConnections(listener, mux, gate) }()
	select {
	case errAccept := <-serveDone:
		if !errors.Is(errAccept, net.ErrClosed) {
			t.Fatalf("old accept loop exited with %v", errAccept)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("old accept loop did not stop")
	}
	finishClose()
	if errStop := <-stopDone; errStop != nil {
		t.Fatal(errStop)
	}

	replacement := copy.(*net.TCPListener)
	if errDeadline := replacement.SetDeadline(time.Now().Add(3 * time.Second)); errDeadline != nil {
		t.Fatal(errDeadline)
	}
	conn, errAccept := replacement.Accept()
	if errAccept != nil {
		t.Fatal(errAccept)
	}
	defer func() { _ = conn.Close() }()
	if errDeadline := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); errDeadline != nil {
		t.Fatal(errDeadline)
	}
	body := make([]byte, len("queued"))
	if _, errRead := io.ReadFull(conn, body); errRead != nil || string(body) != "queued" {
		t.Fatalf("replacement received %q, error = %v", body, errRead)
	}
}
