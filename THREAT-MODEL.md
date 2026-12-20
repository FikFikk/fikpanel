# Threat model: FikPanel
<!-- threat-model-format: 1 -->

## System
FikPanel adalah panel kontrol server Linux ringan berbasis Go (`cmd/fikpanel`, `internal/**`) dengan antarmuka SPA Svelte 5 (`web/src/**`) yang dibundel via `embed.FS` dan database SQLite lokal. Daemon dijalankan sebagai proses berhak istimewa (`root`) pada VPS/ARM64 untuk mengelola Nginx, situs web, SSL ACME, database (MySQL/MariaDB/PostgreSQL/Redis), Docker, Kubernetes, PM2, cron, file manager, firewall, WAF, terminal PTY/SSH, serta server MCP Streamable HTTP. Berkas `*_test.go`, `documentation*.md`, dan skrip dev tidak ikut berjalan di runtime produksi.

## Principals
- P1 Unauthenticated Internet Attacker: klien HTTP/WS jarak jauh tanpa sesi atau token. Controls: request HTTP/HTTPS, header (Host, Origin, X-Forwarded-For, Cookie), path, query, body, payload webhook/status publik. Trusted for: nothing.
- P2 Webhook Sender / Git Provider: pengirim request ke `POST /api/webhooks/git/{id}/{secret}`. Controls: header signature (`X-Hub-Signature-256`, `X-Gitlab-Token`), JSON payload push. Trusted for: memicu deploy hanya pada situs yang cocok dengan `{id}`, `{secret}`, dan verifikasi HMAC/token.
- P3 MCP Client (Read-Only Token): klien AI/otomasi dengan Bearer token ber-scope `readonly` pada `/mcp`. Controls: JSON-RPC MCP tool arguments & prompts. Trusted for: pembacaan status/log tersensor saja, tidak boleh mutasi atau membaca rahasia.
- P4 MCP Client (Operator Token): klien AI/otomasi dengan Bearer token ber-scope `operator` pada `/mcp`. Controls: argumen tool operator terbatas (restart service/PM2/container, nginx reload, git pull). Trusted for: aksi operasional terbatas, tidak boleh eksekusi shell bebas, penghapusan destruktif, atau pembacaan rahasia.
- P5 Authenticated Panel Admin (Vault Locked): administrator yang telah login via cookie `panel_session` namun belum membuka Vault Step-Up (Passkey/Password). Controls: seluruh REST API terautentikasi & WebSocket. Trusted for: administrasi host, namun tidak boleh membaca kredensial database plaintext sebelum membuka Vault.
- P6 Authenticated Panel Admin (Vault Unlocked): administrator yang telah lolos step-up Passkey/Password (TTL 5 menit). Controls: seluruh API termasuk reveal secret. Trusted for: akses penuh panel (single-tenant operator, assumed).
- P7 Hosted Site / Tenant Code on Same Host: aplikasi PHP/Node/Go/Python atau pengunjung situs yang di-hosting di server yang sama. Controls: isi web root, access log Nginx, file `.env`/config di direktori situs, traffic ke origin lokal. Trusted for: ruang situs masing-masing saja, tidak boleh mengambil alih panel atau mengeksekusi perintah sebagai root panel (assumed).

## Assets
- A1 Host Root Execution: kemampuan menjalankan perintah OS/Docker/systemd/cron/SSH sebagai root.
- A2 Panel Session & Auth State: cookie `panel_session`, kredensial admin, TOTP secret, WebAuthn passkeys, kunci enkripsi AES-256-GCM.
- A3 Secrets & Credentials: sandi database, kredensial SSH remote, token GitHub/Cloudflare/AI/S3, token Bearer MCP.
- A4 Hosted Sites & Databases: integritas data situs web, konfigurasi Nginx/vhost, sertifikat TLS, dan isi database.
- A5 Panel Availability & Audit Integrity: ketersediaan layanan panel, WAF/firewall, dan catatan audit.

