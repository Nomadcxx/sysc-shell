package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const socksProbeTimeout = 5 * time.Second

// ProbeSOCKS reports whether a SOCKS5 proxy that takes a username and password
// answers at addr. It sends no login, so it cannot say whether one is valid.
func ProbeSOCKS(ctx context.Context, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, socksProbeTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("services: reach proxy: %w", err)
	}
	defer conn.Close()
	// Closing is what ends a read that waits on a silent proxy.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	// Version 5, one method on offer, username and password (RFC 1928).
	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return fmt.Errorf("services: greet proxy: %w", err)
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return fmt.Errorf("services: read proxy reply: %w", err)
	}
	if reply != [2]byte{5, 2} {
		return errors.New("services: proxy refused a username and password login")
	}
	return nil
}
