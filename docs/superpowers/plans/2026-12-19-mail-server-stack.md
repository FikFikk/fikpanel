# FikPanel Mail Server Stack, Deliverability (SPF/DKIM/DMARC) & Standalone Webmail Portal (`v0.9.0`)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Mengubah FikPanel menjadi **Mail Server + Webmail Hosting Panel lengkap (`v0.9.0`)** dengan alur kerja cPanel + MoorCP: instalasi 1-klik **Postfix + Dovecot + Rspamd**, buat akun email semudah pilih domain panel → ketik `username` (`@domain`) → set password & kuota, portal **Webmail Mandiri publik** di `https://webmail.<domain>/webmail/` (login email + sandi saja, PWA, kuota mailbox, terisolasi total dari admin panel + tombol **1-klik Buka Webmail SSO** dari panel), generator & rotasi **DKIM 2048-bit**, wizard **SPF & DMARC** + analitik laporan DMARC Aggregate XML, cek kesehatan DNS live (`miekg/dns`), sinkronisasi 1-klik ke **Cloudflare DNS**, serta TLS otomatis.

**Architecture:**
1. **`internal/mailserver`**: mengorkestrasi stack Postfix (MTA/submission 25/465/587), Dovecot (IMAP 993 / LMTP / Maildir virtual `/var/vmail/<domain>/<user>` milik `vmail:vmail` UID 5000 + Master User khusus loopback untuk SSO admin), Rspamd (DKIM signing + verifikasi SPF/DKIM/DMARC + spam filter), serta vhost Nginx khusus `webmail.<domain>` yang hanya mem-proxy `/webmail/` dan `/assets/` (memblokir `/api/*` admin dengan 404).
2. **Backend Peta Atomik & Password `{BLF-CRYPT}`**: peta Postfix/Dovecot ditulis atomik ke `/etc/fikpanel/mail/*` (`0640 root:dovecot`), sandi mailbox di-hash dengan `golang.org/x/crypto/bcrypt` (`{BLF-CRYPT}$2a$12$...`, didukung native oleh Dovecot 2.3+ dan diverifikasi pure-Go lintas platform; panjang sandi dibatasi 8–72 byte agar bebas silent truncation). FikPanel tidak pernah menyimpan sandi mailbox plaintext.
3. **Portal Webmail Mandiri (`/webmail/` & `/webmail/api/*`)**:
   - **Cookie & tabel sesi terpisah** (`fik_webmail_session`, `Path=/webmail`, tabel `webmail_sessions`) — sama sekali tidak dapat mengakses `/api/*` admin.
   - **Admin 1-klik SSO**: `POST /api/mailserver/mailboxes/{id}/sso` menerbitkan token acak 256-bit sekali pakai (`TTL 30 detik`) yang ditukar di `GET /webmail/api/sso?token=...` menggunakan Dovecot Master User (`<email>*fikpanel_master` khusus `127.0.0.1`) sehingga admin dapat membuka mailbox mana pun tanpa pernah menyimpan sandi plaintext user.
   - **Engine `internal/mail` (v0.8.0) dipakai ulang 100%**: `webmail_routes.go` membangun transient `*mail.Account` menuju `127.0.0.1` dari sesi webmail aktif dan meneruskan ke `s.mailSvc` (IMAP/SMTP pool, MIME parser, sanitizer HTML, signed raster image proxy `/webmail/api/img`, SSE IDLE).
   - **Bundle Frontend Terpisah (Vite Multi-Page)**: `web/webmail/index.html` → `web/src/webmail-main.ts` → `web/src/webmail/WebmailApp.svelte` + PWA `web/public/webmail/manifest.webmanifest`. Nol kode admin panel (Terminal/Docker/K8s/Files) dikirim ke browser pengguna webmail publik.

**Tech Stack:** Go 1.26 (`crypto/rsa`, `crypto/x509`, `encoding/xml`, `compress/gzip`, `archive/zip`, `golang.org/x/crypto/bcrypt`, `github.com/miekg/dns`), SQLite WAL (migrasi `026_mail_server.sql`), `internal/cloudflare`, `internal/mail`, `internal/appstore`, Svelte 5 runes, TypeScript, Vanilla CSS `@layer pages`, Vite multi-page build.

**Spec:** Dokumen ini sekaligus spec (§0–§7) dan plan eksekusi (§8–§9). Melanjutkan modul Webmail [2026-12-19-webmail.md](./2026-12-19-webmail.md) (`v0.8.0`). Acuan wajib: [.agents/rules/ui-ux-standards.md](../../../.agents/rules/ui-ux-standards.md), [THREAT-MODEL.md](../../../THREAT-MODEL.md).

---

## 0. Ringkasan Cakupan & Posisi Terhadap Webmail v0.8.0

