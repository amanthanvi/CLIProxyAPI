//go:build !linux

package api

import "net"

func listenTCP(addr string) (net.Listener, bool, error) {
	listener, errListen := net.Listen("tcp", addr)
	return listener, false, errListen
}