## Wanted
- W1 Unauthenticated RCE, auth bypass, atau eksekusi aksi sensitif tanpa sesi sah (termasuk rute yang lupa dipasang `AuthMiddleware`). Where: S1, S2, S4, S5. Why: pengambilalihan penuh server dari internet (assumed).
- W2 Bypass otorisasi scope pada MCP (`readonly` mengakses tool mutasi/rahasia, `operator` keluar dari allowlist/melakukan command injection). Where: S2. Why: token AI sering berisiko prompt-injection dan harus terisolasi ketat (assumed).
- W3 Bypass step-up Vault atau kebocoran rahasia (sandi DB, token API, kunci privat SSH) pada respons API, log, error, atau endpoint ekspor. Where: S1, S5. Why: perlindungan rahasia inti panel (assumed).
- W4 Cross-Site Request Forgery (CSRF), Cross-Site WebSocket Hijacking (CSWSH), atau XSS (stored/reflected) yang memicu aksi admin di browser operator. Where: S1, S3, S7. Why: satu klik tautan berbahaya tidak boleh mengeksekusi shell PTY atau aksi root (assumed).
- W5 Command injection, path traversal, symlink escape, atau SSRF pada input yang masuk ke CLI/shell/Nginx/file/backup/updater/webhook (termasuk dari P2, P3, P4, atau P7 lewat log/repo/config). Where: S3, S4, S5, S6. Why: mencegah eskalasi lintas batas (assumed).
- W6 Penyalahgunaan rute publik (webhook, `/status`, `/pma/`, preview error page) atau bypass IP Allowlist / rate limiter via spoofing header. Where: S1, S4, S5, S6. Why: kontrol tepi harus bekerja konsisten (assumed).

## Not wanted
- N1 Self-impact oleh P6 (Authenticated Admin dengan akses Terminal/File Manager/Cron sah) yang secara sengaja menjalankan perintah destruktif melalui fitur terminal/cron bawaan. Reason: trusted principal (single-tenant root control panel). Source: arsitektur panel (assumed — perlu konfirmasi pemilik).
- N2 Kekurangan header hardening opsional tanpa jalur eksploitasi konkret atau DoS yang membutuhkan akun admin P5/P6. Reason: accepted risk / non-boundary noise. Source: SKILL.md core principles (assumed).

## Validation
- V1 Setiap temuan harus menyebutkan principal rendah-percaya (P1–P4/P7 atau browser korban untuk CSRF/XSS), jalur file:baris lengkap dari entrypoint sampai sink, kontrol yang gagal/hilang, dan dampak konkret terhadap A1–A5.
- V2 Pengujian lokal menggunakan `go test ./...` pada fixture/mock tanpa menyentuh server produksi atau jaringan eksternal.

## Surfaces
### S1 Authentication, Session, Passkey, Vault & Global Middleware
- paths: `internal/auth/**`, `internal/server/middleware.go`, `internal/server/routes.go`, `internal/server/vault_routes.go`, `internal/server/passkey_routes.go`, `internal/server/settings_routes.go`, `internal/server/server.go`, `internal/server/tls.go`, `internal/server/static.go`, `internal/store/**`
- reached by: P1, P5, P6
- input: kredensial login, TOTP, WebAuthn assertion, cookie `panel_session`, header `X-Panel-Request`, `Origin`, `X-Forwarded-For`
- invariants:
  - I1 Semua rute API non-publik dibungkus `AuthMiddleware`. Enforced: `internal/server/server.go` `registerRoutes`, `internal/server/middleware.go` `AuthMiddleware`.
  - I2 Permintaan mutasi terautentikasi diverifikasi oleh `CSRFMiddleware`. Enforced: `internal/server/server.go` `NewServer`, `internal/server/middleware.go` `CSRFMiddleware`.
  - I3 Akses kredensial database plaintext, unduhan snapshot DB, SSO phpMyAdmin, dan URL webhook pada ekspor konfigurasi memerlukan Vault step-up aktif (`HTTP 423` / `webhooks_redacted: true` saat terkunci). Enforced: `internal/server/database_routes.go` `handleRevealDatabaseSecret` & `handleWebGuiSSO`, `internal/server/settings_routes.go` `handleDownloadDBBackup` & `handleExportPanelConfig`.
  - I12 Seluruh kolom rahasia SQLite (8 tabel/kategori termasuk `system_webhooks.webhook_url`) dienkripsi AES-256-GCM menggunakan master key 256-bit eksternal `0600` (`<dataDir>/.panel.key`) di luar berkas database, dengan dekripsi fail-closed. Enforced: `internal/store/secrets.go`, `internal/cloudflare/client.go`.