| Kemampuan | Status di v0.8.0 | Ditambahkan di Plan v0.9.0 ini |
|---|---|---|
| Baca, cari, kirim, draf, realtime IDLE, HTML sanitizer, signed image proxy | Sudah ada (`internal/mail` + `#/mail`) | Dipakai ulang 100% oleh portal standalone `/webmail/` dan tetap tersedia di `#/mail` untuk akun IMAP eksternal |
| Instalasi Postfix + Dovecot + Rspamd + Master User loopback | Belum ada | Installer 1-klik streaming SSE + konfigurasi aman anti-open-relay + Fail2ban |
| Buat Akun Email cPanel-style (`username` + `@domain` dropdown + kuota) | Belum ada | CRUD Domain (bisa impor 1-klik dari daftar Situs panel), Mailbox, Kuota, Alias & Catch-All |
| Portal Webmail Mandiri (`https://webmail.<domain>/webmail/`) | Belum ada | Halaman login mandiri (email + sandi saja), 3-pane standalone, bar kuota, ubah sandi, PWA, vhost Nginx + SSL, SSO 1-klik dari admin |
| **DKIM (2048-bit + Selector Rotation)** | Belum ada | Generator RSA 2048-bit murni Go + konfigurasi Rspamd + rotasi selector `fpYYYYMM` |
| **SPF Builder & 10-Lookup Validator** | Belum ada | Builder `v=spf1 ...` + validasi batas 10 DNS lookup RFC 7208 |
| **DMARC Policy Wizard & XML Report Analytics** | Belum ada | Wizard bertahap `none → quarantine → reject` + parser laporan RUA XML (`.xml/.gz/.zip`) + KPI Pass/Fail |
| **DNS & Deliverability Health Score (0–100)** | Belum ada | Cek live `A` (`mail` & `webmail`), `MX`, `SPF`, `DKIM`, `DMARC`, `rDNS/PTR`, outbound Port 25, & `DNSBL` |
| **Auto-Sync 1-Klik ke Cloudflare DNS** | Klien CF sudah ada | Upsert otomatis `A mail` (`Proxied=false`), `A webmail`, `MX`, `SPF`, `DKIM`, `DMARC` |
| **TLS SNI Mail Server & `webmail.<domain>`** | ACME sudah ada | Sinkronisasi sertifikat Let's Encrypt `mail.<domain>` (Postfix/Dovecot) & `webmail.<domain>` (Nginx) |

---

## 1. Analisis Kesiapan Codebase

| Aset Existing | Lokasi | Cara Dipakai di Plan Ini |
|---|---|---|
| Cloudflare DNS API | `internal/cloudflare/client.go` (`SaveDNSRecord`, `ListZones`, `ListDNSRecords`) | Upsert idempoten 6 record DNS (`A mail`, `A webmail`, `MX`, `SPF`, `DKIM`, `DMARC`) |
| DNS library `miekg/dns` | `go.mod` (`github.com/miekg/dns v1.1.72`) | Query langsung TXT/MX/A/AAAA/PTR & cek DNSBL tanpa `exec dig` |
| Bcrypt | `go.mod` (`golang.org/x/crypto v0.61.0`) | Hash `{BLF-CRYPT}` native Dovecot + verifikasi pure-Go lintas OS |
| Webmail Gateway | `internal/mail` + `internal/store/mail.go` | Engine IMAP/SMTP/MIME/Sanitizer/Proxy/IDLE dipakai ulang oleh `/webmail/api/*` dan penarik laporan DMARC RUA XML |
| Enkripsi rahasia at-rest | `Store.EncryptSecret` / `DecryptSecret` | Enkripsi sandi SMTP relay, master secret Dovecot loopback, dan kredensial sementara sesi `webmail_sessions` |
| Static server & CSP | `internal/server/static.go`, `server.go`, `middleware.go` | Layani bundle terpisah `webmail/index.html` untuk `/webmail/*` dengan CSP ketat & pengecualian CORP untuk `/webmail/api/img` |
| Daftar Situs Panel | `internal/store/sites.go` (`ListSites`) | Dropdown *Aktifkan Domain dari Situs Panel* di modal tambah domain mail |

---

## 2. Keputusan Arsitektur (Satu Solusi Terbaik)

| # | Keputusan | Pilihan | Alasan |
|---|---|---|---|
| M1 | Stack Mail Server | **Postfix + Dovecot + Rspamd** | Standar industri Linux, ringan (~130 MB RAM), Rspamd menyatukan DKIM signing + SPF/DKIM/DMARC verification + spam filter |
| M2 | Backend User/Alias | **Berkas datar atomik** (`/etc/fikpanel/mail/{users,master-users,vdomains,valias,sender_login}`) | Nol kontensi lock SQLite, pembaruan atomik via temp-file + `rename(2)` + `postmap` |
| M3 | Password Hash Mailbox | **`{BLF-CRYPT}` (`bcrypt` cost 12, panjang 8–72 byte)** | Didukung native Dovecot 2.3+ & pure-Go `golang.org/x/crypto/bcrypt`, tanpa perlu `doveadm pw` di Windows/CI |
| M4 | Direktori Maildir | **`/var/vmail/<domain>/<localpart>/`** milik `vmail:vmail` (UID/GID 5000, `0750`) | Terisolasi penuh dari user OS & situs web (`fik_*`/`www-data`) |
| M5 | DKIM Signing & Rotasi | **RSA 2048-bit, selector `fpYYYYMM`**, Rspamd `dkim_signing` | Standar 2026 Gmail/Yahoo/Microsoft; rotasi selector aman tanpa downtime |
| M6 | DMARC Lifecycle | **Wizard bertahap (`none` → `quarantine` → `reject`) + Parser RUA XML (RFC 7489)** | Mencegah pemblokiran email sah sebelum alignment terverifikasi |
| M7 | Fallback Port 25 | **Opsional SMTP Relay Host (Smart Host)** | Mengatasi VPS cloud yang memblokir outbound TCP 25 |
| M8 | Portal Webmail Publik | **Multi-page Vite `/webmail/` + cookie `fik_webmail_session` + Nginx vhost `webmail.<domain>`** | Staf/user login pakai email+sandi saja tanpa akses panel admin; nol kode admin dikirim ke browser publik; SSO 1-klik admin memakai Dovecot Master User khusus `127.0.0.1` |
| M9 | Integrasi Navigasi Admin | **Halaman `#/mailserver` (*Mail Server & Email*)** tepat di atas `#/mail` (*Webmail Klien*) | `#/mailserver` menjadi pusat cPanel-style (Domain, Buat Akun Email, DNS/DKIM/DMARC, Buka Webmail SSO); `#/mail` tetap tersedia untuk akun IMAP eksternal |

