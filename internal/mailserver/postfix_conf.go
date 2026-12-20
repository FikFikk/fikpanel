package mailserver

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"fikpanel/internal/store"
)

// hasControlChars mendeteksi karakter NUL, CR, LF, dan karakter kontrol ASCII lain untuk mencegah injeksi konfigurasi.
func hasControlChars(s string) bool {
	for _, r := range s {
		if r == 0 || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// validateConfigPath memastikan path konfigurasi tidak kosong dan bebas karakter injeksi blok atau baris baru.
func validateConfigPath(label, p string) error {
	if p == "" {
		return fmt.Errorf("%s tidak boleh kosong", label)
	}
	if hasControlChars(p) {
		return fmt.Errorf("%s mengandung karakter kontrol yang tidak diizinkan", label)
	}
	if strings.ContainsAny(p, ";{}\"'") {
		return fmt.Errorf("%s mengandung karakter pembatas konfigurasi yang tidak diizinkan", label)
	}
	return nil
}

// joinConfigPath menggabungkan direktori dan nama berkas dengan pemisah '/' agar aman di Postfix, Dovecot, dan Rspamd.
func joinConfigPath(dir, name string) string {
	return filepath.ToSlash(filepath.Join(dir, name))
}

// sanitizeConfigPathForTemplate menghapus karakter berbahaya dari path pada generator string murni tanpa error.
func sanitizeConfigPathForTemplate(p string) string {
	return strings.Map(func(r rune) rune {
		if r == 0 || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f || strings.ContainsRune(";{}\"'", r) {
			return -1
		}
		return r
	}, p)
}

// DefaultMailTLSCertPaths mengembalikan path sertifikat dan kunci privat TLS fallback lokal untuk Dovecot dan Postfix.
func DefaultMailTLSCertPaths(paths OSPaths) (certPath, keyPath string) {
	mailConfigDir := sanitizeConfigPathForTemplate(paths.MailConfigDir)
	return joinConfigPath(mailConfigDir, "mail-default.pem"), joinConfigPath(mailConfigDir, "mail-default.key")
}

// RenderPostfixDropIn menghasilkan konfigurasi drop-in main.cf Postfix yang telah diperkeras untuk virtual mailbox, SASL, TLS, milter Rspamd, dan relay opsional.
func RenderPostfixDropIn(hostname string, paths OSPaths, relay *store.MailRelayConfig) (string, error) {
	normHost, err := NormalizeDomain(hostname)
	if err != nil {
		return "", fmt.Errorf("hostname Postfix tidak valid: %w", err)
	}
	if err := validateConfigPath("direktori konfigurasi mail", paths.MailConfigDir); err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("# Konfigurasi drop-in Postfix yang dikelola FikPanel\n")
	fmt.Fprintf(&b, "myhostname = %s\n", normHost)
	b.WriteString("mydestination = localhost\n")
	b.WriteString("mynetworks = 127.0.0.0/8 [::1]/128\n")
	fmt.Fprintf(&b, "virtual_mailbox_domains = hash:%s\n", joinConfigPath(paths.MailConfigDir, "vdomains"))
	fmt.Fprintf(&b, "virtual_mailbox_maps = hash:%s\n", joinConfigPath(paths.MailConfigDir, "vmailboxes"))
	fmt.Fprintf(&b, "virtual_alias_maps = hash:%s\n", joinConfigPath(paths.MailConfigDir, "valias"))
	b.WriteString("virtual_transport = lmtp:unix:private/dovecot-lmtp\n")
	b.WriteString("smtpd_sasl_type = dovecot\n")
	b.WriteString("smtpd_sasl_path = private/auth\n")
	b.WriteString("smtpd_sasl_auth_enable = yes\n")
	b.WriteString("smtpd_tls_auth_only = yes\n")
	fmt.Fprintf(&b, "smtpd_sender_login_maps = hash:%s\n", joinConfigPath(paths.MailConfigDir, "sender_login"))
	b.WriteString("smtpd_relay_restrictions = permit_mynetworks, permit_sasl_authenticated, defer_unauth_destination\n")
	b.WriteString("smtpd_sender_restrictions = reject_sender_login_mismatch\n")
	defaultCert, defaultKey := DefaultMailTLSCertPaths(paths)
	b.WriteString("smtpd_tls_security_level = may\n")
	fmt.Fprintf(&b, "smtpd_tls_cert_file = %s\n", defaultCert)
	fmt.Fprintf(&b, "smtpd_tls_key_file = %s\n", defaultKey)
	b.WriteString("smtpd_tls_mandatory_protocols = >=TLSv1.2\n")
	b.WriteString("smtpd_tls_protocols = >=TLSv1.2\n")
	b.WriteString("smtp_tls_protocols = >=TLSv1.2\n")
	b.WriteString("smtp_tls_mandatory_protocols = >=TLSv1.2\n")
	fmt.Fprintf(&b, "tls_server_sni_maps = hash:%s\n", joinConfigPath(paths.MailConfigDir, "sni_maps"))
	b.WriteString("smtpd_milters = inet:127.0.0.1:11332\n")
	b.WriteString("non_smtpd_milters = inet:127.0.0.1:11332\n")
	b.WriteString("milter_protocol = 6\n")
	b.WriteString("milter_default_action = accept\n")
	b.WriteString("message_size_limit = 31457280\n")

	if relay != nil && relay.Host != "" {
		if err := ValidateRelayHost(relay.Host, relay.Port); err != nil {
			return "", fmt.Errorf("konfigurasi SMTP relay tidak valid: %w", err)
		}
		fmt.Fprintf(&b, "relayhost = [%s]:%d\n", relay.Host, relay.Port)
		b.WriteString("smtp_sasl_auth_enable = yes\n")
		fmt.Fprintf(&b, "smtp_sasl_password_maps = hash:%s\n", joinConfigPath(paths.MailConfigDir, "sasl_passwd"))
		b.WriteString("smtp_sasl_security_options = noanonymous\n")
		b.WriteString("smtp_sasl_tls_security_options = noanonymous\n")
		b.WriteString("smtp_tls_CApath = /etc/ssl/certs\n")
		// Paksa TLS bila opsi UseTLS aktif atau kredensial SASL diisi agar kredensial tidak pernah dikirim dalam plaintext.
		if relay.UseTLS || strings.TrimSpace(relay.Username) != "" {
			b.WriteString("smtp_tls_security_level = encrypt\n")
		} else {
			b.WriteString("smtp_tls_security_level = may\n")
		}
	} else {
		b.WriteString("smtp_tls_security_level = may\n")
	}

	return b.String(), nil
}

// RenderPostfixMasterSubmission menghasilkan definisi layanan submission (587) dan submissions (465) yang diperkeras untuk master.cf.
func RenderPostfixMasterSubmission() string {
	return `# Layanan SMTP submission (port 587) dengan STARTTLS dan autentikasi wajib
submission inet n       -       y       -       -       smtpd
  -o syslog_name=postfix/submission
  -o smtpd_tls_security_level=encrypt
  -o smtpd_sasl_auth_enable=yes
  -o smtpd_tls_auth_only=yes
  -o smtpd_reject_unlisted_recipient=no
  -o smtpd_client_restrictions=permit_sasl_authenticated,reject
  -o smtpd_helo_restrictions=permit_sasl_authenticated,reject
  -o smtpd_sender_restrictions=reject_sender_login_mismatch
  -o smtpd_recipient_restrictions=permit_sasl_authenticated,reject
  -o smtpd_relay_restrictions=permit_sasl_authenticated,reject
  -o milter_macro_daemon_name=ORIGINATING

# Layanan SMTPS implicit TLS (port 465) dengan autentikasi wajib
submissions inet n       -       y       -       -       smtpd
  -o syslog_name=postfix/submissions
  -o smtpd_tls_wrappermode=yes
  -o smtpd_sasl_auth_enable=yes
  -o smtpd_reject_unlisted_recipient=no
  -o smtpd_client_restrictions=permit_sasl_authenticated,reject
  -o smtpd_helo_restrictions=permit_sasl_authenticated,reject
  -o smtpd_sender_restrictions=reject_sender_login_mismatch
  -o smtpd_recipient_restrictions=permit_sasl_authenticated,reject
  -o smtpd_relay_restrictions=permit_sasl_authenticated,reject
  -o milter_macro_daemon_name=ORIGINATING
`
}

// RenderDovecotConfig menghasilkan konfigurasi Dovecot untuk IMAP, LMTP, kuota, SASL Postfix, master user loopback, dan TLS SNI per domain.
func RenderDovecotConfig(paths OSPaths, sniDomains []SNICertPair) string {
	mailConfigDir := sanitizeConfigPathForTemplate(paths.MailConfigDir)
	vmailRoot := strings.TrimRight(filepath.ToSlash(sanitizeConfigPathForTemplate(paths.VmailRoot)), "/")
	masterUsersPath := joinConfigPath(mailConfigDir, "master-users")
	usersPath := joinConfigPath(mailConfigDir, "users")

	var b strings.Builder
	b.WriteString("# Konfigurasi Dovecot yang dikelola FikPanel\n")
	b.WriteString("protocols = imap lmtp\n")
	b.WriteString("disable_plaintext_auth = yes\n")
	b.WriteString("auth_mechanisms = plain login\n")
	b.WriteString("auth_username_format = %Lu\n")
	fmt.Fprintf(&b, "mail_location = maildir:%s/%%d/%%n:LAYOUT=fs\n", vmailRoot)
	b.WriteString("mail_uid = 5000\n")
	b.WriteString("mail_gid = 5000\n")
	b.WriteString("lock_method = flock\n")
	b.WriteString("auth_master_user_separator = *\n")
	b.WriteString("mail_plugins = $mail_plugins quota\n\n")

	b.WriteString("# Master user dibatasi hanya dari loopback melalui allow_nets=127.0.0.1,::1 pada berkas master-users\n")
	b.WriteString("passdb {\n")
	b.WriteString("  driver = passwd-file\n")
	fmt.Fprintf(&b, "  args = %s\n", masterUsersPath)
	b.WriteString("  master = yes\n")
	b.WriteString("  pass = yes\n")
	b.WriteString("}\n\n")

	b.WriteString("passdb {\n")
	b.WriteString("  driver = passwd-file\n")
	fmt.Fprintf(&b, "  args = scheme=BLF-CRYPT username_format=%%Lu %s\n", usersPath)
	b.WriteString("}\n\n")

	b.WriteString("userdb {\n")
	b.WriteString("  driver = passwd-file\n")
	fmt.Fprintf(&b, "  args = username_format=%%Lu %s\n", usersPath)
	fmt.Fprintf(&b, "  default_fields = uid=5000 gid=5000 home=%s/%%d/%%n\n", vmailRoot)
	b.WriteString("}\n\n")

	b.WriteString("plugin {\n")
	b.WriteString("  quota = count:User quota\n")
	b.WriteString("  quota_vsizes = yes\n")
	b.WriteString("}\n\n")

	b.WriteString("protocol imap {\n")
	b.WriteString("  mail_plugins = $mail_plugins imap_quota\n")
	b.WriteString("}\n\n")

	b.WriteString("protocol lmtp {\n")
	b.WriteString("  mail_plugins = $mail_plugins quota\n")
	b.WriteString("}\n\n")

	b.WriteString("service lmtp {\n")
	b.WriteString("  unix_listener /var/spool/postfix/private/dovecot-lmtp {\n")
	b.WriteString("    mode = 0600\n")
	b.WriteString("    user = postfix\n")
	b.WriteString("    group = postfix\n")
	b.WriteString("  }\n")
	b.WriteString("}\n\n")

	b.WriteString("service auth {\n")
	b.WriteString("  unix_listener /var/spool/postfix/private/auth {\n")
	b.WriteString("    mode = 0660\n")
	b.WriteString("    user = postfix\n")
	b.WriteString("    group = postfix\n")
	b.WriteString("  }\n")
	b.WriteString("}\n\n")

	b.WriteString("service imap-login {\n")
	b.WriteString("  inet_listener imap {\n")
	b.WriteString("    port = 143\n")
	b.WriteString("  }\n")
	b.WriteString("  inet_listener imaps {\n")
	b.WriteString("    port = 993\n")
	b.WriteString("    ssl = yes\n")
	b.WriteString("  }\n")
	b.WriteString("}\n\n")

	b.WriteString("namespace inbox {\n")
	b.WriteString("  inbox = yes\n")
	b.WriteString("  mailbox Drafts {\n")
	b.WriteString("    auto = subscribe\n")
	b.WriteString("    special_use = \\Drafts\n")
	b.WriteString("  }\n")
	b.WriteString("  mailbox Sent {\n")
	b.WriteString("    auto = subscribe\n")
	b.WriteString("    special_use = \\Sent\n")
	b.WriteString("  }\n")
	b.WriteString("  mailbox Junk {\n")
	b.WriteString("    auto = subscribe\n")
	b.WriteString("    special_use = \\Junk\n")
	b.WriteString("  }\n")
	b.WriteString("  mailbox Trash {\n")
	b.WriteString("    auto = subscribe\n")
	b.WriteString("    special_use = \\Trash\n")
	b.WriteString("  }\n")
	b.WriteString("  mailbox Archive {\n")
	b.WriteString("    auto = subscribe\n")
	b.WriteString("    special_use = \\Archive\n")
	b.WriteString("  }\n")
	b.WriteString("}\n\n")

	defaultCert, defaultKey := DefaultMailTLSCertPaths(paths)
	b.WriteString("ssl = required\n")
	b.WriteString("ssl_min_protocol = TLSv1.2\n")
	fmt.Fprintf(&b, "ssl_cert = <%s\n", defaultCert)
	fmt.Fprintf(&b, "ssl_key = <%s\n", defaultKey)

	validPairs := make([]SNICertPair, 0, len(sniDomains))
	for _, pair := range sniDomains {
		host, err := NormalizeDomain(pair.Host)
		if err != nil {
			continue
		}
		if err := validateConfigPath("path sertifikat TLS", pair.CertPath); err != nil {
			continue
		}
		if err := validateConfigPath("path kunci privat TLS", pair.KeyPath); err != nil {
			continue
		}
		validPairs = append(validPairs, SNICertPair{
			Host:     host,
			CertPath: filepath.ToSlash(pair.CertPath),
			KeyPath:  filepath.ToSlash(pair.KeyPath),
		})
	}
	sort.Slice(validPairs, func(i, j int) bool {
		return validPairs[i].Host < validPairs[j].Host
	})

	for _, pair := range validPairs {
		b.WriteString("\n")
		fmt.Fprintf(&b, "local_name %s {\n", pair.Host)
		fmt.Fprintf(&b, "  ssl_cert = <%s\n", pair.CertPath)
		fmt.Fprintf(&b, "  ssl_key = <%s\n", pair.KeyPath)
		b.WriteString("}\n")
	}

	return b.String()
}

// RenderRspamdDKIMConfig menghasilkan konfigurasi dkim_signing.conf Rspamd yang membaca peta selector dan path kunci per domain.
func RenderRspamdDKIMConfig(paths OSPaths) string {
	mailConfigDir := sanitizeConfigPathForTemplate(paths.MailConfigDir)
	selectorMap := joinConfigPath(mailConfigDir, "dkim_selectors.map")
	pathMap := joinConfigPath(mailConfigDir, "dkim_paths.map")

	return fmt.Sprintf(`# Konfigurasi penandatanganan DKIM Rspamd berbasis peta domain terkelola FikPanel
enabled = true;
allow_envfrom_empty = true;
allow_hdrfrom_mismatch = false;
allow_hdrfrom_multiple = false;
allow_username_mismatch = false;
try_fallback = false;
sign_authenticated = true;
sign_local = true;
use_domain = "header";
use_esld = false;
selector_map = "%s";
path_map = "%s";
`, selectorMap, pathMap)
}

// RenderRspamdDMARCAndRatelimit menghasilkan konfigurasi penegakan DMARC dan pembatasan laju pengiriman Rspamd.
func RenderRspamdDMARCAndRatelimit() (dmarcConf, ratelimitConf string) {
	dmarcConf = `# Konfigurasi penegakan DMARC Rspamd tanpa pengiriman laporan otomatis
enabled = true;
reporting = false;
actions = {
  quarantine = "add_header";
  reject = "reject";
}
`
	ratelimitConf = `# Pembatasan laju pengiriman email terautentikasi per akun
rates {
  user = {
    selector = "user.lower";
    bucket = {
      burst = 100;
      rate = "100 / 1h";
    }
  }
}
`
	return dmarcConf, ratelimitConf
}

// RenderFail2banMailJail menghasilkan konfigurasi jail Fail2ban untuk melindungi Postfix, SASL, dan Dovecot.
func RenderFail2banMailJail() string {
	return `# Penjagaan Fail2ban untuk layanan SMTP dan IMAP yang dikelola FikPanel
[postfix]
enabled = true
mode = more
maxretry = 5
bantime = 1h

[postfix-sasl]
enabled = true
maxretry = 5
bantime = 1h

[dovecot]
enabled = true
maxretry = 5
bantime = 1h
`
}

// errEmptyPath mengembalikan pesan error seragam untuk field path yang wajib diisi.
func errEmptyPath(label string) error {
	return errors.New(label + " tidak boleh kosong")
}
