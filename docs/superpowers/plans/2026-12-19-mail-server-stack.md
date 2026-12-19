# FikPanel Mail Server Stack & Deliverability (SPF/DKIM/DMARC) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Menambahkan modul **Mail Server Self-Hosted & Email Deliverability Suite** (`v0.9.0`) di FikPanel — instalasi 1-klik **Postfix + Dovecot + Rspamd**, manajemen Domain/Mailbox/Alias/Kuota, generator & rotasi **DKIM 2048-bit**, wizard **SPF & DMARC** + analitik laporan DMARC Aggregate XML, pemeriksa kesehatan deliverability (MX/SPF/DKIM/DMARC/rDNS/Port 25/DNSBL), sinkronisasi 1-klik ke **Cloudflare DNS**, TLS otomatis, serta integrasi 1-klik ke **Webmail v0.8.0**.

**Architecture:** Package baru `internal/mailserver` mengorkestrasi stack Postfix (MTA/submission), Dovecot (IMAP/LMTP/Maildir virtual di `/var/vmail` milik user `vmail:vmail` UID 5000), dan Rspamd (DKIM signing + verifikasi SPF/DKIM/DMARC + spam filter lewat 1 milter ringan ~80 MB RAM). Peta autentikasi & routing ditulis atomik sebagai berkas terindeks (`/etc/fikpanel/mail/users` `0640 root:dovecot` dengan hash `SHA512-CRYPT`/`ARGON2ID` dan peta Postfix `virtual_*` + `sender_login_maps`) sehingga nol kontensi lock SQLite. Pemeriksaan DNS live memakai `github.com/miekg/dns` yang sudah tersedia di `go.mod`, sinkronisasi DNS memakai `internal/cloudflare` yang sudah ada, dan analitik DMARC Aggregate XML membaca laporan masuk langsung lewat `internal/mail` (v0.8.0).

**Tech Stack:** Go 1.26 (`crypto/rsa`, `crypto/x509`, `encoding/xml`, `compress/gzip`, `archive/zip`), `github.com/miekg/dns` (sudah di `go.mod`), SQLite WAL (migrasi `026_mail_server.sql`), `internal/cloudflare`, `internal/mail`, `internal/appstore`, Svelte 5 runes, TypeScript, Vanilla CSS `@layer pages`.

**Spec:** Dokumen ini sekaligus spec (§0–§7) dan plan eksekusi (§8–§10). Melanjutkan modul Webmail [2026-12-19-webmail.md](./2026-12-19-webmail.md) (`v0.8.0`). Acuan wajib: [.agents/rules/ui-ux-standards.md](../../../.agents/rules/ui-ux-standards.md), [THREAT-MODEL.md](../../../THREAT-MODEL.md).

---

## 0. Ringkasan Cakupan & Posisi Terhadap Webmail v0.8.0

Webmail `v0.8.0` adalah **klien IMAP/SMTP** yang sudah siap pakai. Plan `v0.9.0` ini melengkapinya dengan **sisi server & deliverability** agar pengguna FikPanel bisa menjalankan email domain sendiri (`admin@domainanda.com`) yang **masuk Inbox** (bukan folder Spam):

| Kemampuan | Status di v0.8.0 | Ditambahkan di Plan v0.9.0 ini |
|---|---|---|
| Baca, cari, kirim, draf, realtime IDLE | Sudah ada (`#/mail`) | Integrasi tombol **Buka di Webmail** 1-klik dari setiap mailbox |
| Instalasi Postfix + Dovecot + Rspamd | Belum ada | Installer 1-klik streaming SSE + konfigurasi aman anti-open-relay |
| Virtual Domain, Mailbox, Kuota, Alias & Catch-All | Belum ada | CRUD penuh + penulisan atomik map Postfix/Dovecot |
| **DKIM (2048-bit + Selector Rotation)** | Belum ada | Generator RSA 2048-bit murni Go + konfigurasi Rspamd + rotasi selector |
| **SPF Builder & 10-Lookup Validator** | Belum ada | Builder `v=spf1 ...` + validasi batas 10 DNS lookup RFC 7208 |
| **DMARC Policy Wizard & XML Report Analytics** | Belum ada | Wizard bertahap `none → quarantine → reject` + parser laporan RUA XML (`.xml/.gz/.zip`) + grafik Pass/Fail |
| **DNS & Deliverability Health Score (0–100)** | Belum ada | Cek live MX, A (non-proxied), SPF, DKIM, DMARC, rDNS/PTR, outbound Port 25, & DNSBL |
| **Auto-Sync 1-Klik ke Cloudflare DNS** | Klien CF sudah ada | Upsert otomatis `A`, `MX`, `SPF`, `DKIM`, `DMARC` (`Proxied: false` untuk `mail.<domain>`) |
| **TLS SNI Mail Server** | ACME sudah ada | Sinkronisasi sertifikat Let's Encrypt `mail.<domain>` ke Postfix & Dovecot + auto-reload saat renew |