---

## 3. Model Keamanan & Batas Isolasi

| Ancaman | Mitigasi | Lokasi |
|---|---|---|
| Open Relay | `smtpd_relay_restrictions = permit_mynetworks, permit_sasl_authenticated, defer_unauth_destination`; submission 465/587 wajib TLS ≥ 1.2 + SASL | `postfix_conf.go` |
| Spoofing antar mailbox lokal | `smtpd_sender_login_maps` + `reject_sender_login_mismatch` | `sync.go`, `postfix_conf.go` |
| Eskalasi user webmail ke panel admin | Cookie `fik_webmail_session` (`Path=/webmail`) disimpan di tabel terpisah `webmail_sessions`, **tidak pernah** diterima `AuthMiddleware`; Nginx vhost `webmail.<domain>` hanya mem-proxy `/webmail/` dan `/assets/` (rute `/api/*` mengembalikan `404`) | `webmail_routes.go`, `vhost.go` |
| CSRF pada portal webmail | Seluruh mutasi `/webmail/api/*` (selain login) wajib header `X-Webmail-Request: 1` | `webmail_routes.go` |
| Brute-force login webmail | Rate limiter khusus login webmail per IP & per alamat email (maks 10 gagal / 15 menit) + Fail2ban untuk IMAP/SMTP | `webmail_routes.go`, `installer.go` |
| Kebocoran SSO token 1-klik | Token SSO 256-bit di-hash SHA-256 di DB, sekali pakai (`DELETE`/`used_at` atomik dalam transaksi), kedaluwarsa 30 detik, hanya diterbitkan oleh `admin` terautentikasi | `store/mailserver.go`, `webmail_routes.go` |
| Akses non-admin mengelola mail server | Seluruh rute `/api/mailserver/*` wajib `AuthMiddleware` + `user.Role == "admin"` (403 untuk `viewer`) | `mailserver_routes.go` |
| Kebocoran private key DKIM / master secret | DKIM key `0640 root:_rspamd`, `users` & `master-users` `0640 root:dovecot`; tidak pernah dikembalikan API; master secret & relay password terenkripsi AES-256-GCM di SQLite | `dkim.go`, `sync.go`, `store/mailserver.go` |
| Command/config/vhost injection | Validasi regex ketat domain RFC 1123, localpart, selector, queueID, kuota; tolak CR/LF/whitespace/metakarakter | `validate.go` |
| Zip-bomb / XXE laporan DMARC | Batas 5 MB input / 25 MB dekompresi (`io.LimitReader`), stdlib `xml.NewDecoder`, maks 5000 record | `dmarc_parser.go` |

---

## 4. Struktur File & Skema Database

