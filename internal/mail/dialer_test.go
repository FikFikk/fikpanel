package mail

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestDialerBlocksGuardedIP(t *testing.T) {
	guard := func(ip net.IP) error {
		if ip.IsLinkLocalUnicast() {
			return errors.New("link-local")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := dialRaw(ctx, newDialer(guard), Endpoint{Host: "169.254.169.254", Port: 993, Security: SecurityTLS})
	if !errors.Is(err, ErrBlockedHost) {
		t.Fatalf("IP metadata harus diblokir, dapat %v", err)
	}
}

func TestDialerAllowsLoopbackPlain(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	port := ln.Addr().(*net.TCPAddr).Port
	conn, err := dialRaw(ctx, newDialer(nil), Endpoint{Host: "127.0.0.1", Port: port, Security: SecurityNone})
	if err != nil {
		t.Fatalf("loopback harus diizinkan: %v", err)
	}
	_ = conn.Close()
}