---

## 1. Analisis Kesiapan Codebase

| Aset Existing | Lokasi | Cara Dipakai di Plan Ini |
|---|---|---|
| Cloudflare DNS API | [client.go](../../../internal/cloudflare/client.go) (`ListZones`, `ListDNSRecords`, `SaveDNSRecord` sudah punya `Priority` & `Proxied`) | Upsert idempoten 5 record DNS (`A`, `MX`, `SPF`, `DKIM`, `DMARC`) tanpa menulis klien CF baru |
| DNS library `miekg/dns` | `go.mod` (`github.com/miekg/dns v1.1.72`) | Query langsung TXT/MX/A/AAAA/PTR & cek DNSBL tanpa exec `dig` |
| Webmail Gateway | `internal/mail` + `internal/store/mail.go` | (1) 1-klik hubungkan mailbox lokal `127.0.0.1:993/587`; (2) tarik laporan DMARC RUA XML dari mailbox `dmarc@<domain>` |
| Enkripsi rahasia at-rest | `Store.EncryptSecret` / `DecryptSecret` | Enkripsi kredensial opsional relay SMTP (bila VPS memblokir port 25, mis. AWS SES / Brevo / Postmark) |
| ACME & Sertifikat | `internal/sites` & `internal/acme` | Terbitkan/pakai ulang sertifikat `mail.<domain>` dan sambungkan hook reload Postfix/Dovecot setelah perpanjangan |
| AppStore APT Queue | `internal/appstore/manager.go` (`aptMu`, streaming SSE) | Instalasi paket Debian/Ubuntu tanpa bentrok `dpkg/lock-frontend` |
| Security / Firewall | `internal/security` (UFW + Fail2ban) | Buka port 25/465/587/993 secara terkontrol + aktifkan jail Fail2ban `postfix-sasl` & `dovecot` |

---

## 2. Keputusan Arsitektur (Satu Solusi Terbaik)

| # | Keputusan | Pilihan | Alasan |
|---|---|---|---|
| M1 | Stack Mail Server | **Postfix + Dovecot + Rspamd** | Standar industri Linux, ringan (~130 MB RAM total), Rspamd menggabungkan DKIM signing + SPF/DKIM/DMARC verification + anti-spam dalam 1 daemon (lebih ringan & modern daripada OpenDKIM + SpamAssassin) |
| M2 | Backend User/Alias Postfix & Dovecot | **Berkas datar atomik** (`/etc/fikpanel/mail/users`, `vdomains`, `valias`, `sender_login`) | Nol kontensi lock SQLite, tidak butuh plugin `dovecot-sqlite`/`postfix-sqlite`, mudah dibackup, pembaruan atomik via temp-file + `rename(2)` + `postmap` |
| M3 | Password Hash Mailbox | **`{SHA512-CRYPT}` (5000+ rounds) / `{ARGON2ID}`** via `doveadm pw` (atau implementasi Go SHA512-CRYPT murni) | Dovecot native memverifikasi langsung; FikPanel tidak pernah menyimpan password mailbox plaintext di DB |
| M4 | Direktori Maildir | **`/var/vmail/<domain>/<localpart>/`** milik `vmail:vmail` (UID/GID 5000, `/sbin/nologin`, `0750`) | Terisolasi penuh dari user OS & situs web (`fik_*`/`www-data`) |
| M5 | DKIM Signing & Rotasi | **RSA 2048-bit, selector `fpYYYYMM`**, Rspamd `dkim_signing` map per domain | 2048-bit aman standar Gmail/Yahoo/Microsoft 2026; selector bertanggal memungkinkan rotasi kunci tanpa downtime (publikasikan DNS baru → aktifkan → hapus kunci lama setelah 7 hari) |
| M6 | DMARC Lifecycle & Pelaporan | **Wizard bertahap (`none` → `quarantine` → `reject`) + Parser DMARC RUA XML (RFC 7489)** | Langsung `p=reject` sebelum SPF/DKIM/forwarder diverifikasi berisiko memblokir email sah; parser RUA memberi visibilitas nyata siapa yang lolos/gagal alignment |
| M7 | Fallback Port 25 Diblokir ISP/Cloud | **Opsional SMTP Relay Host (Smart Host)** per server/domain | Banyak VPS cloud (GCP/AWS/DO baru) memblokir outbound TCP 25; dengan relay host terenkripsi AES-GCM di Postfix (`relayhost` + `sasl_passwd`), pengiriman tetap 100% jalan |
| M8 | Keamanan Anti-Spoofing & Anti-Open-Relay | **`reject_sender_login_mismatch`, `smtpd_relay_restrictions`, TLS ≥ 1.2 wajib pada submission 465/587** | Pengguna mailbox A tidak boleh mengirim dengan `From` milik mailbox B; server tidak bisa disalahgunakan jadi open relay |
| M9 | Integrasi UI | **Halaman dedicated `#/mailserver`** (grup `website` tepat di bawah `Webmail`) dengan 5 tab: *Ringkasan & Stack*, *Domain & DNS (SPF/DKIM/DMARC)*, *Mailbox & Alias*, *Analitik DMARC*, *Antrean & Log* | Memisahkan administrasi infrastruktur mail (khusus admin) dari penggunaan harian Webmail (multi-user) |