```text
internal/
  store/
    migrations/026_mail_server.sql     # mail_domains, mail_mailboxes, mail_aliases, mail_dmarc_reports, webmail_sessions, webmail_sso_tokens
    mailserver.go                      # CRUD domain, mailbox, alias, relay config, laporan DMARC, webmail_sessions, webmail_sso_tokens
    mailserver_test.go
  mailserver/
    types.go            # Domain, Mailbox, Alias, DNSRecordSpec, HealthReport, DMARCConfig, DMARCReport, QueueItem, WebmailPortalInfo
    validate.go         # validasi domain/localpart/password(8-72)/kuota/SPF/DMARC/selector/queueID
    password.go         # hash & verifikasi {BLF-CRYPT} bcrypt cost 12 + generator sandi kuat
    dkim.go             # generator RSA 2048-bit, format TXT 255-char, rotasi selector
    dns_records.go      # pembangun 6 record: A (mail), A (webmail), MX, SPF (validator ≤10 lookup), DKIM, DMARC
    dns_check.go        # pemeriksa live via miekg/dns: A/MX/SPF/DKIM/DMARC/rDNS/Port25/DNSBL + skor 0-100
    dmarc_parser.go     # parser XML/GZIP/ZIP DMARC Aggregate Report (RFC 7489) anti zip-bomb
    postfix_conf.go     # generator template Postfix + Dovecot (+ Master User loopback) + Rspamd + Fail2ban
    vhost.go            # generator vhost Nginx terisolasi untuk webmail.<domain> (/webmail/ & /assets/ saja, /api/* 404)
    sync.go             # penulis atomik map /etc/fikpanel/mail/* + postmap + reload aman
    installer.go        # installer 1-klik streaming SSE (Postfix, Dovecot, Rspamd) + deteksi status
    queue.go            # inspektor antrean Postfix (`postqueue -j`), flush, delete by queue ID
    manager.go          # orkestrator: domain/mailbox/alias lifecycle, Cloudflare sync, TLS, webmail vhost, DMARC sync, SSO
    *_test.go
  server/
    mailserver_routes.go
    mailserver_routes_test.go
    webmail_routes.go          # API publik portal mandiri /webmail/api/* (auth, sso, password, proxy ke s.mailSvc)
    webmail_routes_test.go
    static.go                  # (modify) layani webmail/index.html untuk rute /webmail/*
    middleware.go              # (modify) kecualikan /webmail/api/img dari CORP same-origin
    server.go                  # (modify) field mailSrv, webmailLimiter, init, rute /api/mailserver/* & /webmail/*
web/
  vite.config.mjs              # (modify) multi-page input: index.html + webmail/index.html + proxy /webmail/api
  public/webmail/
    manifest.webmanifest       # PWA manifest standalone FikPanel Webmail
  webmail/
    index.html                 # Entry HTML mandiri tanpa inline script (patuh CSP script-src 'self')
  src/
    webmail-main.ts            # Entry TS portal mandiri (set theme sebelum mount)
    lib/mailserver/
      types.ts  client.ts
    lib/webmail/
      client.ts                # Klien API khusus /webmail/api/* dengan header X-Webmail-Request: 1
      state.svelte.ts          # State sesi standalone (login/me/quota/folders/messages/SSE)
    webmail/
      WebmailApp.svelte        # Shell portal standalone: Login MoorCP-style ↔ 3-pane Webmail + kuota + pengaturan sandi
      WebmailLogin.svelte      # Halaman login split-screen (email + kata sandi + toggle ID/EN)
      WebmailSettingsModal.svelte # Modal pengaturan mandiri (ubah sandi mailbox & tanda tangan)
    routes/
      MailServer.svelte
      mailserver/
        StackOverviewTab.svelte
        DomainsDNSTab.svelte
        MailboxesTab.svelte    # Form cPanel-style (dropdown domain + username@domain + password generator + kuota + 1-klik Buka Webmail)
        DmarcAnalyticsTab.svelte
        QueueLogsTab.svelte
    styles/pages/mailserver/
      shared.css  domains.css  mailboxes.css  dmarc.css  queue.css
    styles/pages/webmail/
      portal.css               # Kelas akar unik .pg-webmail-portal* (login split-screen + standalone 3-pane + quota meter)
```

### Skema Migrasi `026_mail_server.sql`

- `mail_domains`: `id, domain UNIQUE, mail_hostname, webmail_hostname, webmail_enabled (default 1), active, dkim_selector, dkim_public_txt, dkim_key_path, spf_policy, spf_includes, dmarc_policy ('none'|'quarantine'|'reject'), dmarc_pct (1..100), dmarc_adkim ('r'|'s'), dmarc_aspf ('r'|'s'), dmarc_rua, dmarc_ruf, catch_all_target, tls_enabled, created_at, updated_at`
- `mail_mailboxes`: `id, domain_id REFERENCES mail_domains(id) ON DELETE CASCADE, local_part, email UNIQUE, display_name, password_hash, quota_mb (default 1024), signature_html, external_images_policy (default 'ask'), active, created_at, updated_at`
- `mail_aliases`: `id, domain_id REFERENCES mail_domains(id) ON DELETE CASCADE, source_email, destination_email, active, created_at`
- `mail_dmarc_reports`: `id, domain_id REFERENCES mail_domains(id) ON DELETE CASCADE, report_id, org_name, begin_ts, end_ts, policy_p, total_count, pass_count, fail_count, records_json, imported_at, UNIQUE(domain_id, org_name, report_id)`
- `webmail_sessions`: `token_hash PRIMARY KEY, mailbox_id REFERENCES mail_mailboxes(id) ON DELETE CASCADE, email, imap_username, secret_enc, is_sso (0|1), expires_at, created_at, last_used_at`
- `webmail_sso_tokens`: `token_hash PRIMARY KEY, mailbox_id REFERENCES mail_mailboxes(id) ON DELETE CASCADE, created_by_user_id, expires_at, created_at`

---

## 5. Kontrak API

### 5.1 Admin Mail Server (`/api/mailserver/*`)
Wajib `AuthMiddleware` + `user.Role == "admin"` (HTTP `403` untuk non-admin). Mutasi wajib `X-Panel-Request: 1`.

