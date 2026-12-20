package mailserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// vhostFileState menyimpan snapshot berkas atau symlink vhost sebelum diubah agar rollback berjalan utuh.
type vhostFileState struct {
	exists     bool
	isSymlink  bool
	linkTarget string
	content    []byte
	perm       os.FileMode
}

// captureVhostState merekam keadaan berkas atau symlink saat ini untuk kebutuhan rollback.
func captureVhostState(path string) (vhostFileState, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return vhostFileState{}, nil
		}
		return vhostFileState{}, fmt.Errorf("gagal memeriksa status berkas vhost %s: %w", path, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return vhostFileState{}, fmt.Errorf("gagal membaca target symlink %s: %w", path, err)
		}
		return vhostFileState{
			exists:     true,
			isSymlink:  true,
			linkTarget: target,
		}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return vhostFileState{}, fmt.Errorf("gagal mencadangkan berkas vhost %s: %w", path, err)
	}
	return vhostFileState{
		exists:  true,
		content: data,
		perm:    fi.Mode().Perm(),
	}, nil
}

// createAtomicSymlink membuat symlink sementara lalu mengganti tujuan secara atomik agar tautan lama tetap utuh bila gagal.
func createAtomicSymlink(target, linkPath string) error {
	if fi, err := os.Lstat(linkPath); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			if existing, readErr := os.Readlink(linkPath); readErr == nil && existing == target {
				return nil
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gagal memeriksa tautan vhost %s: %w", linkPath, err)
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return fmt.Errorf("gagal membangkitkan nama symlink sementara: %w", err)
	}
	tmpLink := filepath.Join(filepath.Dir(linkPath), ".fikpanel-link-"+hex.EncodeToString(suffix[:]))
	if err := os.Symlink(target, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, linkPath); err != nil {
		_ = os.Remove(tmpLink)
		return fmt.Errorf("gagal mengganti tautan vhost %s secara atomik: %w", linkPath, err)
	}
	return nil
}

// restoreVhostState mengembalikan berkas atau symlink vhost ke snapshot sebelumnya.
func restoreVhostState(path string, state vhostFileState) error {
	if !state.exists {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if state.isSymlink {
		return createAtomicSymlink(state.linkTarget, path)
	}
	perm := state.perm
	if perm == 0 {
		perm = 0644
	}
	return WriteFileAtomic(path, state.content, perm)
}

// rollbackVhost memulihkan sites-enabled dan sites-available ke snapshot sebelumnya serta menggabungkan seluruh error rollback.
func rollbackVhost(enabPath string, prevEnab vhostFileState, availPath string, prevAvail vhostFileState) error {
	var errs []error
	if err := restoreVhostState(enabPath, prevEnab); err != nil {
		errs = append(errs, fmt.Errorf("gagal memulihkan %s: %w", filepath.Base(enabPath), err))
	}
	if err := restoreVhostState(availPath, prevAvail); err != nil {
		errs = append(errs, fmt.Errorf("gagal memulihkan %s: %w", filepath.Base(availPath), err))
	}
	return errors.Join(errs...)
}

// createVhostLink menautkan vhost dari sites-available ke sites-enabled secara atomik; di Windows tanpa hak symlink memakai salinan atomik.
func createVhostLink(availPath, enabPath string, content []byte) error {
	err := createAtomicSymlink(availPath, enabPath)
	if err == nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		if copyErr := WriteFileAtomic(enabPath, content, 0644); copyErr != nil {
			return fmt.Errorf("gagal membuat tautan (%w) maupun salinan vhost di Windows: %v", err, copyErr)
		}
		return nil
	}
	return fmt.Errorf("gagal membuat symlink vhost webmail: %w", err)
}

// renderWebmailLocations menghasilkan blok location terisolasi agar API dan SPA admin tidak dapat diakses lewat domain webmail.
func renderWebmailLocations(panelPort int) string {
	return fmt.Sprintf(`    location = / {
        return 302 /webmail/;
    }

    location = /webmail {
        return 302 /webmail/;
    }

    location /webmail/api/events {
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
    }

    location /webmail/ {
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        client_max_body_size 30m;
    }

    location /assets/ {
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    location = /favicon.svg {
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
    }

    # Blokir seluruh akses ke API admin panel melalui hostname webmail
    location /api/ {
        return 404;
    }

    # Blokir fallback ke SPA panel admin
    location / {
        return 404;
    }
`, panelPort, panelPort, panelPort, panelPort)
}