---

## 3. Diagram Arsitektur & Alur Deliverability

### 3.1 Arsitektur Mail Server + Webmail + Deliverability

```mermaid
flowchart LR
  subgraph Internet
    EXT["Mail Server Eksternal (Gmail/Outlook/dll.)"]
    CF["Cloudflare DNS (A, MX, SPF, DKIM, DMARC)"]
  end
  subgraph VPS["Server VPS Linux"]
    PF["Postfix MTA (25, 465, 587)"]
    RS["Rspamd Milter (DKIM Sign + SPF/DKIM/DMARC Verify + Spam)"]
    DV["Dovecot (LMTP + IMAPS 993)"]
    VM[("/var/vmail/<domain>/<user> (vmail:5000)")]
    CFG[("/etc/fikpanel/mail/* + /var/lib/rspamd/dkim/*")]
    subgraph FikPanel["FikPanel (Go)"]
      MS["internal/mailserver"]
      WM["internal/mail (Webmail v0.8.0)"]
      CFC["internal/cloudflare"]
      DB[("SQLite mail_domains/mailboxes/aliases/dmarc")]
    end
  end

  EXT <-->|"SMTP 25 (STARTTLS)"| PF
  PF <-->|"Milter 11332"| RS
  PF -->|"LMTP socket"| DV
  DV <--> VM
  WM <-->|"IMAPS 993 / Sub 587 (127.0.0.1)"| DV
  WM -->|"SMTP 587 (127.0.0.1)"| PF
  MS -->|"Tulis atomik + postmap/reload"| CFG
  MS -->|"Auto-Sync DNS"| CFC --> CF
  MS -->|"Tarik laporan RUA XML"| WM
  MS <--> DB
```

### 3.2 Alur Aktivasi Domain & DMARC Bertahap

```mermaid
sequenceDiagram
  participant A as Admin
  participant F as FikPanel
  participant R as Rspamd/Postfix/Dovecot
  participant C as Cloudflare/DNS
  A->>F: Tambah domain example.com (hostname mail.example.com)
  F->>F: Generate DKIM RSA 2048-bit (selector fp202612)
  F->>R: Tulis map domain + kunci DKIM (0640) + reload
  F->>F: Susun rekomendasi A, MX, SPF, DKIM, DMARC (p=none, rua=dmarc@example.com)
  alt Cloudflare terhubung & zona cocok
    A->>F: Klik "Sinkronkan Semua DNS ke Cloudflare"
    F->>C: Upsert A (Proxied=false), MX (10), TXT SPF, TXT DKIM, TXT DMARC
  else DNS manual
    A->>C: Salin 5 record TXT/MX/A dari tabel panduan
  end
  A->>F: Klik "Cek Kesehatan DNS & Deliverability"
  F->>C: Query live miekg/dns (MX/A/SPF/DKIM/DMARC/PTR/DNSBL)
  F-->>A: Skor 95/100 (semua hijau) + pantau laporan DMARC 7 hari → naikkan ke p=quarantine → p=reject
```

---

## 4. Model Keamanan