| Method + Endpoint | Fungsi | Response |
|---|---|---|
| `GET /api/mailserver/status` | Status Postfix/Dovecot/Rspamd, versi, IP publik, port 25, relay config (masked), daftar domain situs panel yang belum diaktifkan | `200 StackStatus` |
| `POST /api/mailserver/install` | Instal & konfigurasi awal Postfix + Dovecot (+ Master User loopback) + Rspamd + `vmail:5000` + Fail2ban (asinkron SSE) | `202 {task_id}` |
| `GET /api/mailserver/install/{id}/stream` | Stream log instalasi SSE (`data`, `done`) | `text/event-stream` |
| `PUT /api/mailserver/relay` | Simpan/hapus SMTP Relay Host (AES-GCM) & reload Postfix | `200 {ok}` |
| `GET /api/mailserver/domains` | Daftar domain mail (jumlah mailbox, alias, status DKIM/DMARC, URL `webmail.<domain>`) | `200 {domains}` |
| `POST /api/mailserver/domains` | Tambah domain mail + generate DKIM 2048-bit + tulis map + opsional aktifkan vhost `webmail.<domain>` | `201 {domain, records}` |
| `DELETE /api/mailserver/domains/{id}` | Hapus domain + map + kunci DKIM + vhost webmail (opsi `purge_maildir=1`) | `200 {ok}` |
| `GET /api/mailserver/domains/{id}/dns` | 6 record DNS (`A mail`, `A webmail`, `MX`, `SPF`, `DKIM`, `DMARC`) + cek live & skor 0–100 | `200 {records, health}` |
| `PUT /api/mailserver/domains/{id}/policy` | Perbarui kebijakan SPF, DMARC (`p`, `pct`, `adkim`, `aspf`, `rua`, `ruf`), `catch_all`, `webmail_enabled` | `200 {domain, records}` |
| `POST /api/mailserver/domains/{id}/dkim/rotate` | Generate selector DKIM baru `fpYYYYMM` + kunci 2048-bit | `200 {selector, txt_name, txt_value}` |
| `POST /api/mailserver/domains/{id}/dns/sync-cloudflare` | Upsert otomatis 6 record DNS ke zona Cloudflare terhubung (`Proxied=false` untuk `A mail`) | `200 {synced[], warnings[]}` |
| `POST /api/mailserver/domains/{id}/tls/issue` | Terbitkan/pasang sertifikat Let's Encrypt `mail.<domain>` (Postfix/Dovecot) & `webmail.<domain>` (Nginx) | `200 {ok, expires_at}` |
| `POST /api/mailserver/domains/{id}/webmail-vhost` | Aktifkan/sinkronkan vhost Nginx `webmail.<domain>` + uji `nginx -t` + reload | `200 {ok, webmail_url}` |
| `GET /api/mailserver/domains/{id}/mailboxes` | Daftar mailbox + pemakaian disk aktual (`used_bytes`) + alias domain | `200 {mailboxes, aliases}` |
| `POST /api/mailserver/domains/{id}/mailboxes` | Buat mailbox baru (cPanel-style: `local_part`, `password`, `display_name`, `quota_mb`) | `201 {mailbox}` |
| `PUT /api/mailserver/mailboxes/{id}` | Ubah kuota, status aktif, nama tampilan, atau reset sandi (mencabut seluruh sesi webmail aktif mailbox tersebut) | `200 {mailbox}` |
| `DELETE /api/mailserver/mailboxes/{id}` | Hapus mailbox (`purge_files=1` opsional) & cabut sesi | `200 {ok}` |
| `POST /api/mailserver/mailboxes/{id}/sso` | Terbitkan token SSO sekali pakai (`TTL 30 detik`) untuk membuka mailbox di portal standalone tanpa sandi ulang | `200 {sso_url, fallback_url, expires_in}` |
| `POST /api/mailserver/domains/{id}/aliases` / `DELETE /api/mailserver/aliases/{id}` | Kelola email alias / forwarder | `201` / `200` |
| `GET /api/mailserver/domains/{id}/dmarc/reports` | Ringkasan & tren Pass/Fail DMARC 30 hari + top pengirim | `200 {summary, reports}` |
| `POST /api/mailserver/domains/{id}/dmarc/import` | Impor laporan DMARC RUA (unggah `.xml/.gz/.zip` ATAU tarik dari mailbox `dmarc@<domain>`) | `200 {imported, skipped}` |
| `GET /api/mailserver/queue` & `POST /api/mailserver/queue/{action}` | Daftar antrean Postfix, flush, hapus by Queue ID, & log mail terbaru | `200` |

### 5.2 Portal Webmail Mandiri (`/webmail/api/*`)
Auth terpisah via cookie **`fik_webmail_session`** (`Path=/webmail`). Mutasi (selain login) wajib header `X-Webmail-Request: 1`.

| Method + Endpoint | Fungsi | Response |
|---|---|---|
| `POST /webmail/api/auth/login` | Login mailbox (`{email, password}`), rate-limited per IP & email, set cookie `fik_webmail_session` | `200 {ok, mailbox}` |
| `GET /webmail/api/sso?token=...` | Tukar token SSO admin 30 detik sekali pakai → set `fik_webmail_session` → `302 /webmail/` | `302` / `401` |
| `POST /webmail/api/auth/logout` | Hapus sesi dari `webmail_sessions` + hapus cookie + drop koneksi pool | `200 {ok}` |
| `GET /webmail/api/auth/me` | Profil mailbox aktif (`email`, `display_name`, `domain`, `quota_mb`, `used_bytes`, `signature_html`, `external_images_policy`) | `200 {mailbox}` |
| `PUT /webmail/api/auth/profile` | Ubah nama tampilan, tanda tangan, kebijakan gambar eksternal, atau ganti sandi mailbox sendiri | `200 {mailbox}` |
| `GET /webmail/api/folders` | Daftar folder IMAP & unread count | `200 {folders}` |
| `POST /webmail/api/folders` / `DELETE /webmail/api/folders` | Buat / hapus folder kustom | `201` / `200` |
| `GET /webmail/api/messages` & `GET /webmail/api/messages/{uid}` | Daftar pesan (paginasi + filter unread/starred/search) & detail pesan tersanitasi | `200` |
| `GET /webmail/api/messages/{uid}/attachments/{part}` | Unduh lampiran (`attachment` + `nosniff` + `CSP: sandbox`) | biner |
| `POST /webmail/api/messages/send` / `POST /webmail/api/messages/draft` | Kirim email / simpan draf | `200` |
| `POST /webmail/api/messages/flags` / `move` / `delete` | Tandai baca/bintang, pindah folder, hapus/kosongkan sampah | `200` |
| `GET /webmail/api/events` | Stream SSE IMAP IDLE real-time | `text/event-stream` |
| `GET /webmail/api/img` | Proxy gambar remote bertanda tangan HMAC-SHA256 (raster-only, anti-SSRF, bebas CORP same-origin) | `image/*` |

