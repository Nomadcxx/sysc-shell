package services

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// socksServer answers one connection with reply and reports what it was sent.
func socksServer(t *testing.T, reply []byte, hang bool) (string, <-chan []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan []byte, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 3)
		_, _ = io.ReadFull(conn, buf)
		got <- buf
		if hang {
			_, _ = io.Copy(io.Discard, conn) // until the probe gives up
			return
		}
		_, _ = conn.Write(reply)
	}()
	return l.Addr().String(), got
}

func TestProbeSOCKSOffersAPasswordLogin(t *testing.T) {
	addr, got := socksServer(t, []byte{5, 2}, false)
	if err := ProbeSOCKS(context.Background(), addr); err != nil {
		t.Fatal(err)
	}
	if sent := <-got; !bytes.Equal(sent, []byte{5, 1, 2}) {
		t.Fatalf("sent % x, want 05 01 02", sent)
	}
}

func TestProbeSOCKSFailures(t *testing.T) {
	for name, reply := range map[string][]byte{"refused": {5, 0xff}, "short": {5}, "not SOCKS": []byte("HT"), "nothing": nil} {
		addr, _ := socksServer(t, reply, false)
		if err := ProbeSOCKS(context.Background(), addr); err == nil {
			t.Errorf("%s reply passed", name)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	if err := ProbeSOCKS(context.Background(), l.Addr().String()); err == nil {
		t.Error("a closed port passed")
	}
	addr, _ := socksServer(t, nil, true)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := ProbeSOCKS(ctx, addr); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("a silent proxy gave %v after %v", err, time.Since(start))
	}
	if socksProbeTimeout != 5*time.Second {
		t.Errorf("probe limit = %v, want 5s", socksProbeTimeout)
	}
}