| Ancaman | Mitigasi | Lokasi |
|---|---|---|
| Open Relay (server dipakai kirim spam anonim) | `smtpd_relay_restrictions = permit_mynetworks, permit_sasl_authenticated, defer_unauth_destination`; submission 465/587 wajib `smtpd_tls_security_level = encrypt` + SASL | `postfix_conf.go` |
| Spoofing antar mailbox lokal | `smtpd_sender_login_maps` mengikat tiap alamat pengirim ke pemilik mailbox/alias sah + `reject_sender_login_mismatch` | `sync.go`, `postfix_conf.go` |
| Akses non-admin mengelola mail server | Seluruh rute `/api/mailserver/*` wajib `AuthMiddleware` + pemeriksaan `user.Role == "admin"` (403 untuk `viewer`) | `mailserver_routes.go` |
| Kebocoran private key DKIM atau hash password | Kunci DKIM `0640 root:_rspamd` (tidak pernah keluar ke API, hanya public key TXT); `/etc/fikpanel/mail/users` `0640 root:dovecot`; password relay SMTP dienkripsi AES-256-GCM di SQLite | `dkim.go`, `sync.go`, `store/mailserver.go` |
| Command/config injection pada domain, localpart, alias, relay | Validasi regex ketat: domain RFC 1123 (`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9-...])+$`), localpart (`^[a-z0-9._+-]{1,64}$`), selector (`^[a-z0-9]{2,32}$`), tolak CR/LF/whitespace/metakarakter sebelum menulis berkas atau memanggil `postmap`/`postsuper` | `validate.go` |
| Zip-bomb / XXE pada laporan DMARC XML | Batas arsip `.gz`/`.zip` maksimal 5 MB terkompresi / 25 MB terdekompresi (`io.LimitReader`), `xml.NewDecoder` Go stdlib (bebas XXE eksternal), maksimal 5000 `<record>` per laporan | `dmarc_parser.go` |
| Brute-force IMAP/SMTP dari internet | Profil jail Fail2ban otomatis (`postfix`, `postfix-sasl`, `dovecot`) + rate limit submission Rspamd (`ratelimit.conf`) | `installer.go` |
| Penghapusan mailbox tak sengaja | Dialog konfirmasi destruktif (`confirmDialog` + opsi hapus direktori Maildir fisik) | `MailboxesTab.svelte` |

---

## 5. Struktur File & Skema Database

```text
internal/
  store/
    migrations/026_mail_server.sql     # mail_domains, mail_mailboxes, mail_aliases, mail_dmarc_reports
    mailserver.go                      # CRUD domain, mailbox, alias, relay config, laporan DMARC
    mailserver_test.go
  mailserver/
    types.go            # Domain, Mailbox, Alias, DNSRecordSpec, HealthReport, DMARCConfig, DMARCReport, QueueItem
    validate.go         # validasi domain/localpart/kuota/SPF/DMARC/selector/queueID
    dkim.go             # generator RSA 2048-bit, format TXT 255-char, rotasi selector
    dns_records.go      # pembangun record A, MX, SPF (validator ≤10 lookup), DKIM, DMARC
    dns_check.go        # pemeriksa live via miekg/dns: MX/A/SPF/DKIM/DMARC/rDNS/Port25/DNSBL + skor 0-100
    dmarc_parser.go     # parser XML/GZIP/ZIP DMARC Aggregate Report (RFC 7489) anti zip-bomb
    postfix_conf.go     # generator template konfigurasi aman Postfix + Dovecot + Rspamd + Fail2ban
    sync.go             # penulis atomik map /etc/fikpanel/mail/* + postmap + reload aman
    installer.go        # installer 1-klik streaming SSE (Postfix, Dovecot, Rspamd) + deteksi status
    queue.go            # inspektor antrean Postfix (`postqueue -j`), flush, delete by queue ID
    manager.go          # orkestrator: domain/mailbox/alias lifecycle, Cloudflare auto-sync, TLS hook, DMARC sync
    *_test.go
  server/
    mailserver_routes.go
    mailserver_routes_test.go
    server.go           # (modify) field mailSrv, init, 18 rute /api/mailserver/*
web/src/
  lib/mailserver/
    types.ts  client.ts
  routes/
    MailServer.svelte
    mailserver/
      StackOverviewTab.svelte   # status Postfix/Dovecot/Rspamd, installer 1-klik SSE, relay SMTP, port 25 check
      DomainsDNSTab.svelte      # daftar domain, skor deliverability, wizard SPF/DKIM/DMARC, 1-klik Sync Cloudflare
      MailboxesTab.svelte       # CRUD mailbox, kuota, ubah sandi, tombol 1-klik "Buka di Webmail", alias & catch-all
      DmarcAnalyticsTab.svelte  # KPI Pass/Fail alignment, tabel sumber pengirim, unggah/tarik laporan RUA XML
      QueueLogsTab.svelte       # antrean mail (flush/hapus) & log mail real-time
  styles/pages/mailserver/
    shared.css  domains.css  mailboxes.css  dmarc.css  queue.css
```

### Skema Migrasi `026_mail_server.sql`