- sinks: penerbitan sesi, pembukaan Vault, penyimpanan/dekripsi rahasia SQLite, pembatasan IP & rate limit.

### S2 MCP Server & API Tokens
- paths: `internal/server/mcp_routes.go`, `internal/store/mcp*.go`
- reached by: P1, P3, P4, P5
- input: header `Authorization: Bearer`, JSON-RPC request & argumen tool MCP
- invariants:
  - I4 Endpoint `/mcp` memvalidasi Bearer token dan memisahkan server `readonly` vs `operator`. Enforced: `internal/server/mcp_routes.go` `handleMCP`.
- sinks: pemanggilan tool baca log/status, restart service/PM2/container, reload Nginx, git pull situs.

### S3 Docker Studio, Terminal PTY/SSH & Kubernetes
- paths: `internal/docker/**`, `internal/terminal/**`, `internal/k8s/**`, `internal/server/docker*.go`, `internal/server/terminal*.go`, `internal/server/k8s*.go`
- reached by: P1 (uji WS/auth), P5, P6
- input: parameter container/image/compose/registry/network/volume, Dockerfile, WebSocket PTY frames, config SSH remote, manifest K8s
- invariants:
  - I5 WebSocket PTY & Docker exec memverifikasi Origin same-host (`isSameOriginWS`) dan `AuthMiddleware`. Enforced: `internal/server/terminal_ws.go` `isSameOriginWS`, `internal/server/docker_exec_ws.go` `handleDockerContainerExecWS`.
  - I6 Referensi Docker & proyek Compose divalidasi sebelum diteruskan ke CLI. Enforced: `internal/docker/helpers.go` `IsValidDockerRef`, `IsValidProjectName`.
- sinks: `exec.Command` (`docker`, `kubectl`, `systemctl`), PTY shell, `ssh.Client`, penulisan `daemon.json` & `docker-compose.yml`.

### S4 Sites, Webhooks, Auto-Deploy, Nginx, PHP, Node/PM2 & Cron
- paths: `internal/sites/**`, `internal/nginx/**`, `internal/php/**`, `internal/node/**`, `internal/cron/**`, `internal/server/sites*.go`, `internal/server/nginx.go`, `internal/server/advanced_routes.go`, `internal/server/cron_routes.go`, `internal/server/node_routes.go`
- reached by: P1, P2, P4, P5, P7
- input: domain, konfigurasi vhost/rewrite/redirect, payload GitHub/GitLab webhook, isi repositori Git, berkas `.env`, perintah cron/PM2
- invariants:
  - I7 Webhook Git memverifikasi `{id}`, `{secret}` serta signature/token sebelum menjalankan pull/deploy. Enforced: `internal/server/server.go` `registerRoutes`.
  - I13 Setiap situs terisolasi berjalan sebagai pengguna Unix khusus (`fik_<slug>_<hash6>`) dan pool PHP-FPM `pm = ondemand` terpisah (fail-closed pada `Manager.Apply`); seluruh subproses situs menyaring environment daemon root melalui `sanitizeSiteExecEnv` dengan `Groups: []uint32{}`; penulisan root ke direktori situs (`.env`, `fikpanel-deploy.log`) menggunakan `writeFileAtomicNoSymlink`; serta prefiks direktori sistem/data panel ditolak pada `ValidateRootPath`/`IsSharedSystemRoot`/`ApplySitePermissions`. Enforced: `internal/sites/isolation.go`, `internal/sites/validate.go`, `internal/sites/manager.go`, `internal/server/site_exec_unix.go`, `internal/server/site_sec_helpers.go`.
  - I18 Endpoint proxy GitHub (`/api/sites/git/avatar`, `/api/sites/git/branches`), smoke test pasca-deploy, probe TCP upstream, dan probe socket PHP-FPM menerapkan allowlist host/slug ketat, klien `newSSRFSafeClient`, pemblokiran IP metadata/link-local, sanitasi MIME raster avatar, serta validasi token versi PHP numerik di `/run/php`. Enforced: `internal/server/sites_builder_routes.go`, `internal/server/sites_runtime_engine.go`, `internal/server/sites_health_backup.go`.