---

## 6. Global Constraints

- Go `1.26`; gunakan dependency yang sudah ada di `go.mod` (`golang.org/x/crypto/bcrypt`, `github.com/miekg/dns`, `internal/mail`, `internal/cloudflare`, `modernc.org/sqlite`) tanpa menambah paket Go eksternal baru.
- SELURUH komentar kode & pesan error user **Bahasa Indonesia**.
- Seluruh endpoint `/api/mailserver/*` wajib `AuthMiddleware` + `user.Role == "admin"`.
- Sesi `fik_webmail_session` tidak boleh pernah diterima oleh endpoint `/api/*` admin.
- Kunci privat DKIM, master secret Dovecot, dan hash sandi tidak pernah bocor ke API/log/audit.
- Seluruh operasi OS (`apt-get`, `postmap`, `systemctl`, `nginx`) memiliki interface mockable sehingga 100% unit test lulus di Windows maupun Linux CI non-root.
- Patuh `gosec -severity=high -confidence=high -exclude=G204,G304,G115,G702,G703 ./...` (0 issues, `G704` tetap aktif!).
- Frontend patuh penuh pada `npm --prefix web run check`, `lint:ui`, `check:css` (kelas akar unik `.pg-mailserver*` & `.pg-webmail-portal*` dalam `@layer pages`), dan `build`.

---

## 7. Tasks Implementasi (14 Bite-Sized Tasks, TDD)

### Task 1: Migrasi `026_mail_server.sql` & Store (`internal/store/mailserver.go`)
- **Files:** Create `internal/store/migrations/026_mail_server.sql`, `internal/store/mailserver.go`, `internal/store/mailserver_test.go`.
- **Deliverable:** CRUD teruji untuk `MailDomain`, `MailMailbox`, `MailAlias`, `DMARCReport` (dedup `UNIQUE(domain_id, org_name, report_id)`), `WebmailSession` (dengan `secret_enc` AES-GCM + revoke by mailbox ID), `WebmailSSOToken` (konsumsi atomik sekali pakai + expiry), dan pengaturan SMTP relay & master secret terenkripsi AES-GCM.
- **Verify:** `go test -count=1 ./internal/store/ -run MailServer -v`

### Task 2: Validasi Ketat, Password `{BLF-CRYPT}`, Generator DKIM 2048-bit & Builder 6 Record DNS
- **Files:** Create `internal/mailserver/{types.go,validate.go,password.go,dkim.go,dns_records.go}` + `validate_test.go`, `dkim_test.go`, `dns_records_test.go`.
- **Deliverable:**
  - Validasi domain RFC 1123, localpart, password (8–72 byte), selector, kuota, kebijakan DMARC (`none`/`quarantine`/`reject`, `pct 1..100`, `adkim`/`aspf`), dan batas 10 DNS lookup SPF.
  - `HashMailboxPassword` / `VerifyMailboxPassword` (`{BLF-CRYPT}` bcrypt cost 12) + `GenerateStrongPassword`.
  - Generator pasangan RSA 2048-bit (`GenerateDKIMKey`), pemecah string TXT ≤255 karakter per chunk, dan penulis file kunci `0640`.
  - Generator 6 record lengkap (`A mail`, `A webmail`, `MX`, `SPF`, `DKIM`, `DMARC`).
- **Verify:** `go test -count=1 ./internal/mailserver/ -run "Validate|Password|DKIM|DNSRecords" -v`

### Task 3: Live DNS & Deliverability Health Checker (`miekg/dns`)
- **Files:** Create `internal/mailserver/dns_check.go`, `internal/mailserver/dns_check_test.go`.
- **Deliverable:** Cek paralel injectable (diuji dengan fake DNS server lokal `miekg/dns` tanpa jaringan): `A mail` (verifikasi tidak di-proxy Cloudflare), `A webmail`, `MX`, `SPF` (hitung lookup rekursif ≤10), `DKIM`, `DMARC`, `PTR/rDNS`, cek TCP Port 25 opsional, & DNSBL (`zen.spamhaus.org`, `bl.spamcop.net`, `b.barracudacentral.org`) → skor 0–100 + saran perbaikan Bahasa Indonesia.
- **Verify:** `go test -count=1 ./internal/mailserver/ -run HealthCheck -v`

### Task 4: Parser Laporan DMARC Aggregate XML (RFC 7489) Anti Zip-Bomb
- **Files:** Create `internal/mailserver/dmarc_parser.go`, `internal/mailserver/dmarc_parser_test.go`.
- **Deliverable:** Dekoder `.xml`, `.xml.gz`, `.zip` dengan batas 5 MB input / 25 MB dekompresi / 5000 record, bebas XXE, agregasi `TotalCount`/`PassCount`/`FailCount` + top sumber pengirim + helper impor lampiran dari mailbox `dmarc@<domain>`.
- **Verify:** `go test -count=1 ./internal/mailserver/ -run DMARCParse -v`