- `mail_domains`: `id, domain UNIQUE, mail_hostname, active, dkim_selector, dkim_public_txt, dkim_key_path, spf_policy, spf_includes, dmarc_policy ('none'|'quarantine'|'reject'), dmarc_pct (1..100), dmarc_adkim ('r'|'s'), dmarc_aspf ('r'|'s'), dmarc_rua, dmarc_ruf, catch_all_target, tls_enabled, created_at, updated_at`
- `mail_mailboxes`: `id, domain_id REFERENCES mail_domains(id) ON DELETE CASCADE, local_part, email UNIQUE, display_name, password_hash, quota_mb (default 1024), active, created_at, updated_at`
- `mail_aliases`: `id, domain_id REFERENCES mail_domains(id) ON DELETE CASCADE, source_email, destination_email, active, created_at`
- `mail_dmarc_reports`: `id, domain_id REFERENCES mail_domains(id) ON DELETE CASCADE, report_id, org_name, begin_ts, end_ts, policy_p, total_count, pass_count, fail_count, records_json, imported_at, UNIQUE(domain_id, org_name, report_id)`

---

## 6. Kontrak API (`/api/mailserver/*`)

Semua endpoint di bawah `AuthMiddleware` + guard `user.Role == "admin"` (HTTP `403` untuk non-admin). Mutasi wajib `X-Panel-Request: 1`.

| Method + Endpoint | Fungsi | Response |
|---|---|---|
| `GET /api/mailserver/status` | Status instalasi & systemd Postfix/Dovecot/Rspamd, versi, IP publik, status port 25, relay config (masked) | `200 StackStatus` |
| `POST /api/mailserver/install` | Instal & konfigurasi awal Postfix + Dovecot + Rspamd + user `vmail` + Fail2ban (asinkron, streaming SSE via task ID) | `202 {task_id}` |
| `GET /api/mailserver/install/{id}/stream` | Stream log instalasi SSE (`data`, `done`) | `text/event-stream` |
| `PUT /api/mailserver/relay` | Simpan/hapus SMTP Relay Host (smart host + password terenkripsi AES-GCM) & reload Postfix | `200 {ok}` |
| `GET /api/mailserver/domains` | Daftar domain mail beserta jumlah mailbox, alias, dan status DMARC/DKIM | `200 {domains}` |
| `POST /api/mailserver/domains` | Tambah domain mail + generate DKIM 2048-bit + tulis map Postfix/Dovecot/Rspamd | `201 {domain, records}` |
| `DELETE /api/mailserver/domains/{id}` | Hapus domain + map + kunci DKIM (opsi `purge_maildir=1`) | `200 {ok}` |
| `GET /api/mailserver/domains/{id}/dns` | Daftar 5 record DNS yang dibutuhkan (`A`, `MX`, `SPF`, `DKIM`, `DMARC`) + hasil cek live & skor 0–100 | `200 {records, health}` |
| `PUT /api/mailserver/domains/{id}/policy` | Perbarui kebijakan **SPF & DMARC** (`p`, `pct`, `adkim`, `aspf`, `rua`, `ruf`, `spf_includes`, `catch_all`) | `200 {domain, records}` |
| `POST /api/mailserver/domains/{id}/dkim/rotate` | Generate selector DKIM baru `fpYYYYMM` + kunci 2048-bit (mode rotasi aman) | `200 {selector, txt_name, txt_value}` |
| `POST /api/mailserver/domains/{id}/dns/sync-cloudflare` | Upsert otomatis `A` (`Proxied=false`), `MX`, `SPF`, `DKIM`, `DMARC` ke zona Cloudflare terhubung | `200 {synced[], warnings[]}` |
| `POST /api/mailserver/domains/{id}/tls/issue` | Terbitkan/pasang sertifikat Let's Encrypt untuk `mail.<domain>` ke SNI Postfix & Dovecot | `200 {ok, expires_at}` |
| `GET /api/mailserver/domains/{id}/mailboxes` | Daftar mailbox + pemakaian disk Maildir aktual (`du`) + alias domain | `200 {mailboxes, aliases}` |
| `POST /api/mailserver/domains/{id}/mailboxes` | Buat mailbox baru (hash sandi, buat Maildir `vmail:vmail`, tulis map, opsional auto-hubungkan ke Webmail) | `201 {mailbox, webmail_account_id?}` |
| `PUT /api/mailserver/mailboxes/{id}` | Ubah kuota, status aktif, nama tampilan, atau reset password mailbox | `200 {mailbox}` |
| `DELETE /api/mailserver/mailboxes/{id}` | Hapus mailbox (`purge_files=1` opsional) & reload map | `200 {ok}` |
| `POST /api/mailserver/domains/{id}/aliases` / `DELETE /api/mailserver/aliases/{id}` | Kelola email alias / forwarder | `201` / `200` |
| `GET /api/mailserver/domains/{id}/dmarc/reports` | Ringkasan & tren Pass/Fail DMARC 30 hari + top sumber pengirim (IP, PTR, SPF/DKIM align, disposition) | `200 {summary, reports}` |
| `POST /api/mailserver/domains/{id}/dmarc/import` | Impor laporan DMARC RUA (unggah `.xml`/`.gz`/`.zip` ATAU tarik otomatis dari mailbox `dmarc@<domain>` lewat `internal/mail`) | `200 {imported, skipped}` |
| `GET /api/mailserver/queue` & `POST /api/mailserver/queue/{action}` | Daftar antrean Postfix (`postqueue -j`), flush (`postqueue -f`), hapus by Queue ID (`postsuper -d`) | `200` |

