package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"syscall"
	"time"
)

// IPGuard menolak IP tujuan terlarang; dipanggil SETELAH resolusi DNS sehingga tahan DNS rebinding
type IPGuard func(ip net.IP) error

// newDialer membangun dialer TCP dengan pemeriksaan IP di level socket (sebelum connect)
func newDialer(guard IPGuard) *net.Dialer {
	return &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return ErrBlockedHost
			}
			ip := net.ParseIP(host)
			if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
				return ErrBlockedHost
			}
			if guard != nil {
				if gerr := guard(ip); gerr != nil {
					return fmt.Errorf("%w: %v", ErrBlockedHost, gerr)
				}
			}
			return nil
		},
	}
}

// tlsConfig membangun konfigurasi TLS ketat; verifikasi sertifikat hanya dilonggarkan untuk loopback
func tlsConfig(host string) *tls.Config {
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	// Dovecot/Postfix lokal umumnya memakai sertifikat self-signed (snakeoil); trafik loopback tidak melewati jaringan
	if IsLoopbackHost(host) {
		cfg.InsecureSkipVerify = true // #nosec G402 -- hanya untuk loopback lokal; host jaringan tetap verifikasi penuh
	}
	return cfg
}

// dialRaw membuka koneksi TCP (+handshake TLS implisit bila diminta) ke endpoint
func dialRaw(ctx context.Context, d *net.Dialer, ep Endpoint) (net.Conn, error) {
	addr := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		if errors.Is(err, ErrBlockedHost) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if ep.Security != SecurityTLS {
		return nc, nil
	}
	tc := tls.Client(nc, tlsConfig(ep.Host))
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = nc.Close()
		return nil, fmt.Errorf("%w: TLS handshake gagal: %v", ErrUnavailable, err)
	}
	return tc, nil
}