// RenderWebmailNginxVhost menghasilkan virtual host Nginx terisolasi untuk portal webmail standalone.
func RenderWebmailNginxVhost(webmailHost string, panelPort int, certPath, keyPath string) (string, error) {
	host, err := NormalizeDomain(webmailHost)
	if err != nil {
		return "", fmt.Errorf("hostname webmail tidak valid: %w", err)
	}
	if panelPort < 1 || panelPort > 65535 {
		return "", errors.New("port panel harus berada di antara 1 sampai 65535")
	}

	hasCert := certPath != ""
	hasKey := keyPath != ""
	if hasCert != hasKey {
		return "", errors.New("path sertifikat dan kunci privat TLS harus diisi bersamaan atau dikosongkan keduanya")
	}
	if hasCert {
		if err := validateConfigPath("path sertifikat TLS webmail", certPath); err != nil {
			return "", err
		}
		if err := validateConfigPath("path kunci privat TLS webmail", keyPath); err != nil {
			return "", err
		}
	}

	locations := renderWebmailLocations(panelPort)
	var b strings.Builder
	b.WriteString("# Virtual host webmail standalone terisolasi yang dikelola FikPanel\n")

	if !hasCert {
		b.WriteString("server {\n")
		b.WriteString("    listen 80;\n")
		b.WriteString("    listen [::]:80;\n")
		fmt.Fprintf(&b, "    server_name %s;\n\n", host)
		b.WriteString("    location ^~ /.well-known/acme-challenge/ {\n")
		b.WriteString("        root /var/www/html;\n")
		b.WriteString("        allow all;\n")
		b.WriteString("    }\n\n")
		b.WriteString(locations)
		b.WriteString("}\n")
		return b.String(), nil
	}

	b.WriteString("server {\n")
	b.WriteString("    listen 80;\n")
	b.WriteString("    listen [::]:80;\n")
	fmt.Fprintf(&b, "    server_name %s;\n\n", host)
	b.WriteString("    location ^~ /.well-known/acme-challenge/ {\n")
	b.WriteString("        root /var/www/html;\n")
	b.WriteString("        allow all;\n")
	b.WriteString("    }\n\n")
	b.WriteString("    location / {\n")
	b.WriteString("        return 301 https://$host$request_uri;\n")
	b.WriteString("    }\n")
	b.WriteString("}\n\n")

	b.WriteString("server {\n")
	b.WriteString("    listen 443 ssl http2;\n")
	b.WriteString("    listen [::]:443 ssl http2;\n")
	fmt.Fprintf(&b, "    server_name %s;\n\n", host)
	fmt.Fprintf(&b, "    ssl_certificate %s;\n", filepath.ToSlash(certPath))
	fmt.Fprintf(&b, "    ssl_certificate_key %s;\n", filepath.ToSlash(keyPath))
	b.WriteString("    ssl_protocols TLSv1.2 TLSv1.3;\n")
	b.WriteString("    ssl_prefer_server_ciphers on;\n\n")
	b.WriteString("    add_header X-Content-Type-Options \"nosniff\" always;\n")
	b.WriteString("    add_header X-Frame-Options \"SAMEORIGIN\" always;\n")
	b.WriteString("    add_header Referrer-Policy \"strict-origin-when-cross-origin\" always;\n\n")
	b.WriteString(locations)
	b.WriteString("}\n")
	return b.String(), nil
}