---

## 7. Global Constraints

- Go `1.26`; **tidak perlu menambah dependency Go baru** (gunakan stdlib + `github.com/miekg/dns` yang sudah ada di `go.mod`).
- SELURUH komentar kode & pesan error user **Bahasa Indonesia**.
- Seluruh endpoint `/api/mailserver/*` wajib `AuthMiddleware` + `user.Role == "admin"`.
- Kunci privat DKIM tidak pernah keluar ke API, log, atau audit; sandi mailbox tidak pernah disimpan plaintext; sandi SMTP relay dienkripsi AES-256-GCM.
- Operasi OS (`apt-get`, `postmap`, `doveadm`, `systemctl`) wajib memiliki fallback aman / mockable interface agar seluruh unit test berjalan 100% di Windows maupun Linux CI non-root tanpa menyentuh `/etc/postfix`.
- Frontend patuh penuh pada `lint:ui` (`UI001–UX001`, `SEC001–SEC005`, `A11Y001`) dan `check:css` (kelas akar unik `.pg-mailserver*` dalam `@layer pages`).
- Verifikasi akhir wajib lolos: `go test -count=1 ./...`, `go vet ./...`, `npm --prefix web run check`, `npm --prefix web run lint:ui`, `npm --prefix web run check:css`, `npm --prefix web run build`, `go build ./...`.

---

## 8. Tasks Implementasi (Bite-Sized, TDD)

### Task 1: Migrasi `026_mail_server.sql` & Store (`internal/store/mailserver.go`)
- **Files:** Create `internal/store/migrations/026_mail_server.sql`, `internal/store/mailserver.go`, `internal/store/mailserver_test.go`.
- **Deliverable:** CRUD teruji untuk `MailDomain`, `MailMailbox`, `MailAlias`, `DMARCReport` (dedup `UNIQUE(domain_id, org_name, report_id)`), dan pengaturan SMTP relay terenkripsi AES-GCM.
- **Verify:** `go test -count=1 ./internal/store/ -run MailServer -v`

### Task 2: Validasi Ketat, Generator DKIM 2048-bit & Builder Record SPF/DKIM/DMARC
- **Files:** Create `internal/mailserver/{types.go,validate.go,dkim.go,dns_records.go}` + `validate_test.go`, `dkim_test.go`, `dns_records_test.go`.
- **Deliverable:**
  - Validasi domain RFC 1123, localpart, selector, kuota, kebijakan DMARC (`none`/`quarantine`/`reject`, `pct 1..100`, `adkim`/`aspf`), dan batas 10 DNS lookup SPF.
  - Generator pasangan RSA 2048-bit (`GenerateDKIMKey`), pemecah string TXT ≤255 karakter per chunk sesuai RFC 1035, dan penulis file kunci berizin `0640`.
  - Generator 5 record lengkap (`A`, `MX`, `SPF`, `DKIM`, `DMARC`) siap tampil & siap sinkron Cloudflare.
- **Verify:** `go test -count=1 ./internal/mailserver/ -run "Validate|DKIM|DNSRecords" -v`

### Task 3: Live DNS & Deliverability Health Checker (`miekg/dns`)
- **Files:** Create `internal/mailserver/dns_check.go`, `internal/mailserver/dns_check_test.go`.
- **Deliverable:**
  - Cek paralel dengan resolver injectable (dapat diuji dengan fake DNS server lokal `miekg/dns` tanpa jaringan): `A` (verifikasi tidak di-proxy Cloudflare Anycast via `cloudflare.IsIPCloudflare`), `MX`, `SPF` (termasuk hitung jumlah DNS lookup rekursif ≤10), `DKIM` (cocokkan public key di DNS dengan `dkim_public_txt`), `DMARC` (parse tag `v=DMARC1; p=...; rua=...`), `PTR/rDNS` (cocokkan balik dengan `mail_hostname`), uji koneksi TCP Port 25 opsional, dan cek DNSBL (`zen.spamhaus.org`, `bl.spamcop.net`, `b.barracudacentral.org`).
  - Kalkulasi skor deliverability 0–100 + daftar saran perbaikan konkret dalam Bahasa Indonesia.