- sinks: penulisan vhost Nginx & `nginx -t`/reload, `git clone/fetch`, `composer`/`npm`/`go build`, unit systemd, eksekusi skrip cron.

### S5 File Manager, Databases, Credentials Scanner & Backups/S3
- paths: `internal/database/**`, `internal/server/file*.go`, `internal/server/database*.go`, `internal/server/backup*.go`
- reached by: P1 (uji `/pma/`), P5, P6, P7 (lewat isi file `.env`/config situs yang dipindai)
- input: path berkas/arsip upload, nama database/user/sandi, kueri SQL Studio, kredensial S3, berkas `.env`/config di direktori host
- invariants:
  - I8 Kredensial plaintext database disembunyikan dari daftar saat Vault terkunci dan hanya dibuka via endpoint secret. Enforced: `internal/server/database_routes.go` `handleRevealDatabaseSecret`.
- sinks: baca/tulis/ekstrak/chmod berkas host, eksekusi `mysql`/`psql`/`redis-cli`/`mysqldump`/`pg_dump`, request HTTP S3, pemindaian berkas situs.

### S6 WAF, Firewall, Security Center, System, AppStore, Cloudflare, AI & Updater
- paths: `internal/waf/**`, `internal/security/**`, `internal/system/**`, `internal/appstore/**`, `internal/cloudflare/**`, `internal/ai/**`, `internal/updater/**`, `internal/server/waf_routes.go`, `internal/server/security_enterprise_routes.go`, `internal/server/firewall_routes.go`, `internal/server/system_routes.go`, `internal/server/appstore_routes.go`, `internal/server/cloudflare_routes.go`, `internal/server/ai_routes.go`, `internal/server/uptime_routes.go`, `internal/server/monitor_routes.go`, `internal/server/discovery_routes.go`, `cmd/fikpanel/**`
- reached by: P1 (access log & uptime/status), P5, P6, P7 (access log Nginx)
- input: access log Nginx, aturan WAF/UFW, nama paket APT, endpoint/kunci AI & Cloudflare, target Uptime probe, rilis updater GitHub
- invariants:
  - I9 Instalasi paket App Store memvalidasi nama paket terhadap regex Debian ketat sebelum `apt-get`. Enforced: `internal/appstore/**`.
  - I14 Seluruh permintaan HTTP updater (`releases.atom`, REST API, unduhan arsip rilis) menerapkan allowlist domain GitHub HTTPS maksimum 5 redirect serta mencabut header `Authorization` pada redirect lintas origin. Enforced: `internal/updater/release.go` `applyReleaseRedirectPolicy`.
  - I19 Proxy tile peta WAF, lookup GeoIP publik, dan probe Uptime (HTTP maupun TCP) memvalidasi rentang koordinat/IP secara ketat, memblokir IP metadata/link-local/CGNAT, serta menonaktifkan redirect otomatis. Enforced: `internal/server/waf_routes.go`, `internal/waf/telemetry.go`, `internal/server/uptime_routes.go`.
- sinks: `ufw`/`iptables`/`sysctl`/`apt-get`, request HTTP keluar (Uptime/Webhook/Cloudflare/AI/Updater), penggantian biner self-update, parsing log tak tepercaya.

### S7 Frontend SPA & Client-Side Boundaries
- paths: `web/src/**`
- reached by: P1 (halaman login/status/error), P5, P6
- input: URL hash/query, respons API, isi log/file/terminal yang dirender ke DOM
- invariants:
  - I10 SPA mengirim header anti-CSRF `X-Panel-Request: 1` melalui `apiFetch` dan menolak URL lintas-origin. Enforced: `web/src/lib/api.ts` `apiFetch`.
  - I11 Produksi menyajikan header `Content-Security-Policy` ketat tanpa `unsafe-inline` pada `script-src`. Enforced: `internal/server/server.go` `registerRoutes`.