// WriteWebmailNginxVhost menulis vhost webmail secara atomik, mengaktifkannya di sites-enabled, menguji nginx -t dengan rollback otomatis, lalu me-reload Nginx.
func WriteWebmailNginxVhost(ctx context.Context, paths OSPaths, runner CommandRunner, domain, mailHost, webmailHost string, panelPort int) (string, error) {
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return "", fmt.Errorf("domain vhost webmail tidak valid: %w", err)
	}
	normMailHost := "mail." + normDomain
	if strings.TrimSpace(mailHost) != "" {
		mh, merr := NormalizeDomain(mailHost)
		if merr != nil {
			return "", fmt.Errorf("mail hostname vhost webmail tidak valid: %w", merr)
		}
		normMailHost = mh
	}
	normWebmailHost, err := NormalizeDomain(webmailHost)
	if err != nil {
		return "", fmt.Errorf("hostname vhost webmail tidak valid: %w", err)
	}
	if err := validateConfigPath("direktori Nginx sites-available", paths.NginxAvailDir); err != nil {
		return "", err
	}
	if err := validateConfigPath("direktori Nginx sites-enabled", paths.NginxEnabDir); err != nil {
		return "", err
	}

	var certPath, keyPath string
	if paths.LetsEncryptDir != "" {
		// Prioritaskan sertifikat khusus webmailHost, lalu fallback ke sertifikat SAN bersama pada mailHost.
		candidates := []string{normWebmailHost}
		if normMailHost != normWebmailHost {
			candidates = append(candidates, normMailHost)
		}
		for _, host := range candidates {
			candCert := filepath.Join(paths.LetsEncryptDir, host, "fullchain.pem")
			candKey := filepath.Join(paths.LetsEncryptDir, host, "privkey.pem")
			if isReadableFile(candCert) && isReadableFile(candKey) {
				certPath = candCert
				keyPath = candKey
				break
			}
		}
	}

	confText, err := RenderWebmailNginxVhost(normWebmailHost, panelPort, certPath, keyPath)
	if err != nil {
		return "", err
	}
	confBytes := []byte(confText)

	confName := "fikpanel-webmail-" + normDomain + ".conf"
	availPath := filepath.Join(paths.NginxAvailDir, confName)
	enabPath := filepath.Join(paths.NginxEnabDir, confName)

	prevAvail, err := captureVhostState(availPath)
	if err != nil {
		return "", err
	}
	prevEnab, err := captureVhostState(enabPath)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(paths.NginxEnabDir, 0750); err != nil {
		return "", fmt.Errorf("gagal membuat direktori sites-enabled Nginx: %w", err)
	}
	if err := WriteFileAtomic(availPath, confBytes, 0644); err != nil {
		return "", fmt.Errorf("gagal menulis vhost webmail Nginx: %w", err)
	}
	if err := createVhostLink(availPath, enabPath, confBytes); err != nil {
		if rbErr := rollbackVhost(enabPath, prevEnab, availPath, prevAvail); rbErr != nil {
			return "", fmt.Errorf("%w (rollback vhost gagal: %v)", err, rbErr)
		}
		return "", err
	}

	if runner == nil {
		return availPath, nil
	}

	if out, err := runner.Run(ctx, "nginx", "-t"); err != nil {
		msg := strings.TrimSpace(string(out))
		if rbErr := rollbackVhost(enabPath, prevEnab, availPath, prevAvail); rbErr != nil {
			if msg != "" {
				return "", fmt.Errorf("pengujian nginx -t gagal (%s: %w) dan rollback vhost gagal: %v", msg, err, rbErr)
			}
			return "", fmt.Errorf("pengujian nginx -t gagal (%w) dan rollback vhost gagal: %v", err, rbErr)
		}
		if msg != "" {
			return "", fmt.Errorf("pengujian nginx -t gagal dan vhost webmail telah di-rollback: %s: %w", msg, err)
		}
		return "", fmt.Errorf("pengujian nginx -t gagal dan vhost webmail telah di-rollback: %w", err)
	}

	if out, err := runner.Run(ctx, "systemctl", "reload", "nginx"); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return availPath, fmt.Errorf("vhost webmail valid tetapi reload Nginx gagal: %s: %w", msg, err)
		}
		return availPath, fmt.Errorf("vhost webmail valid tetapi reload Nginx gagal: %w", err)
	}

	return availPath, nil
}

// RemoveWebmailNginxVhost menghapus konfigurasi vhost webmail dari sites-enabled dan sites-available lalu menguji serta me-reload Nginx bila runner tersedia.
func RemoveWebmailNginxVhost(ctx context.Context, paths OSPaths, runner CommandRunner, domain string) error {
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return fmt.Errorf("domain vhost webmail tidak valid: %w", err)
	}
	if err := validateConfigPath("direktori Nginx sites-available", paths.NginxAvailDir); err != nil {
		return err
	}
	if err := validateConfigPath("direktori Nginx sites-enabled", paths.NginxEnabDir); err != nil {
		return err
	}

	confName := "fikpanel-webmail-" + normDomain + ".conf"
	enabPath := filepath.Join(paths.NginxEnabDir, confName)
	availPath := filepath.Join(paths.NginxAvailDir, confName)

	if err := os.Remove(enabPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gagal menghapus tautan vhost webmail %s: %w", enabPath, err)
	}
	if err := os.Remove(availPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gagal menghapus berkas vhost webmail %s: %w", availPath, err)
	}

	if runner == nil {
		return nil
	}

	if out, err := runner.Run(ctx, "nginx", "-t"); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("pengujian nginx -t gagal setelah menghapus vhost webmail: %s: %w", msg, err)
		}
		return fmt.Errorf("pengujian nginx -t gagal setelah menghapus vhost webmail: %w", err)
	}
	if out, err := runner.Run(ctx, "systemctl", "reload", "nginx"); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("gagal me-reload Nginx setelah menghapus vhost webmail: %s: %w", msg, err)
		}
		return fmt.Errorf("gagal me-reload Nginx setelah menghapus vhost webmail: %w", err)
	}
	return nil
}