- **Verify:** `go test -count=1 ./internal/mailserver/ -run HealthCheck -v`

### Task 4: Parser Laporan DMARC Aggregate XML (RFC 7489) Anti Zip-Bomb
- **Files:** Create `internal/mailserver/dmarc_parser.go`, `internal/mailserver/dmarc_parser_test.go`.
- **Deliverable:**
  - Dekoder otomatis `.xml`, `.xml.gz`, dan `.zip` dengan batas ukuran ketat (5 MB input, 25 MB dekompresi, maks 5000 record) tanpa risiko XXE.
  - Ekstraksi `report_metadata`, `policy_published`, dan tiap `<record>` (`source_ip`, `count`, `disposition`, `dkim`, `spf`, `header_from`) + agregasi `TotalCount`, `PassCount`, `FailCount`, dan top pengirim gagal/spoofing.
  - Fungsi penarik otomatis laporan dari lampiran email masuk di mailbox `dmarc@<domain>` memanfaatkan `internal/mail.Service`.
- **Verify:** `go test -count=1 ./internal/mailserver/ -run DMARCParse -v`

### Task 5: Generator Konfigurasi Aman & Sinkronisasi Atomik Postfix / Dovecot / Rspamd
- **Files:** Create `internal/mailserver/{postfix_conf.go,sync.go}` + `sync_test.go`.
- **Deliverable:**
  - Template konfigurasi produksi: Postfix (`main.cf` drop-in, `master.cf` submission 465/587 TLS-only + milter Rspamd 11332 + `tls_server_sni_maps` + opsional `relayhost`), Dovecot (`99-fikpanel.conf` LMTP + `passwd-file` + Maildir + kuota + SNI), Rspamd (`dkim_signing.conf`, `dmarc.conf`, `ratelimit.conf`), dan jail Fail2ban.
  - `SyncMaps(ctx)` dengan interface `CommandRunner` & `ConfigRoot` yang dapat diuji penuh di `t.TempDir()`: penulisan atomik temp+rename, izin `0640`, pemanggilan `postmap` & `systemctl reload` aman.
  - Hash sandi mailbox (`{SHA512-CRYPT}` via `doveadm pw` atau Go SHA512-CRYPT murni).
- **Verify:** `go test -count=1 ./internal/mailserver/ -run Sync -v`

### Task 6: Installer 1-Klik SSE, Antrean Postfix & Manager Orkestrator
- **Files:** Create `internal/mailserver/{installer.go,queue.go,manager.go}` + `manager_test.go`.
- **Deliverable:**
  - Installer 1-klik asinkron dengan streaming SSE (`postfix`, `dovecot-imapd`, `dovecot-lmtpd`, `rspamd`, buat user `vmail` UID/GID 5000, buka port UFW 25/465/587/993 secara terkontrol).
  - Parser antrean Postfix (`postqueue -j`), aksi flush & hapus dengan validasi regex Queue ID (`^[A-F0-9]{6,20}$`).
  - `Manager`: orkestrasi tambah domain → DKIM → sync map → **1-Klik Sync Cloudflare** (via `cloudflare.Client.SaveDNSRecord`, paksa `Proxied: false` untuk `A mail.<domain>`) → **1-Klik TLS SNI** → **1-Klik Auto-Connect ke Webmail v0.8.0** (`store.CreateMailAccount` ke `127.0.0.1:993/587`).
- **Verify:** `go test -count=1 ./internal/mailserver/...`

### Task 7: HTTP Routes `/api/mailserver/*` & Wiring Server
- **Files:** Create `internal/server/mailserver_routes.go`, `internal/server/mailserver_routes_test.go`; Modify `internal/server/server.go`.
- **Deliverable:**
  - Seluruh 18 endpoint pada §6 dengan `AuthMiddleware` + middleware/helper `requireAdminRole` (`403` untuk `viewer`), batas upload laporan DMARC 5 MB, pencatatan audit (`mailserver.*`), dan pengujian unit/HTTP (auth, role check, CRUD domain/mailbox, validasi injeksi, DMARC upload).
- **Verify:** `go test -count=1 ./internal/server/ -run MailServer -v` & `go test -count=1 ./...`

### Task 8: Frontend Types, API Client & Stylesheets (`@layer pages`)
- **Files:** Create `web/src/lib/mailserver/{types.ts,client.ts}`, `web/src/styles/pages/mailserver/{shared.css,domains.css,mailboxes.css,dmarc.css,queue.css}`.
- **Deliverable:** Kontrak tipe 1:1 dengan `/api/mailserver/*`, klien `apiFetch`, serta 5 file CSS modular dengan kelas akar unik `.pg-mailserver*`.
- **Verify:** `npm --prefix web run check`, `npm --prefix web run lint:ui`, `npm --prefix web run check:css`