### Task 5: Template Konfigurasi Aman Postfix/Dovecot/Rspamd, Nginx Vhost `webmail.<domain>` & Sinkronisasi Atomik
- **Files:** Create `internal/mailserver/{postfix_conf.go,vhost.go,sync.go}` + `sync_test.go`.
- **Deliverable:**
  - Template produksi: Postfix (`main.cf`, `master.cf` submission 465/587 TLS-only, Rspamd milter, SNI, relay), Dovecot (`99-fikpanel.conf` LMTP + `passwd-file` + `master-users` khusus loopback + Maildir + kuota + SNI), Rspamd (`dkim_signing.conf`, `dmarc.conf`, `ratelimit.conf`), Fail2ban jail.
  - Generator vhost Nginx `webmail.<domain>` (`vhost.go`): proxy `/webmail/` & `/assets/` ke `127.0.0.1:<panelPort>`, SSE buffering off untuk `/webmail/api/events`, blokir `/api/*` dengan `404`, dukungan HTTP & HTTPS Let's Encrypt.
  - `SyncMaps(ctx)` atomik temp+rename (`0640`), `postmap`, reload aman, diuji penuh di `t.TempDir()`.
- **Verify:** `go test -count=1 ./internal/mailserver/ -run "Sync|Vhost" -v`

### Task 6: Installer 1-Klik SSE, Antrean Postfix & Manager Orkestrator
- **Files:** Create `internal/mailserver/{installer.go,queue.go,manager.go}` + `manager_test.go`.
- **Deliverable:** Installer 1-klik SSE (`postfix`, `dovecot-imapd`, `dovecot-lmtpd`, `rspamd`, `vmail:5000`, UFW), parser antrean `postqueue -j` + flush/delete by validated Queue ID, dan `Manager` penuh (domain, mailbox + `du` quota usage, alias, Cloudflare 6-record sync, TLS SNI, webmail vhost sync, DMARC import, pembuatan SSO token 30 detik + verifikasi login webmail).
- **Verify:** `go test -count=1 ./internal/mailserver/...`

### Task 7: Portal Webmail Mandiri Backend (`/webmail/api/*`, Static Routing & Isolation)
- **Files:** Create `internal/server/webmail_routes.go`, `internal/server/webmail_routes_test.go`; Modify `internal/server/static.go`, `internal/server/middleware.go`.
- **Deliverable:**
  - Seluruh endpoint `/webmail/api/*` (login rate-limited, SSO token exchange 30s sekali pakai → cookie `fik_webmail_session` `Path=/webmail`, logout, `me`, ubah profil/sandi, folders, messages, detail, attachments, send, draft, flags, move, delete, SSE IDLE, signed `/webmail/api/img`).
  - Helper `buildTransientMailAccount` memakai `s.mailSvc` langsung (mode user password maupun mode Dovecot Master User loopback untuk SSO).
  - Pembaruan `static.go` agar `/webmail` → `302 /webmail/` dan `/webmail/*` menyajikan `webmail/index.html` (CSP ketat), serta `middleware.go` membebaskan `/webmail/api/img` dari `CORP: same-origin`.
  - Pengujian isolasi ketat: cookie `fik_webmail_session` wajib ditolak `401` pada `/api/sites` & `/api/mailserver/status`; mutasi tanpa `X-Webmail-Request: 1` wajib `403`; token SSO tidak bisa dipakai dua kali; reset sandi mencabut sesi aktif.
- **Verify:** `go test -count=1 ./internal/server/ -run WebmailPortal -v`

### Task 8: Admin Mail Server HTTP Routes (`/api/mailserver/*`) & Wiring `server.go`
- **Files:** Create `internal/server/mailserver_routes.go`, `internal/server/mailserver_routes_test.go`; Modify `internal/server/server.go`.
- **Deliverable:** Seluruh 20 endpoint `/api/mailserver/*` (`AuthMiddleware` + `requireAdminRole`, audit log `mailserver.*`, batas upload DMARC 5 MB), plus registrasi rute `/webmail/*` dan `/webmail/api/*` di `server.go` + inisialisasi `mailSrv`.
- **Verify:** `go test -count=1 ./internal/server/ -run "MailServer|WebmailPortal" -v`

### Task 9: Frontend Types, API Clients & Stylesheets (`mailserver` + `webmail`)
- **Files:** Create `web/src/lib/mailserver/{types.ts,client.ts}`, `web/src/lib/webmail/{client.ts,state.svelte.ts}`, `web/src/styles/pages/mailserver/{shared.css,domains.css,mailboxes.css,dmarc.css,queue.css}`, `web/src/styles/pages/webmail/portal.css`.
- **Deliverable:** Kontrak TypeScript 1:1 dengan `/api/mailserver/*` & `/webmail/api/*`, state runes standalone webmail (auth, quota, folders, messages, SSE, search, theme, bahasa ID/EN), dan CSS modular dalam `@layer pages` dengan kelas akar unik `.pg-mailserver*` & `.pg-webmail-portal*`.
- **Verify:** `npm --prefix web run check`, `npm --prefix web run lint:ui`, `npm --prefix web run check:css`

