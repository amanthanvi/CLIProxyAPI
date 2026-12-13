package api

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// The supervisor retains a copy of the listener. Stop accepting only at an
// empty boundary, including sockets between Accept, protocol sniff and HTTP.
type handoffGate struct {
	listener *net.TCPListener
	mu       sync.Mutex
	open     atomic.Int64
	resume   chan struct{}
	held     atomic.Bool
}

type handoffConn struct {
	net.Conn
	gate *handoffGate
	once sync.Once
}

func (c *handoffConn) release() { c.once.Do(func() { c.gate.open.Add(-1) }) }
func (c *handoffConn) Close() error {
	err := c.Conn.Close()
	c.release()
	return err
}

func (g *handoffGate) accept(done <-chan struct{}) (net.Conn, error) {
	for {
		g.mu.Lock()
		if resume := g.resume; resume != nil {
			g.mu.Unlock()
			select {
			case <-resume:
				continue
			case <-done:
				return nil, net.ErrClosed
			}
		}
		conn, err := g.listener.Accept()
		if err == nil {
			g.open.Add(1)
			conn = &handoffConn{Conn: conn, gate: g}
		}
		g.mu.Unlock()
		if e, ok := err.(net.Error); ok && e.Timeout() && g.held.Load() {
			continue
		}
		return conn, err
	}
}

func (s *Server) idleForHandoff() bool {
	s.admission.mu.Lock()
	defer s.admission.mu.Unlock()
	return !s.admission.stopping && s.admission.active == 0 && len(s.admission.hijacked) == 0
}

// HoldForHandoff returns a release function only if no work can be lost.
// Standalone and TLS listeners do not participate in the loopback handoff.
func (s *Server) HoldForHandoff() func() {
	if s == nil {
		return nil
	}
	s.listenerMu.Lock()
	g := s.handoff
	enabled := g != nil && s.muxBaseListener == g.listener
	s.listenerMu.Unlock()
	if !enabled || !s.idleForHandoff() || !g.held.CompareAndSwap(false, true) {
		return nil
	}
	if err := g.listener.SetDeadline(time.Now()); err != nil {
		g.held.Store(false)
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.listener.SetDeadline(time.Time{}); err != nil {
		g.held.Store(false)
		return nil
	}
	if g.open.Load() != 0 || !s.idleForHandoff() {
		g.held.Store(false)
		return nil
	}
	g.resume = make(chan struct{})
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		close(g.resume)
		g.resume = nil
		g.held.Store(false)
	})
}

// PrepareHandoff lets active pools retire through normal response headers.
// Aborted preparation expires without a timer goroutine.
func (s *Server) PrepareHandoff() {
	s.admission.mu.Lock()
	s.admission.prepareUntil = time.Now().Add(5 * time.Minute)
	s.admission.mu.Unlock()
}