### Task 9: Tab Stack Overview, Installer 1-Klik SSE & Relay SMTP
- **Files:** Create `web/src/routes/mailserver/StackOverviewTab.svelte`.
- **Deliverable:** Kartu status Postfix/Dovecot/Rspamd, konsol live SSE untuk instalasi 1-klik, indikator outbound Port 25, dan form konfigurasi SMTP Relay (smart host) dengan opsi uji kirim.

### Task 10: Tab Domain, Wizard SPF/DKIM/DMARC & 1-Klik Cloudflare Sync
- **Files:** Create `web/src/routes/mailserver/DomainsDNSTab.svelte`.
- **Deliverable:**
  - Kartu skor kesehatan deliverability (0–100) dengan lencana per pemeriksaan (`A`, `MX`, `SPF`, `DKIM`, `DMARC`, `rDNS`, `DNSBL`).
  - Tabel 5 record DNS dengan tombol salin 1-klik + tombol **Sinkronkan Semua ke Cloudflare** + tombol **Rotasi Kunci DKIM** + tombol **Terbitkan TLS `mail.<domain>`**.
  - **DMARC Policy Wizard**: pemilih tahap (`Pantau p=none` → `Karantina p=quarantine` → `Tolak p=reject`), slider `pct`, alignment `adkim`/`aspf`, alamat laporan `rua`/`ruf`, serta pratinjau string TXT real-time.

### Task 11: Tab Mailbox, Alias & Integrasi 1-Klik Buka di Webmail + Tab Analitik DMARC & Antrean
- **Files:** Create `web/src/routes/mailserver/{MailboxesTab.svelte,DmarcAnalyticsTab.svelte,QueueLogsTab.svelte}`.
- **Deliverable:**
  - CRUD Mailbox dengan kuota progres bar, reset sandi, tombol 1-klik **Buka di Webmail** (langsung menghubungkan & mengarahkan ke `#/mail`), serta manajemen Alias & Catch-All.
  - Dashboard **Analitik DMARC**: 4 KPI (Total Email, Lolos Alignment %, Gagal/Spoofing, Organisasi Pelapor), tabel rincian sumber IP + status SPF/DKIM + disposition, tombol **Tarik Laporan dari Mailbox `dmarc@`** & unggah manual `.xml/.gz/.zip`.
  - Tab **Antrean & Log**: daftar antrean Postfix + tombol Flush/Hapus + penampil log `/var/log/mail.log` / `journalctl -u postfix -u dovecot -u rspamd`.

### Task 12: Halaman Utama `MailServer.svelte`, Navigasi, i18n, Build & Dokumentasi
- **Files:** Create `web/src/routes/MailServer.svelte`; Modify `web/src/lib/layout/nav.ts`, `web/src/App.svelte`, `web/src/lib/i18n/{id,en}.ts`, `web/src/lib/layout/CommandPalette.svelte`, `THREAT-MODEL.md`, `documentation.md`, `documentation-api.md`.
- **Deliverable:** Rute `#/mailserver` aktif di sidebar (grup `website` tepat di bawah `Webmail`), Command Palette (`mailserver postfix dovecot dkim spf dmarc`), full build + `go test -count=1 ./...` + rilis `v0.9.0`.

---

## 9. Verifikasi Akhir & Uji Produksi

```powershell
go vet ./...
go test -count=1 ./...
npm --prefix web run check
npm --prefix web run lint:ui
npm --prefix web run check:css
npm --prefix web run build
go build ./...
```

Uji lapangan (Ubuntu/Debian VPS dengan domain nyata):
1. Jalankan 1-klik Install Stack → Postfix, Dovecot, Rspamd berstatus `active`.
2. Tambah domain → klik **Sinkronkan ke Cloudflare** → klik **Cek Kesehatan DNS** → MX, A (`Proxied=false`), SPF, DKIM, DMARC hijau.
3. Buat mailbox `admin@domain.com` + centang hubungkan ke Webmail → buka `#/mail` → kirim email uji ke Gmail/mail-tester.com → verifikasi header `Authentication-Results` menampilkan `spf=pass`, `dkim=pass`, `dmarc=pass`.
4. Impor contoh laporan DMARC RUA `.xml.gz` → verifikasi KPI & tabel sumber IP tampil akurat di tab Analitik DMARC.
5. Naikkan kebijakan DMARC dari `p=none` → `p=quarantine` → `p=reject` lewat Wizard dan sinkronkan ulang ke Cloudflare.