### Task 10: Admin Mail Server Tabs — Stack Overview & Domains/DNS (SPF/DKIM/DMARC/Cloudflare)
- **Files:** Create `web/src/routes/mailserver/{StackOverviewTab.svelte,DomainsDNSTab.svelte}`.
- **Deliverable:** Status & installer 1-klik SSE Postfix/Dovecot/Rspamd, cek port 25, SMTP Relay Host; kartu skor deliverability 0–100, tabel 6 record DNS + tombol 1-klik **Sinkronkan Cloudflare**, tombol **Aktifkan `webmail.<domain>`**, **Terbitkan TLS**, **Rotasi DKIM**, dan **DMARC Policy Wizard** (`none → quarantine → reject`, `pct`, `adkim`/`aspf`, `rua`/`ruf`).
- **Verify:** `npm --prefix web run check`, `npm --prefix web run lint:ui`

### Task 11: Admin Mail Server Tabs — cPanel-Style Mailboxes, DMARC Analytics & Queue/Logs
- **Files:** Create `web/src/routes/mailserver/{MailboxesTab.svelte,DmarcAnalyticsTab.svelte,QueueLogsTab.svelte}`.
- **Deliverable:**
  - `MailboxesTab.svelte` bergaya cPanel: dropdown **Pilih Domain** (dengan shortcut 1-klik impor domain dari daftar Situs panel), input **Username** + addon suffix `@<domain>`, **Password + tombol Generate kuat**, **Kuota** (`250 MB` / `1 GB` / `5 GB` / `Unlimited`), tabel mailbox dengan bar pemakaian kuota, tombol **Buka Webmail (SSO 1-Klik)**, reset sandi, hapus dengan `confirmDialog`, serta manajemen Alias & Catch-All.
  - `DmarcAnalyticsTab.svelte`: 4 KPI alignment, tabel sumber pengirim (IP, PTR, SPF/DKIM, disposition), tombol tarik laporan dari `dmarc@` + unggah `.xml/.gz/.zip`.
  - `QueueLogsTab.svelte`: antrean Postfix (Flush / Hapus per Queue ID) + log mail.
- **Verify:** `npm --prefix web run check`, `npm --prefix web run lint:ui`

### Task 12: Halaman Admin `MailServer.svelte`, Navigasi, i18n & Command Palette
- **Files:** Create `web/src/routes/MailServer.svelte`; Modify `web/src/lib/layout/nav.ts`, `web/src/App.svelte`, `web/src/lib/i18n/{id,en}.ts`, `web/src/lib/layout/CommandPalette.svelte`.
- **Deliverable:** Rute `#/mailserver` aktif di sidebar (grup `website` tepat di atas `Webmail`), terjemahan ID/EN lengkap, dan pintasan Command Palette.
- **Verify:** `npm --prefix web run check`, `npm --prefix web run lint:ui`, `npm --prefix web run check:css`

### Task 13: Standalone Webmail Portal UI (`web/webmail/index.html`, MoorCP-Style Login & 3-Pane App)
- **Files:** Create `web/webmail/index.html`, `web/public/webmail/manifest.webmanifest`, `web/src/webmail-main.ts`, `web/src/webmail/{WebmailApp.svelte,WebmailLogin.svelte,WebmailSettingsModal.svelte}`; Modify `web/vite.config.mjs`.
- **Deliverable:**
  - Multi-page Vite build (`index.html` + `webmail/index.html`) tanpa inline `<script>` (patuh CSP `script-src 'self'`).
  - `WebmailLogin.svelte` bergaya MoorCP: split-screen dark slate + aksen hangat, daftar keunggulan, form login 2 kolom (`Alamat email` + `Kata sandi`), pesan sesi berakhir, dan toggle `Bahasa Indonesia · English`.
  - `WebmailApp.svelte`: full-screen 3-pane standalone (top search bar, dark/light toggle, tombol Tulis Pesan, Folder, daftar pesan dengan tab Semua/Belum dibaca/Berbintang, panel baca tersanitasi `MailFrame`, bar **Kuota mailbox** di kiri bawah, modal Pengaturan ganti sandi & tanda tangan, tombol keluar).
- **Verify:** `npm --prefix web run check`, `npm --prefix web run lint:ui`, `npm --prefix web run check:css`, `npm --prefix web run build`

### Task 14: Bump `v0.9.0`, Dokumentasi, Threat Model & Full Security Verification
- **Files:** Modify `web/package.json`, `cmd/fikpanel/main.go`, `internal/server/server.go`, `internal/server/uptime_routes.go`, `internal/tui/app.go`, `THREAT-MODEL.md`, `documentation.md`, `documentation-api.md`; Rebuild `web/dist`.
- **Deliverable:** Seluruh versi konsisten `0.9.0`, Surface S9 (Mail Server & Standalone Webmail Portal) tercatat di `THREAT-MODEL.md`, entitas & aturan baru di `documentation.md` dan seluruh endpoint `/api/mailserver/*` + `/webmail/api/*` di `documentation-api.md`, full verification lulus (`go vet`, `go test -count=1 ./...`, Linux `amd64`/`arm64` build, `gosec` 0 issues, frontend checks & build).

---

## 8. Verifikasi Akhir & Uji Produksi

```powershell
go vet ./...
go test -count=1 ./...
npm --prefix web run check
npm --prefix web run lint:ui
npm --prefix web run check:css
npm --prefix web run build
$env:CGO_ENABLED='0'; $env:GOOS='linux'; $env:GOARCH='amd64'; go build ./...
$env:CGO_ENABLED='0'; $env:GOOS='linux'; $env:GOARCH='arm64'; go build ./...
gosec -severity=high -confidence=high -exclude=G204,G304,G115,G702,G703 ./...
```