- sinks: rendering DOM Svelte, `window.open`/tautan eksternal, WebSocket/EventSource, localStorage.

### S8 Webmail Gateway, IMAP/SMTP Pool & Signed Image Proxy (v0.8.0)
- paths: `internal/mail/**`, `internal/store/mail.go`, `internal/store/migrations/025_mail_accounts.sql`, `internal/server/mail_routes.go`, `web/src/lib/mail/**`, `web/src/routes/Mail.svelte`, `web/src/routes/mail/**`
- reached by: P1 (hanya `GET /api/mail/img` berotorisasi HMAC + pengirim email eksternal melalui badan MIME/HTML/lampiran), P5, P6
- input: isi email tak tepercaya (header, MIME, HTML, `cid:`, gambar remote, lampiran), parameter akun IMAP/SMTP, query pencarian & batch UID
- invariants:
  - I15 Kredensial akun webmail dienkripsi AES-256-GCM at-rest (`password_enc`), terisolasi ketat per `user_id`, tidak pernah dikembalikan/dicatat pada API/log/audit, dan penggunaan ulang password tersimpan saat `test`/`update` hanya diizinkan bila `(imap_host, imap_port, imap_security, smtp_host, smtp_port, smtp_security, username)` tidak berubah (`sameMailCredentialsTarget`). Enforced: `internal/store/mail.go`, `internal/server/mail_routes.go`.
  - I16 HTML email disanitasi dua lapis (pre-pass tokenizer membuang `srcset`/`background`/`cite`/`usemap`/`id`/href non-absolut + `bluemonday` dengan kebijakan data URI raster-only tanpa SVG & regex atribut ketat) lalu dirender di `<iframe sandbox="allow-popups allow-popups-to-escape-sandbox" referrerpolicy="no-referrer" srcdoc=...>` dengan meta CSP `default-src 'none'; script-src 'none'; img-src <origin>/api/mail/img data:`; gambar remote diblokir secara default dan hanya dimuat lewat `GET /api/mail/img` bertanda tangan HMAC-SHA256 + anti-SSRF (`blockPrivate=true`, `100.64.0.0/10` diblokir, raster-only ≤ 5 MB, semaphore 8 + rate limit); lampiran dipaksa `application/octet-stream` + `attachment` + `nosniff` + `CSP: sandbox` kecuali pratinjau raster aman. Enforced: `internal/mail/sanitize.go`, `internal/mail/proxy.go`, `internal/server/mail_routes.go`, `internal/server/ssrf.go`, `web/src/lib/mail/html-frame.ts`, `web/src/routes/mail/MailFrame.svelte`.
  - I17 Dialer IMAP/SMTP memvalidasi IP hasil resolusi DNS di `net.Dialer.Control` (memblokir metadata/link-local/`100.64.0.0/10`), mewajibkan TLS ≥ 1.2 (mode `none` hanya untuk loopback), memaksa `From` = alamat akun, membatasi pengiriman 10/menit/akun serta probe akun 10/menit/user dan autoconfig 20/menit/user, serta memetakan gagal login IMAP/SMTP ke HTTP `422` (bukan `401`). Enforced: `internal/mail/dialer.go`, `internal/mail/validate.go`, `internal/mail/send.go`, `internal/server/mail_routes.go`.
- sinks: koneksi TCP/TLS IMAP & SMTP, proxy HTTP gambar eksternal, rendering iframe `srcdoc`, unduhan lampiran biner, stream SSE `/api/mail/accounts/{id}/events`.

