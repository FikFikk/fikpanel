package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// isMetadataOrLinkLocalIP memeriksa apakah alamat IP merupakan link-local / cloud metadata (169.254.0.0/16, fe80::/10, 0.0.0.0/8)
func isMetadataOrLinkLocalIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// Blokir rentang khusus 100.64.0.0/10 (CGNAT / metadata internal tertentu) dan 169.254.0.0/16 eksplisit
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		if ip4[0] == 0 {
			return true
		}
	}
	return false
}

// isPrivateOrLoopbackIP memeriksa apakah alamat IP adalah loopback atau jaringan privat RFC1918/ULA
func isPrivateOrLoopbackIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || isMetadataOrLinkLocalIP(ip)
}

// newSSRFSafeTransport membangun http.Transport yang menolak koneksi ke IP metadata/link-local (dan opsional loopback/privat)
func newSSRFSafeTransport(blockPrivate bool) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("alamat tujuan tidak valid: %w", err)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("gagal menyelesaikan DNS host %s: %w", host, err)
			}
			var safeIP net.IP
			for _, ipAddr := range ips {
				if isMetadataOrLinkLocalIP(ipAddr.IP) {
					return nil, fmt.Errorf("koneksi ke alamat link-local/metadata (%s) diblokir demi keamanan", ipAddr.IP.String())
				}
				if blockPrivate && isPrivateOrLoopbackIP(ipAddr.IP) {
					return nil, fmt.Errorf("koneksi ke alamat loopback/privat (%s) diblokir demi keamanan", ipAddr.IP.String())
				}
				if safeIP == nil {
					safeIP = ipAddr.IP
				}
			}
			// Sambungkan langsung ke IP yang telah terverifikasi (mencegah DNS rebinding)
			return dialer.DialContext(ctx, network, net.JoinHostPort(safeIP.String(), port))
		},
	}
}

// newSSRFSafeClient membangun klien HTTP dengan proteksi anti-SSRF serta pemeriksaan redirect yang ketat
func newSSRFSafeClient(timeout time.Duration, blockPrivate bool, allowRedirects bool) *http.Client {
	tr := newSSRFSafeTransport(blockPrivate)
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !allowRedirects {
				return http.ErrUseLastResponse
			}
			if len(via) >= 5 {
				return fmt.Errorf("terlalu banyak pengalihan (maksimal 5)")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return fmt.Errorf("skema redirect tidak diizinkan: %s", scheme)
			}
			// Cegah redirect dari target publik ke alamat loopback/privat/metadata
			host := req.URL.Hostname()
			if ips, err := net.LookupIP(host); err == nil {
				for _, ip := range ips {
					if isMetadataOrLinkLocalIP(ip) {
						return fmt.Errorf("redirect ke alamat metadata/link-local diblokir")
					}
					// Bila hop awal bukan loopback, tolak redirect menuju loopback atau IP privat
					if len(via) > 0 {
						origHost := via[0].URL.Hostname()
						origIP := net.ParseIP(origHost)
						origLocal := origHost == "localhost" || (origIP != nil && isPrivateOrLoopbackIP(origIP))
						if !origLocal && isPrivateOrLoopbackIP(ip) {
							return fmt.Errorf("redirect dari publik ke alamat internal (%s) diblokir", ip.String())
						}
					}
				}
			}
			return nil
		},
	}
}