### S9 Mail Server Stack, SPF/DKIM/DMARC & Standalone Webmail Portal (v0.9.0)
- paths: `internal/mailserver/**`, `internal/store/mailserver.go`, `internal/store/migrations/026_mail_server.sql`, `internal/server/mailserver_routes.go`, `internal/server/webmail_routes.go`, `web/webmail/**`, `web/src/webmail/**`, `web/src/lib/mailserver/**`, `web/src/lib/webmail/**`, `web/src/routes/MailServer.svelte`, `web/src/routes/mailserver/**`
- reached by: P1 (publik `/webmail/`, `/webmail/api/auth/login`, `/webmail/api/sso`, `/webmail/api/img`, serta SMTP masuk dan laporan DMARC RUA XML), P5/P6 (admin `/api/mailserver/*`), serta principal baru pengguna mailbox (cookie `fik_webmail_session` terisolasi penuh tanpa akses admin)
- input: konfigurasi domain/relay/policy SPF/DKIM/DMARC, kredensial mailbox, unggahan laporan DMARC RUA (XML/GZIP/ZIP), permintaan login & SSO webmail, parameter antrean Postfix, serta isi email/lampiran pengguna
- invariants:
  - I20 Seluruh endpoint `/api/mailserver/*` wajib `AuthMiddleware` + `requireAdminRole` (`403` untuk `viewer`) dan audit log `actor="user"`; rahasia (`mailserver_relay_password`, `mailserver_master_secret`, `webmail_sessions.secret_enc`) terenkripsi AES-256-GCM at-rest secara fail-closed (`getEncryptedSettingStrict`), kunci DKIM 2048-bit `0640` & `sni_maps.db`/`sasl_passwd.db` `0600`, dan password mailbox `{BLF-CRYPT}` bcrypt cost 12 (8–72 byte). Enforced: `internal/server/mailserver_routes.go`, `internal/store/mailserver.go`, `internal/mailserver/dkim.go`, `internal/mailserver/sync.go`, `internal/mailserver/password.go`.
  - I21 Isolasi portal Webmail mandiri (`/webmail/` & `webmail.<domain>`): cookie `fik_webmail_session` (`Path=/webmail`, `HttpOnly`, `SameSite=Lax`, tabel `webmail_sessions`) terpisah total dari `panel_session`, CSRF header `X-Webmail-Request: 1` pada mutasi, rate limiter terikat memori per IP (trusted loopback `X-Real-IP`) & email/mailbox, token SSO admin 256-bit sekali pakai 30 detik memakai Dovecot Master User khusus loopback (`allow_nets=127.0.0.1,::1`), vhost Nginx serta middleware Go `WebmailHostIsolationMiddleware` memblokir `/api/*` dengan `404` dan mengalihkan `/` → `/webmail/` pada host `webmail.<domain>` (termasuk via Cloudflare Tunnel langsung ke port panel), serta bundle Vite multi-page `web/dist/webmail/index.html` bebas inline script (`script-src 'self'`) dan bebas chunk admin. Enforced: `internal/server/webmail_routes.go`, `internal/server/server.go`, `internal/server/static.go`, `internal/mailserver/sync.go`, `web/webmail/**`.
  - I22 Konfigurasi Postfix/Dovecot/Rspamd anti-open-relay & `reject_sender_login_mismatch`, validasi ketat anti-injeksi domain/localpart/selector/QueueID, serta parser laporan DMARC RUA XML (RFC 7489) anti zip-bomb (5 MB input, 25 MB dekompresi, 5000 record, bebas XXE & integer overflow). Enforced: `internal/mailserver/sync.go`, `internal/mailserver/validate.go`, `internal/mailserver/dmarc_parser.go`.
- sinks: konfigurasi & peta atomik Postfix/Dovecot/Rspamd/Fail2ban, vhost Nginx `webmail.<domain>`, upsert DNS Cloudflare, penerbitan TLS certbot, manajemen sesi & proxy IMAP/SMTP standalone.

## Global invariants
- G1 Setiap operasi keamanan sensitif mencatat audit trail ke SQLite (`RecordAudit`). Enforced: `internal/store/**`.
- G2 Mode proxy dev Vite (`127.0.0.1:5173`) nonaktif di produksi kecuali `--dev` eksplisit. Enforced: `internal/server/server.go` `SetDevMode`.
