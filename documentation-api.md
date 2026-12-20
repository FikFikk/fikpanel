# Dokumentasi Spesifikasi API & Tugas Terjadwal (fikpanel)

## 1. Daftar Endpoint API

### 1.0 Pemeriksaan Kesehatan (Health Check)

| Field             | Detail                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /healthz`                                                                                        |
| Auth Required     | No                                                                                                    |
| Headers           | Tidak ada                                                                                             |
| Query Params      | Tidak ada                                                                                             |
| Request Body      | Tidak ada                                                                                             |
| Response          | HTTP 200 `{"status": "ok"}`                                                                           |
| Notes             | Endpoint liveness probe publik untuk load balancer, container orchestrator, atau pemantau status dev. |

### 1.1 Autentikasi & Sesi

| Field             | Detail                                                                                                                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/login`                                                                                                                                                                                                                                                      |
| Auth Required     | No                                                                                                                                                                                                                                                                          |
| Headers           | `Content-Type: application/json`                                                                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                   |
| Request Body      | `username` (string, wajib), `password` (string, wajib), `totp_code` (string, opsional: kode OTP 6 digit atau kode pemulihan 8 karakter)                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "user": {"id": 1, "username": "admin", "role": "admin", "totp_enabled": true}}` + Cookie `panel_session`; atau HTTP 200 `{"ok": false, "require_totp": true}` bila 2FA aktif dan `totp_code` belum disertakan                                        |
| Notes             | Rate limited: 5 kegagalan per 15 menit per IP. Mendukung verifikasi 2FA TOTP RFC 6238 (±1 step) maupun kode pemulihan sekali pakai. Masa berlaku sesi mengikuti preferensi `session_hours` (6–720 jam, default 24 jam). Cookie disetel `HttpOnly; Secure; SameSite=Strict`. |

| Field             | Detail                                                                 |
| ----------------- | ---------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/logout`                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                           |
| Headers           | `X-Panel-Request: 1`                                                   |
| Query Params      | Tidak ada                                                              |
| Request Body      | Tidak ada                                                              |
| Response          | HTTP 200 `{"ok": true}`                                                |
| Notes             | Menghapus token dari tabel `sessions` dan membersihkan cookie browser. |

| Field             | Detail                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/auth/me`                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                           |
| Headers           | Tidak ada                                                                                              |
| Query Params      | Tidak ada                                                                                              |
| Request Body      | Tidak ada                                                                                              |
| Response          | HTTP 200 `{"id": 1, "username": "admin", "role": "admin", "sudo_active": true, "totp_enabled": false}` |
| Notes             | Mengembalikan profil pengguna aktif, status window otorisasi sudo, serta status aktivasi 2FA TOTP.     |

| Field             | Detail                                                                              |
| ----------------- | ----------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/sudo`                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                              |
| Query Params      | Tidak ada                                                                           |
| Request Body      | `password` (string, wajib)                                                          |
| Response          | HTTP 200 `{"ok": true, "sudo_until": 1771747800}`                                   |
| Notes             | Mengaktifkan window sudo selama 5 menit untuk eksekusi aksi sensitif/terminal root. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/password`                                                                                                                                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                    |
| Request Body      | `old_password` (string, wajib — kata sandi akun yang sedang login), `new_password` (string, wajib, min 8 karakter), `target_user_id` (int64, opsional — khusus role `admin` untuk memperbarui sandi akun lain seperti `root`/`admin`)                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "message": "Kata sandi akun admin berhasil diperbarui; ...", "target_username": "admin"}`; HTTP 400 / HTTP 403                                                                                                                                                                                                        |
| Notes             | Selalu memverifikasi `old_password` terhadap akun yang sedang login, mengenkripsi sandi baru dengan Argon2id (19 MiB), mencabut sesi lain akun target (untuk akun sendiri sesi browser saat ini dipertahankan), menghapus entri `admin-credentials.txt`, serta mencatat audit `auth.password_change_success` / `auth.password_change_other`. |

| Field             | Detail                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/auth/users`                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                     |
| Headers           | Tidak ada                                                                                                                                                                                        |
| Query Params      | Tidak ada                                                                                                                                                                                        |
| Request Body      | Tidak ada                                                                                                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "current_user": "admin", "current_id": 1, "users": [{"id": 1, "username": "admin", "role": "admin", "totp_enabled": true, "last_login_at": 179..., "is_current": true}]}` |
| Notes             | Admin menerima daftar seluruh akun panel untuk pemilihan target ganti sandi adaptif; non-admin hanya melihat akunnya sendiri.                                                                    |

---

### 1.2 Pemantauan Sistem (Monitoring & Metrik)

| Field             | Detail                                                                                                                                                                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/overview`                                                                                                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                           |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                              |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                              |
| Response          | HTTP 200 `{"system": {"hostname": "ip-172-31-45-195", "os": "Ubuntu 24.04", "arch": "amd64", "version": "0.3.10", "uptime_sec": 3600}, "sites_count": 0, "databases_count": 0, "cron_count": 0, "latest_metric": {...}, "server_time": {"unix": 1793160893, "timezone_name": "UTC", "offset_sec": 0}}` |
| Notes             | Menyediakan ringkasan status sistem, ringkasan jumlah resource, metrik terkini, nomor versi rilis FikPanel yang aktif, serta objek `server_time` (waktu epoch unix, nama timezone, dan offset detik) untuk sinkronisasi live clock global di header Topbar.                                            |

| Field             | Detail                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/metrics/live`                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                  |
| Headers           | `Accept: text/event-stream`                                                                                                   |
| Query Params      | Tidak ada                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                     |
| Response          | HTTP 200 SSE stream data CPU, RAM, disk, network, dan load average setiap 1 detik                                             |
| Notes             | Ticker 1 detik hanya aktif bila terdapat subscriber SSE aktif. Buffer awal 300 titik (5 menit) dikirim saat inisiasi koneksi. |

---

### 1.3 Pengelolaan Situs (Sites & Virtual Host)

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites`                                                                                                                                                                                                                                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                  |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                     |
| Query Params      | `mock_nginx` (string, opsional, `0` untuk simulasi belum terpasang)                                                                                                                                                                                                                                                                                                           |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                     |
| Response          | HTTP 200 `{"sites": [{"id": 1, "domain": "example.com", "kind": "static", "root_path": "/var/www/site", "ssl_mode": "letsencrypt", "has_git": true, "git_branch": "main", "git_repo": "user/repo", "git_commit": "abc1234", "has_cicd": true, "cicd_provider": "github-actions"}], "web_server": {"name": "nginx", "installed": true, "version": "1.24.0", "running": true}}` |
| Notes             | Mengembalikan seluruh virtual host terkelola beserta status ketersediaan, runtime Nginx web server, metadata Git, serta deteksi otomatis alur kerja CI/CD (GitHub Actions / Self-Hosted Action Runner / GitLab CI).                                                                                                                                                           |

| Field             | Detail                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/software`                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                              |
| Headers           | Tidak ada                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                 |
| Response          | HTTP 200 `{"software": [{"name": "nginx", "display_name": "Nginx Web Server", "installed": true, "version": "1.24.0", "running": true}]}` |
| Notes             | Mendeteksi ketersediaan paket software utama (Nginx, Apache, MySQL, PHP, Node.js, Python) via binary path dan systemctl.                  |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/software/install`                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                            |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | `package` (string, wajib: "nginx", "mysql", "php", dll)                                           |
| Response          | HTTP 200 `{"ok": true, "package": "nginx", "message": "Proses instalasi nginx berhasil dimulai"}` |
| Notes             | Memicu pemasangan dependensi software sistem via task manager / daemon dan dicatat ke audit log.  |

| Field             | Detail                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/meta`                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                             |
| Headers           | Tidak ada                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                |
| Request Body      | Tidak ada                                                                                                                                |
| Response          | HTTP 200 `{"php_versions": ["8.3", "8.2"], "server_ips": ["203.0.113.10"]}`                                                              |
| Notes             | Versi PHP dideteksi dari `/etc/php/*/fpm`. IP server = env `FIKPANEL_PUBLIC_IP` + IP publik (api.ipify.org, cache 1 jam) + IP interface. |

| Field             | Detail                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/check-domains`                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                           |
| Request Body      | `domains` (string, wajib, multi-baris, maks 4096 karakter), `add_www` (bool), `exclude_id` (int, opsional, untuk edit), `dns` (bool, sertakan resolusi DNS)                         |
| Response          | HTTP 200 `{"primary", "aliases": [], "checks": [{"input", "domain", "wildcard", "auto", "error"}], "dns": [{"domain", "ips", "points_here", "error"}], "server_ips": [], "valid"}`  |
| Notes             | Dipakai validasi realtime form. `valid=false` bila ada format salah, duplikat, domain dipakai situs lain, atau tidak ada domain non-wildcard. Status DNS tidak memengaruhi `valid`. |

| Field             | Detail                                                                                                                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/error-pages/preview`                                                                                                                                                                  |
| Auth Required     | No (Bebas diakses untuk embedding iframe internal dan tab baru)                                                                                                                                       |
| Headers           | `X-Frame-Options: SAMEORIGIN`, `Content-Security-Policy: frame-ancestors 'self'`                                                                                                                      |
| Query Params      | `code` (string: "403", "404", "500", "502", "503", "200", "ready")                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                             |
| Response          | HTTP 200 format HTML `text/html; charset=utf-8`                                                                                                                                                       |
| Notes             | Menyajikan pratinjau langsung template halaman galat pitch-black FikPanel Edge dengan animasi conic rainbow border berputar, laci telemetri diagnostik, jam UTC live, dan status switcher interaktif. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/sites`                                                                                                                                                                                                                                                                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                        |
| Request Body      | `domains` (string, wajib, satu per baris), `add_www` (bool), `kind` (string, wajib: `php`, `node`, `go`, `python`, `static`, `proxy`), `user` (string, opsional, default `fikpanel`), `upstream` (string, wajib jika proxy/node/go/python), `root_path` (string, opsional, default `/home/<user>/<runtime>/<domain>`), `php_version` (string `X.Y`, untuk php), `description` (string, maks 200) |
| Response          | HTTP 201 objek `Site` (`id`, `domain`, `aliases`, `kind`, `root_path`, `ssl_status`=none, ...); HTTP 400 validasi gagal                                                                                                                                                                                                                                                                          |
| Notes             | Tanpa opsi SSL (SSL diaktifkan setelah dibuat). Membuat direktori `/home/<user>/<runtime>/<domain>` dengan berkas starter sesuai runtime (package.json+server.js untuk Node, main.go untuk Go, main.py untuk Python, index.html untuk Static/PHP), render vhost port 80 + lokasi ACME, `nginx -t`, reload. Gagal = baris DB dihapus & file dipulihkan. Dicatat audit `site.create`.              |

| Field             | Detail                                                                                                                                                                                                                                                                                                                             |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/{id}`                                                                                                                                                                                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                       |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                          |
| Response          | HTTP 200 `{"site": Site, "domains": [], "certificate": {"status", "issuer", "not_before", "not_after", "domains", "signature", "key_type", "last_error"}, "ssl_job": {"running", "step", "ok", "message"}}`; HTTP 404                                                                                                              |
| Notes             | Dipoll UI tiap 1,5 detik selama `ssl_job.running=true`. Objek `Site` pada `GET /api/sites` dan `GET /api/sites/{id}` menyertakan hasil probe kesehatan live (`live_status`: `running`/`down`/`degraded`/`stopped`, `live_detail`) dan sumber penghitung permintaan (`request_source`: `nginx`/`global_log`/`waf`/`tunnel`/`none`). |

| Field             | Detail                                                                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/sites/{id}`                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                   |
| Request Body      | Sama dengan `POST /api/sites` (payload lengkap)                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "site": Site, "ssl_reset": bool}`                                                                                                                                    |
| Notes             | Bila domain/alias berubah saat sertifikat `issued`, sertifikat dihapus (`ssl_reset=true`). Pergantian domain utama ikut mengganti nama file vhost. Gagal diterapkan = data DB dikembalikan. |

| Field             | Detail                                                                               |
| ----------------- | ------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/sites/{id}/toggle`                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                         |
| Headers           | `X-Panel-Request: 1`                                                                 |
| Query Params      | Tidak ada                                                                            |
| Request Body      | Tidak ada                                                                            |
| Response          | HTTP 200 `{"ok": true, "id": 2, "enabled": 0}`                                       |
| Notes             | Nonaktif = file di-rename `.conf.disabled` lalu reload; gagal = status dikembalikan. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `DELETE /api/sites/{id}`                                                                                                                                                                                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                             |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                     |
| Query Params      | `delete_files` (`1`/`0`), `delete_db` (`1`/`0`), `backup_first` (`1`/`0`)                                                                                                                                                                                                                                                |
| Request Body      | Opsional JSON: `delete_files` (bool), `delete_db` (bool), `backup_first` (bool)                                                                                                                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "id": 2, "backup_file": "/var/backups/fikpanel/domain-pre-delete-20261029.tar.gz", "deleted_db": "domain_db", "deleted_files": true}`                                                                                                                                                             |
| Notes             | Menghapus vhost Nginx & SSL, menghentikan proses PM2 terkait, dan secara opsional mencadangkan dump SQL (`mysqldump`) + seluruh folder proyek ke `/var/backups/fikpanel/<domain>-pre-delete-<timestamp>.tar.gz` sebelum menghapus database fisik MySQL (`DROP DATABASE` & `DROP USER`) dan direktori proyek secara aman. |

| Field             | Detail                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/{id}/vhost`                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                   |
| Headers           | Tidak ada                                                                                      |
| Query Params      | Tidak ada                                                                                      |
| Request Body      | Tidak ada                                                                                      |
| Response          | HTTP 200 `{"content": "server { ... }"}`                                                       |
| Notes             | Preview hanya-baca hasil render template sesuai pengaturan situs & status sertifikat saat ini. |

| Field             | Detail                                                                                                                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/ssl`                                                                                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                                                                                                                            |
| Request Body      | `enabled` (bool), `force_https` (bool), `hsts` (bool, diabaikan bila `force_https=false`), `issue` (bool, paksa terbit ulang), `skip_dns` (bool, lewati prasyarat DNS), `cloudflare` (bool, mode Cloudflare Flexible SSL tanpa blok 443 pada origin) |
| Response          | HTTP 200 `{"ok": true, "issuing": bool, "ssl_job": {...}}`; HTTP 400 DNS belum siap / wildcard; HTTP 409 job masih berjalan                                                                                                                          |
| Notes             | Penerbitan berjalan async (ACME HTTP-01 via `x/crypto/acme`, staging bila `FIKPANEL_ACME_STAGING=1`). Otomatis menerbitkan bila `enabled=true` dan belum `issued`. Mode non-Linux disimulasikan ±4 detik. Audit `ssl.settings` & `ssl.issue`.        |

| Field             | Detail                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/vhost`                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                             |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                   |
| Query Params      | Tidak ada                                                                                                                                |
| Request Body      | `content` (string, wajib, isi vhost Nginx lengkap)                                                                                       |
| Response          | HTTP 200 `{"ok": true}`; HTTP 400 sintaks Nginx tidak valid                                                                              |
| Notes             | Memvalidasi sintaks dengan `nginx -t` sebelum menulis berkas aktif dan me-reload Nginx. Menyediakan rollback otomatis jika reload gagal. |

| Field             | Detail                                                                                                                                                                                                        |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/ssl/custom`                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                        |
| Query Params      | Tidak ada                                                                                                                                                                                                     |
| Request Body      | `key` (string, wajib, format PEM), `cert` (string, wajib, format PEM / fullchain)                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "certificate": {...}}`; HTTP 400 pasangan sertifikat/kunci tidak cocok                                                                                                                 |
| Notes             | Memvalidasi pasangan kunci privat dan sertifikat TLS melalui Go `crypto/tls`, mengekstrak metadata masa aktif, menyimpan berkas ke direktori SSL domain, mengaktifkan `ssl_mode=custom`, dan me-reload Nginx. |

| Field             | Detail                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/{id}/ssl/certs`                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                  |
| Headers           | Tidak ada                                                                                                                     |
| Query Params      | Tidak ada                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                     |
| Response          | HTTP 200 `{"cert": string, "key": string}`                                                                                    |
| Notes             | Mengembalikan isi berkas `fullchain.pem` dan `privkey.pem` yang terpasang pada domain untuk keperluan inspeksi atau cadangan. |

| Field             | Detail                                                                                                                                                                                                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/sites/{id}/logs`                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                             |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                |
| Query Params      | `type` (string, opsional: "access" atau "error", default "access")                                                                                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "domain": "example.com", "type": "access", "content": string, "log_path": "/var/log/nginx/...", "request_count": 120, "request_source": "nginx"}`                                                                                                 |
| Notes             | Membaca potongan 200 baris terakhir lintas seluruh vhost domain (`sites-enabled` & `conf.d` + fallback global) sekaligus mengembalikan jalur berkas log aktif (`log_path`) dan jumlah permintaan terbaru (`request_count`, `request_source`) untuk sinkronisasi live UI. |

| Field             | Detail                                                                       |
| ----------------- | ---------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/logs/clear`                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                 |
| Headers           | `X-Panel-Request: 1`                                                         |
| Query Params      | Tidak ada                                                                    |
| Request Body      | Tidak ada                                                                    |
| Response          | HTTP 200 `{"ok": true}`                                                      |
| Notes             | Mengosongkan berkas log akses dan error untuk domain terpilih secara instan. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/git-pull`                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| Request Body      | Opsional JSON: `run_composer` (bool, default `true`), `run_migrate` (bool, default `true`), `clear_cache` (bool, default `true`)                                                                                                                                                                                                                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "domain": string, "branch": string, "repo": string, "old_commit": string, "new_commit": string, "commit_message": string, "updated": bool, "output": string}`                                                                                                                                                                                                                                                                            |
| Notes             | Khusus situs dengan direktori `.git` (`has_git=true`). Mencadangkan `.env` lokal di memori, menyuntikkan token GitHub sementara untuk repositori privat, menjalankan `git pull --ff-only origin <branch>` (fallback `fetch` + `reset --hard`), memulihkan `.env`, lalu mengeksekusi `composer install`, `php artisan migrate --force`, sanitasi otomatis policy Filament Shield (`{{ ViewAny }}`), `php artisan optimize:clear`, dan perbaikan izin `www-data`. |

---

### 1.3a Nginx Manager

Semua endpoint: Auth Required = Yes (Cookie `panel_session`); request mutasi wajib header `Content-Type: application/json` + `X-Panel-Request: 1`; body maks 3 MB.

| Field               | Detail                                                                            |
| ------------------- | --------------------------------------------------------------------------------- |
| Method + Endpoint   | `GET /api/software/nginx/status`                                                  |
| Query Params / Body | Tidak ada                                                                         |
| Response            | HTTP 200 `{"installed", "running", "version", "pid", "uptime", "config_ok", ...}` |
| Notes               | Sumber status badge Nginx di halaman Sites & Services.                            |

| Field             | Detail                                                                   |
| ----------------- | ------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/software/nginx/service`                                       |
| Request Body      | `action` (string, wajib: start/stop/restart/reload)                      |
| Response          | HTTP 200 `{"ok": true, "status": {...}}`; HTTP 400 bila `nginx -t` gagal |
| Notes             | start/restart/reload didahului uji sintaks `nginx -t`.                   |

| Field             | Detail                                               |
| ----------------- | ---------------------------------------------------- |
| Method + Endpoint | `GET` / `POST /api/software/nginx/settings`          |
| Request Body      | `daemon` (bool, watchdog auto-start), `alert` (bool) |
| Response          | HTTP 200 `{"settings": {"daemon", "alert"}}`         |
| Notes             | Disimpan pada tabel `settings`.                      |

| Field             | Detail                                                                   |
| ----------------- | ------------------------------------------------------------------------ |
| Method + Endpoint | `GET` / `POST /api/software/nginx/config`                                |
| Request Body      | `content` (string, wajib, isi `nginx.conf`)                              |
| Response          | GET: `{"path", "content"}`; POST: `{"ok": true}`; HTTP 400 sintaks salah |
| Notes             | File sementara diuji, backup rotasi 10 file, rename atomik, reload.      |

| Field             | Detail                                                                         |
| ----------------- | ------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/software/nginx/versions`, `POST /api/software/nginx/versions/switch` |
| Request Body      | `version` (string, wajib, salah satu versi tersedia)                           |
| Response          | GET: `{"current", "available": [], "job"}`; POST: `{"ok", "target"}`           |
| Notes             | Ganti versi via apt sebagai job async; progres dibaca dari `job`.              |

| Field             | Detail                                                                                                        |
| ----------------- | ------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/software/nginx/load`                                                                                |
| Response          | HTTP 200 metrik `stub_status` (active, accepts, handled, requests, reading, writing, waiting) + proses worker |
| Notes             | Butuh `stub_status` pada localhost; data simulasi di non-Linux.                                               |

| Field             | Detail                                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET` / `POST /api/software/nginx/optimize`                                                                                                             |
| Request Body      | Directive optimasi (`worker_processes`, `worker_connections`, `keepalive_timeout`, `client_max_body_size`, `server_names_hash_bucket_size`, gzip, dll.) |
| Response          | GET: nilai saat ini; POST: `{"ok": true}`; HTTP 400 nilai di luar batas                                                                                 |
| Notes             | `server_names_hash_bucket_size` wajib kelipatan 32.                                                                                                     |

| Field             | Detail                                                                          |
| ----------------- | ------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/software/nginx/error-log`, `POST /api/software/nginx/error-log/clear` |
| Query Params      | `lines` (int, opsional, jumlah baris akhir)                                     |
| Response          | GET: `{"path", "lines", "content"}`; POST: `{"ok": true}`                       |
| Notes             | Clear = truncate file, bukan hapus.                                             |

---

### 1.4 Supervisor Layanan (Services)

| Field             | Detail                                                                                                                                                                         |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/services`                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                   |
| Headers           | Tidak ada                                                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                      |
| Request Body      | Tidak ada                                                                                                                                                                      |
| Response          | HTTP 200 `{"services": [{"unit": "nginx.service", "active_state": "active", "sub_state": "running", "protected": 0}]}`                                                         |
| Notes             | Menampilkan status unit yang terdaftar di tabel `managed_services` dengan auto-discovery dinamis unit sistem nyata terpasang (Nginx, MySQL, PHP-FPM, Docker, Redis, SSH, dll). |

| Field             | Detail                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/services/{unit}/action`                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                         |
| Query Params      | Tidak ada                                                                                      |
| Request Body      | `action` (string, wajib: start/stop/restart/reload)                                            |
| Response          | HTTP 200 `{"ok": true, "unit": "nginx.service", "action": "restart"}`                          |
| Notes             | Validasi allowlist nama unit. Jika `protected=1`, aksi stop membutuhkan verifikasi sudo aktif. |

---

### 1.5 Terminal Web Interaktif (WebSocket PTY)

| Field             | Detail                                                                                                                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/terminal/ws`                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`) + Validasi Same-Origin `Origin == Host`                                                                                                                                                                 |
| Headers           | `Upgrade: websocket`, `Connection: Upgrade`                                                                                                                                                                                          |
| Query Params      | `server_id` (int64, opsional, `0` = node lokal, `>0` = remote SSH), `cols` (int, default `120`), `rows` (int, default `32`)                                                                                                          |
| Request Body      | Frame biner raw PTY I/O (ketikan, paste, `Ctrl+C` `\x03`) dan frame teks JSON kontrol `{"type": "resize", "cols": 120, "rows": 32}` / `{"type": "input", "data": "..."}` / `{"type": "ping"}`                                        |
| Response          | HTTP 101 Switching Protocols; frame biner output PTY + frame JSON kontrol `meta`, `exit`, `error` (`host_key_mismatch`)                                                                                                              |
| Notes             | Membuka Linux PTY asli (`creack/pty`, langsung di `$HOME` / `~`) atau remote SSH PTY melalui `SSHPool` dengan verifikasi host key TOFU. Keepalive ping setiap 25 detik dan pembersihan process group otomatis saat koneksi terputus. |

### 1.7 AI Copilot & Manajemen Provider LLM

| Field             | Detail                                                                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/ai/providers`                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "providers": [{"id": 1, "name": "Omniroute", "kind": "openai_compat", "base_url": "https://...", "model": "gpt-4o", "api_key": "sk-••••••", "has_key": true, "is_default": true}]}` |
| Notes             | Seluruh kunci API disensor otomatis demi keamanan (hanya menampilkan 3 karakter awal dan 4 karakter akhir).                                                                                                |

| Field             | Detail                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/ai/providers`                                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                    |
| Request Body      | `name` (string, wajib), `kind` (string, wajib: `openai_compat`/`anthropic`/`gemini`), `base_url` (string, wajib), `model` (string, wajib), `api_key` (string, opsional), `is_default` (bool) |
| Response          | HTTP 200 `{"ok": true, "provider": {...}}`; HTTP 400 validasi gagal                                                                                                                          |
| Notes             | Provider pertama yang didaftarkan otomatis berstatus default. Mendukung gateway kustom (Omniroute, 9router, OpenAI, Groq, Ollama).                                                           |

| Field             | Detail                                                                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/ai/providers/{id}`                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                        |
| Query Params      | Tidak ada                                                                                                                                     |
| Request Body      | `name` (string), `kind` (string), `base_url` (string), `model` (string), `api_key` (string, kosongkan jika tidak diubah), `is_default` (bool) |
| Response          | HTTP 200 `{"ok": true}`                                                                                                                       |
| Notes             | Jika field `api_key` dikirim string kosong, kunci yang tersimpan sebelumnya tetap dipertahankan.                                              |

| Field             | Detail                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/ai/providers/{id}`                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                |
| Headers           | `X-Panel-Request: 1`                                                                                                                        |
| Query Params      | Tidak ada                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true}`                                                                                                                     |
| Notes             | Menghapus provider. Bila provider yang dihapus berstatus default, sistem otomatis mengalihkan status default ke provider lain yang tersisa. |

| Field             | Detail                                          |
| ----------------- | ----------------------------------------------- |
| Method + Endpoint | `POST /api/ai/providers/{id}/default`           |
| Auth Required     | Yes (Cookie `panel_session`)                    |
| Headers           | `X-Panel-Request: 1`                            |
| Query Params      | Tidak ada                                       |
| Request Body      | Tidak ada                                       |
| Response          | HTTP 200 `{"ok": true}`                         |
| Notes             | Menyetel provider sebagai provider aktif utama. |

| Field             | Detail                                                                                                                          |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/ai/providers/test`                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                          |
| Query Params      | Tidak ada                                                                                                                       |
| Request Body      | `id` (int, opsional), `kind` (string, wajib), `base_url` (string, wajib), `model` (string, wajib), `api_key` (string, opsional) |
| Response          | HTTP 200 `{"ok": true, "latency_ms": 142, "reply": "PONG"}`; HTTP 400 koneksi gagal                                             |
| Notes             | Melakukan ping verifikasi konektivitas ke LLM sebelum konfigurasi disimpan.                                                     |

| Field             | Detail                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/ai/conversations`                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                              |
| Headers           | Tidak ada                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "conversations": [{"id": 1, "title": "Cek Nginx", "updated_at": 1792896000, "message_count": 4}]}` |
| Notes             | Daftar percakapan terurut berdasarkan aktivitas waktu terbaru (`updated_at` descending).                                  |

| Field             | Detail                                                 |
| ----------------- | ------------------------------------------------------ |
| Method + Endpoint | `POST /api/ai/conversations`                           |
| Auth Required     | Yes (Cookie `panel_session`)                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` |
| Query Params      | Tidak ada                                              |
| Request Body      | `title` (string, opsional, default: 'Percakapan Baru') |
| Response          | HTTP 200 `{"ok": true, "conversation": {...}}`         |
| Notes             | Membuat sesi percakapan kosong baru secara manual.     |

| Field             | Detail                                                             |
| ----------------- | ------------------------------------------------------------------ |
| Method + Endpoint | `DELETE /api/ai/conversations/{id}`                                |
| Auth Required     | Yes (Cookie `panel_session`)                                       |
| Headers           | `X-Panel-Request: 1`                                               |
| Query Params      | Tidak ada                                                          |
| Request Body      | Tidak ada                                                          |
| Response          | HTTP 200 `{"ok": true}`                                            |
| Notes             | Menghapus sesi percakapan dan seluruh pesan di dalamnya (CASCADE). |

| Field             | Detail                                                     |
| ----------------- | ---------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/ai/conversations`                             |
| Auth Required     | Yes (Cookie `panel_session`)                               |
| Headers           | `X-Panel-Request: 1`                                       |
| Query Params      | Tidak ada                                                  |
| Request Body      | Tidak ada                                                  |
| Response          | HTTP 200 `{"ok": true}`                                    |
| Notes             | Menghapus seluruh riwayat percakapan milik pengguna aktif. |

| Field             | Detail                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/ai/conversations/{id}/messages`                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                |
| Headers           | Tidak ada                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "conversation": {...}, "messages": [{"id": 1, "role": "user", "content": "...", "ts": 1792896000}]}` |
| Notes             | Mengambil kronologi riwayat pesan dalam satu percakapan.                                                                    |

| Field             | Detail                                                                                                                                                                                                                     |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/ai/chat`                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                     |
| Query Params      | Tidak ada                                                                                                                                                                                                                  |
| Request Body      | `conversation_id` (int, opsional), `message` (string, wajib), `provider_id` (int, opsional)                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "conversation_id": 1, "response": "...", "provider_name": "Omniroute", "model": "gpt-4o", "actions": [{"label": "Restart Nginx", "action": "service.restart", "target": "nginx.service"}]}`         |
| Notes             | Jika `conversation_id` 0, otomatis membuat percakapan baru dengan judul dari 35 karakter awal pesan. Bila provider gagal/offline, otomatis fallback ke diagnostik lokal. Seluruh pesan diredaksi dari pola secret (BR-04). |

---

| Field             | Detail                                                                                                   |
| ----------------- | -------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/overview`                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                             |
| Headers           | Tidak ada                                                                                                |
| Query Params      | Tidak ada                                                                                                |
| Request Body      | Tidak ada                                                                                                |
| Response          | HTTP 200 `{"system": {...}, "counts": {"sites_total": 0, "services_active": 3}, "latest_metric": {...}}` |
| Notes             | Menyajikan ringkasan agregat server, spesifikasi kernel, jumlah website aktif, dan metrik terkini.       |

| Field             | Detail                                                                        |
| ----------------- | ----------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/toggle`                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                  |
| Headers           | `X-Panel-Request: 1`                                                          |
| Query Params      | Tidak ada                                                                     |
| Request Body      | Tidak ada                                                                     |
| Response          | HTTP 200 `{"ok": true, "id": 1, "enabled": 0}`                                |
| Notes             | Mengaktifkan atau menonaktifkan konfigurasi vhost situs secara on/off atomik. |

| Field             | Detail                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/audit`                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                          |
| Headers           | Tidak ada                                                                                             |
| Query Params      | `limit` (int, default: 50)                                                                            |
| Request Body      | Tidak ada                                                                                             |
| Response          | HTTP 200 `{"logs": [{"id": 1, "ts": 1771747200, "actor": "user", "action": "site.create", "ok": 1}]}` |
| Notes             | Riwayat audit kejadian keamanan sistem. Retensi 90 hari.                                              |

| Field             | Detail                                                                              |
| ----------------- | ----------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/terminal/exec`                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                              |
| Query Params      | Tidak ada                                                                           |
| Request Body      | `command` (string, wajib)                                                           |
| Response          | HTTP 200 `{"ok": true, "command": "uptime", "output": "..."}`                       |
| Notes             | Konsol perintah terminal terisolasi aman dengan validasi allowlist perintah sistem. |

---

### 1.6 Manajemen Berkas (File Manager)

| Field             | Detail                                                                                                                             |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/files/list`                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                       |
| Headers           | Tidak ada                                                                                                                          |
| Query Params      | `path` (string, opsional, default: root aplikasi), `search` (string, opsional)                                                     |
| Request Body      | Tidak ada                                                                                                                          |
| Response          | HTTP 200 `{"current_path": "...", "parent_path": "...", "items": [...], "total_dirs": 7, "total_files": 13, "total_size": 981571}` |
| Notes             | Menampilkan isi direktori dengan metadata nama, ukuran, permissions (mode), owner, waktu modifikasi, dan ekstensi.                 |

| Field             | Detail                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/files/read`                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                            |
| Headers           | Tidak ada                                                                               |
| Query Params      | `path` (string, wajib), `download` (int, opsional, `1` untuk attachment)                |
| Request Body      | Tidak ada                                                                               |
| Response          | HTTP 200 `{"ok": true, "path": "...", "content": "..."}` atau stream file biner         |
| Notes             | Membaca konten teks untuk editor internal (batas 5 MB) atau streaming unduhan langsung. |

| Field             | Detail                                                                                     |
| ----------------- | ------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/files/save`                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                     |
| Query Params      | Tidak ada                                                                                  |
| Request Body      | `path` (string, wajib), `content` (string, wajib)                                          |
| Response          | HTTP 200 `{"ok": true, "message": "berkas berhasil disimpan", "path": "..."}`              |
| Notes             | Menyimpan perubahan isi berkas teks langsung ke disk dengan pencatatan audit log otomatis. |

| Field             | Detail                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/new`                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                    |
| Query Params      | Tidak ada                                                                                 |
| Request Body      | `parent_path` (string, wajib), `name` (string, wajib), `type` (string: "file" atau "dir") |
| Response          | HTTP 200 `{"ok": true, "path": "...", "name": "...", "type": "file"}`                     |
| Notes             | Membuat berkas baru atau folder baru dengan sanitasi karakter ilegal.                     |

| Field             | Detail                                                                     |
| ----------------- | -------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/rename`                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                     |
| Query Params      | Tidak ada                                                                  |
| Request Body      | `path` (string, wajib), `new_name` (string, wajib)                         |
| Response          | HTTP 200 `{"ok": true, "path": "...", "name": "..."}`                      |
| Notes             | Mengganti nama berkas atau folder dengan proteksi penimpaan file yang ada. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/delete`                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                          |
| Query Params      | Tidak ada                                                                                       |
| Request Body      | `paths` (array string, wajib)                                                                   |
| Response          | HTTP 200 `{"ok": true, "deleted": 1, "errors": []}`                                             |
| Notes             | Menghapus satu atau beberapa berkas/folder secara rekursif dengan proteksi terhadap root drive. |

| Field             | Detail                                                        |
| ----------------- | ------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/chmod`                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`        |
| Query Params      | Tidak ada                                                     |
| Request Body      | `path` (string, wajib), `mode` (string oktal, misal "0755")   |
| Response          | HTTP 200 `{"ok": true, "path": "...", "mode": "0755"}`        |
| Notes             | Mengubah izin hak akses berkas (POSIX chmod) via angka oktal. |

| Field             | Detail                                                                   |
| ----------------- | ------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/files/upload`                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                             |
| Headers           | `multipart/form-data`, `X-Panel-Request: 1`                              |
| Query Params      | Tidak ada                                                                |
| Request Body      | Form fields: `destination` (string), `files` (file multipart binary)     |
| Response          | HTTP 200 `{"ok": true, "uploaded": 2, "files": ["app.js", "style.css"]}` |
| Notes             | Mengunggah satu atau beberapa berkas secara bersamaan (maks 100 MB).     |

| Field             | Detail                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/paste`                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                  |
| Query Params      | Tidak ada                                                                                               |
| Request Body      | `action` (string: "copy" atau "cut"), `source_paths` (array string), `destination_dir` (string)         |
| Response          | HTTP 200 `{"ok": true, "processed": 1, "action": "copy", "errors": []}`                                 |
| Notes             | Operasi penempelan berkas hasil salin atau potong (move) dengan penanganan fallback direktori rekursif. |

| Field             | Detail                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/files/compress`                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                 |
| Query Params      | Tidak ada                                                                                              |
| Request Body      | `paths` (array string), `zip_name` (string), `dest_dir` (string)                                       |
| Response          | HTTP 200 `{"ok": true, "path": "...", "name": "archive.zip"}`                                          |
| Notes             | Mengompresi daftar berkas dan folder secara rekursif menjadi berkas arsip .zip via stdlib archive/zip. |

| Field             | Detail                                                                           |
| ----------------- | -------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/remote-download`                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                           |
| Query Params      | Tidak ada                                                                        |
| Request Body      | `url` (string, wajib), `dest_dir` (string, wajib), `filename` (string, opsional) |
| Response          | HTTP 200 `{"ok": true, "path": "...", "filename": "...", "bytes": 102400}`       |
| Notes             | Mengunduh berkas dari URL publik langsung ke direktori target di server.         |

| Field             | Detail                                                                                 |
| ----------------- | -------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/symlink`                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                 |
| Query Params      | Tidak ada                                                                              |
| Request Body      | `target_path` (string, wajib), `link_name` (string, wajib), `dest_dir` (string, wajib) |
| Response          | HTTP 200 `{"ok": true, "path": "...", "name": "..."}`                                  |
| Notes             | Membuat tautan simbolik (soft link) POSIX/OS filesystem.                               |

| Field             | Detail                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/files/search-content`                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                     |
| Query Params      | Tidak ada                                                                                                  |
| Request Body      | `dir` (string, wajib), `query` (string, wajib)                                                             |
| Response          | HTTP 200 `{"ok": true, "matches": [{"file": "...", "line": 10, "text": "..."}], "count": 1}`               |
| Notes             | Memindai isi berkas teks di dalam direktori target untuk menemukan kata kunci dengan batas hasil 50 baris. |

### 1.10 Header Keamanan HTTP Global (Security Headers)

Setiap respon dari backend panel menyematkan serangkaian header pengamanan HTTP berlapis:

| Header                               | Nilai                                                                                                                                                                                                                            | Penjelasan                                                            |
| ------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------- |
| `X-Content-Type-Options`             | `nosniff`                                                                                                                                                                                                                        | Mencegah MIME sniffing oleh peramban                                  |
| `X-Frame-Options`                    | `DENY`                                                                                                                                                                                                                           | Mencegah serangan clickjacking (halaman dilarang dimuat dalam iframe) |
| `Referrer-Policy`                    | `strict-origin-when-cross-origin`                                                                                                                                                                                                | Mengurangi kebocoran data URL rujukan                                 |
| `Permissions-Policy`                 | `camera=(), microphone=(), geolocation=()`                                                                                                                                                                                       | Menonaktifkan sensor perangkat sensitif di aplikasi                   |
| `Cross-Origin-Opener-Policy`         | `same-origin`                                                                                                                                                                                                                    | Isolasi proses peramban untuk mencegah eksploitasi Spectre/meltdown   |
| `Cross-Origin-Resource-Policy`       | `same-origin`                                                                                                                                                                                                                    | Mencegah aset dibaca oleh domain asing                                |
| `Content-Security-Policy` _(statis)_ | `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'` | Menjamin hanya skrip, font, dan aset internal yang dapat dieksekusi   |

---

### 1.11 Manajemen Database & Antrean Tugas (Databases & Task Queue)

Semua endpoint: Auth Required = Yes (Cookie `panel_session`); request mutasi wajib menyertakan header `Content-Type: application/json` dan `X-Panel-Request: 1`.

| Field             | Detail                                                                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/engines`                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                         |
| Headers           | `Content-Type: application/json`                                                                                                                                                                     |
| Query Params      | `mock_db` (string, opsional, `1` / `0` untuk simulasi dev)                                                                                                                                           |
| Request Body      | Tidak ada                                                                                                                                                                                            |
| Response          | HTTP 200 `{"engines": [{"name": "mysql", "display_name": "MySQL / MariaDB", "installed": true, "version": "10.11.6", "running": true, "port": 3306}, {"name": "mongodb", "installed": false, ...}]}` |
| Notes             | Digunakan oleh frontend untuk merender status badge dan menentukan apakah antarmuka menampilkan state "Belum Terkonfigurasi" atau tabel database.                                                    |

| Field             | Detail                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/databases/install`                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                       |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                          |
| Request Body      | `engine` (string, wajib: `mongodb` / `mysql` / `postgresql` / `redis`), `version` (string, wajib: `6.0` / `7.0` / `8.0` dll), `mode` (string: `native` / `docker`) |
| Response          | HTTP 202 `{"ok": true, "task_id": "task_abc123", "message": "Proses instalasi dimulai"}`                                                                           |
| Notes             | Mendaftarkan pekerjaan instalasi ke `task_queue` SQLite dan mengeksekusi worker di latar belakang. Mengembalikan `task_id` untuk streaming log.                    |

| Field             | Detail                                                                                                           |
| ----------------- | ---------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/tasks/:id/stream`                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                     |
| Headers           | `Accept: text/event-stream`                                                                                      |
| Query Params      | Tidak ada                                                                                                        |
| Request Body      | Tidak ada                                                                                                        |
| Response          | HTTP 200 SSE `data: {"type": "log", "chunk": "..."}\n\ndata: {"type": "status", "status": "success"}\n\n`        |
| Notes             | Mengalirkan output terminal eksekusi instalasi secara real-time ke modal Task Manager / Messages Box di browser. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/:engine/list`                                                                                                                                                                                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                |
| Headers           | `Content-Type: application/json`                                                                                                                                                                                                                                                                                                                            |
| Query Params      | `search` (string, opsional)                                                                                                                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                   |
| Response          | HTTP 200 `{"databases": [{"name": "app_db", "user": "app_user", "size_bytes": 10485760, "backup_count": 2, "location": "localhost", "note": "Production DB"}]}`                                                                                                                                                                                             |
| Notes             | Menghasilkan daftar database aktif dari engine terkait. Menghitung ukuran riil database secara dinamis langsung dari host engine (`information_schema.TABLES` untuk MySQL/MariaDB dan `pg_database_size` untuk PostgreSQL) serta menyinkronkan nilai `size_bytes` ke SQLite panel. Menolak jika engine belum terpasang dengan HTTP 412 Precondition Failed. |

| Field             | Detail                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/databases/:engine/create`                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                              |
| Request Body      | `name` (string, wajib), `username` (string, wajib), `password` (string, wajib), `access_host` (string, default `localhost`), `note` (string, opsional) |
| Response          | HTTP 201 `{"ok": true, "database": "app_db", "user": "app_user"}`                                                                                      |
| Notes             | Membuat database, akun user, dan memberikan hak akses grant secara otomatis. Dicatat ke audit log.                                                     |

| Field             | Detail                                                                                                                                                                                                                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/databases/:engine/:name/password` (atau `POST`)                                                                                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                         |
| Request Body      | `password` (string, wajib)                                                                                                                                                                                                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "message": "Kata sandi database kostash berhasil diperbarui"}`                                                                                                                                                                                                                             |
| Notes             | Memperbarui kata sandi pengguna database di engine fisik host (`CREATE USER IF NOT EXISTS` dan `ALTER USER` untuk scope `localhost` dan `127.0.0.1` pada MySQL/MariaDB) serta memperbarui catatan vault di SQLite FikPanel. Mengizinkan login SSO phpMyAdmin secara instan tanpa kendala autentikasi soket lokal. |

| Field             | Detail                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/databases/:engine/:name`                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                             |
| Headers           | `X-Panel-Request: 1`                                                                     |
| Query Params      | Tidak ada                                                                                |
| Request Body      | Tidak ada                                                                                |
| Response          | HTTP 200 `{"ok": true, "message": "Database berhasil dihapus"}`                          |
| Notes             | Menghapus database dan user terkait. Memerlukan konfirmasi modal destruktif di frontend. |

| Field             | Detail                                                                                                                     |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/:engine/service`                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                     |
| Query Params      | Tidak ada                                                                                                                  |
| Request Body      | `action` (string, wajib: `start`, `stop`, `restart`, `reload`)                                                             |
| Response          | HTTP 200 `{"ok": true, "engine": "mysql", "action": "restart", "running": true, "message": "Layanan berhasil di-restart"}` |
| Notes             | Mengontrol status proses daemon database pada host OS systemd.                                                             |

| Field             | Detail                                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/:engine/switch-version`                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                 |
| Request Body      | `version` (string, wajib), `backup_first` (bool, default `true`)                                                                                                          |
| Response          | HTTP 202 `{"ok": true, "task_id": "task_switch_mysql_...", "message": "Proses migrasi versi sedang berjalan..."}`                                                         |
| Notes             | Menjalankan tugas migrasi versi di latar belakang. Jika `backup_first=true`, sistem mengekspor cadangan snapshot seluruh database otomatis sebelum mengganti paket biner. |

| Field             | Detail                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/:engine/config`                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                              |
| Headers           | `Content-Type: application/json`                                                          |
| Query Params      | Tidak ada                                                                                 |
| Request Body      | Tidak ada                                                                                 |
| Response          | HTTP 200 `{"ok": true, "engine": "mysql", "path": "/etc/mysql/my.cnf", "content": "..."}` |
| Notes             | Mengambil isi berkas konfigurasi utama mesin database.                                    |

| Field             | Detail                                                                     |
| ----------------- | -------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/:engine/config`                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                     |
| Query Params      | Tidak ada                                                                  |
| Request Body      | `content` (string, wajib)                                                  |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi berhasil disimpan"}`        |
| Notes             | Menyimpan pembaruan konfigurasi daemon dan mencatat aksi ke riwayat audit. |

| Field             | Detail                                                            |
| ----------------- | ----------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/:engine/logs`                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                      |
| Headers           | `Content-Type: application/json`                                  |
| Query Params      | Tidak ada                                                         |
| Request Body      | Tidak ada                                                         |
| Response          | HTTP 200 `{"ok": true, "engine": "mysql", "logs": "..."}`         |
| Notes             | Menyajikan potongan log galat (error log) terbaru mesin database. |

| Field             | Detail                                                                                                                                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/webgui/status`                                                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`                                                                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "installed": true, "software": "phpMyAdmin / FikPanel Web Client", "port": 888, "panel_host": "127.0.0.1:1405", "available_domains": [{"domain": "kostash.my.id", "ssl": true, "url": "https://kostash.my.id/phpmyadmin/"}], "has_domains": true}` |
| Notes             | Memeriksa ketersediaan antarmuka visual database, daftar domain situs aktif untuk akses via domain, dan port server.                                                                                                                                                      |

| Field             | Detail                                                                                                                                                                                                                                                   |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/webgui/sso`                                                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session` + **Step-Up Vault Unlocked**)                                                                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                |
| Request Body      | `database` (string, opsional), `username` (string, opsional), `password` (string, opsional), `access_mode` (`"panel"` / `"domain"` / `"custom_port"`), `target_domain` (string, opsional mis. `"kostash.my.id"`), `custom_port` (int, opsional mis. 888) |
| Response          | HTTP 200 `{"ok": true, "installed": true, "access_mode": "panel", "url": "/pma/index.php?sso_token=...", "token": "..."}`; HTTP `423 Locked` jika Vault masih terkunci                                                                                   |
| Notes             | Menghasilkan token SSO acak 256-bit (`crypto/rand`) sekali pakai (berlaku 45 detik) khusus engine `mysql` tanpa meneruskan kredensial/parameter query mentah dan tanpa auto-provisioning diam-diam.                                                      |

| Field             | Detail                                                                                                   |
| ----------------- | -------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/webgui/toggle-public`                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                             |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                   |
| Query Params      | Tidak ada                                                                                                |
| Request Body      | `enabled` (bool, wajib)                                                                                  |
| Response          | HTTP 200 `{"ok": true, "public_access": true, "message": "Akses publik phpMyAdmin berhasil diaktifkan"}` |
| Notes             | Mengatur pembukaan port ke jaringan publik atau membatasinya hanya untuk akses lokal / panel.            |

| Field             | Detail                                                                                                                                                                                                                                     |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `ALL /pma/` atau `ALL /phpmyadmin/` atau `ALL /phpMyAdmin/`                                                                                                                                                                                |
| Auth Required     | Yes (**Wajib Cookie `panel_session` via `AuthMiddleware` & `IPAllowlistMiddleware`**)                                                                                                                                                      |
| Headers           | `Accept: text/html, application/json, text/css, */*`                                                                                                                                                                                       |
| Query Params      | `sso_token` (string, token SSO sekali pakai berlaku 45 detik)                                                                                                                                                                              |
| Request Body      | Mendukung seluruh payload HTTP (GET, POST form submission login phpMyAdmin, AJAX query)                                                                                                                                                    |
| Response          | HTTP 200 mengalirkan dokumen HTML/aset dari proses anak PHP built-in unprivileged (`www-data`) pada port loopback ephemeral milik FikPanel sendiri; HTTP `401 Unauthorized` bila belum login panel; HTTP `503` bila paket belum terpasang. |
| Notes             | Proxy menghapus cookie `panel_session` sebelum diteruskan ke upstream, membatasi `docRoot` khusus folder phpMyAdmin, serta menyerialisasi payload SSO via JSON escape aman anti-breakout `</script>`.                                      |

| Field             | Detail                                                                  |
| ----------------- | ----------------------------------------------------------------------- |
| Method + Endpoint | `GET /pma/api/tables`                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                            |
| Headers           | `Content-Type: application/json`                                        |
| Query Params      | Tidak ada                                                               |
| Request Body      | Tidak ada                                                               |
| Response          | HTTP 200 `{"ok": true, "tables": ["users", "sites", "databases", ...]}` |
| Notes             | Mengambil daftar tabel yang ada dalam database sistem aktif.            |

| Field             | Detail                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /pma/api/query`                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                               |
| Headers           | `Content-Type: application/json`                                                                           |
| Query Params      | Tidak ada                                                                                                  |
| Request Body      | `query` (string SQL, wajib)                                                                                |
| Response          | HTTP 200 `{"ok": true, "columns": ["id", "username"], "rows": [[1, "admin"]], "count": 1, "time_ms": 0.8}` |
| Notes             | Mengeksekusi perintah SQL secara interaktif dan mengembalikan hasil grid data.                             |

---

### 1.9 Manajemen Docker & Kontainerisasi (10 Modul Lengkap)

| Field             | Detail                                                                                                                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/status`                                                                                                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                 |
| Response          | HTTP 200 `{"installed": true, "compose_installed": true, "running": true, "version": "26.1.4", "compose_version": "v2.27.1", "containers_total": 4, "containers_running": 3, "images_total": 6, "volumes_total": 5, "networks_total": 3}` |
| Notes             | Mengembalikan status kesehatan daemon Docker, versi biner, dan agregasi kuantitas resource.                                                                                                                                               |

| Field             | Detail                                                                                                                                                                                                                                                   |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/system-info`                                                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                             |
| Headers           | Tidak ada                                                                                                                                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                |
| Response          | HTTP 200 `{"hostname": "node-01", "os_version": "Ubuntu 24.04 LTS", "architecture": "x86_64", "kernel_version": "6.8.0-31", "cpu_cores": 8, "memory_size": "16 GB", "unix_address": "unix:///var/run/docker.sock", "data_directory": "/var/lib/docker"}` |
| Notes             | Mengambil spesifikasi lengkap host sistem untuk tab Overview dan Settings.                                                                                                                                                                               |

| Field             | Detail                                                                                                                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/config`                                                                                                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                 |
| Response          | HTTP 200 `{"registry_mirrors": ["https://hub-mirror.c.163.com"], "compose_path": "/usr/local/bin/docker-compose", "log_rotation": true, "log_max_size": "10m", "log_max_file": "3", "raw_json": "{\n  \"log-driver\": \"json-file\"\n}"}` |
| Notes             | Membaca berkas konfigurasi daemon resmi `/etc/docker/daemon.json`.                                                                                                                                                                        |

| Field             | Detail                                                                        |
| ----------------- | ----------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/config`                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                        |
| Query Params      | Tidak ada                                                                     |
| Request Body      | `DockerDaemonConfig` (objek konfigurasi daemon.json lengkap atau `raw_json`)  |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi Docker berhasil disimpan"}`    |
| Notes             | Menyimpan dan menerapkan konfigurasi daemon ke disk serta mencatat audit log. |

| Field             | Detail                                                                   |
| ----------------- | ------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/docker/service/{action}`                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                             |
| Headers           | `X-Panel-Request: 1`                                                     |
| Query Params      | Path param `{action}`: `start`, `stop`, `restart`, `repair`              |
| Request Body      | Tidak ada                                                                |
| Response          | HTTP 200 `{"ok": true, "message": "Layanan Docker berhasil di-restart"}` |
| Notes             | Mengontrol unit systemd daemon Docker host.                              |

| Field             | Detail                                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/install`                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                            |
| Headers           | `X-Panel-Request: 1`                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "task_id": "task_docker_install_1771747900", "message": "Tugas instalasi Docker telah dikirim ke antrean tugas (Messages Box)"}` |
| Notes             | Mengotomatisasi instalasi paket Docker CE dan Docker Compose melalui background task worker.                                                            |

| Field             | Detail                                                                                                                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/containers`                                                                                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                  |
| Headers           | Tidak ada                                                                                                                                                                                                                     |
| Query Params      | Tidak ada                                                                                                                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "containers": [{"id": "a1b2c3d4", "names": ["/web"], "image": "nginx:alpine", "state": "running", "ports": [{"public_port": 8080, "private_port": 80}], "cpu_percent": 0.5, "mem_usage": "24.5 MB"}]}` |
| Notes             | Mengambil daftar seluruh kontainer aktif maupun berhenti beserta metrik utilisasinya.                                                                                                                                         |

| Field             | Detail                                                                                                                                                           |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/containers`                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                        |
| Request Body      | `name` (string), `image` (string), `ports` (array string), `volumes` (array string), `environment` (array string), `restart_policy` (string), `command` (string) |
| Response          | HTTP 200 `{"ok": true, "message": "Kontainer berhasil dibuat dan dijalankan"}`                                                                                   |
| Notes             | Membuat kontainer baru dan langsung menjalankannya dengan opsi port mapping dan volume persisten.                                                                |

| Field             | Detail                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/containers/{id}/{action}`                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                          |
| Headers           | `X-Panel-Request: 1`                                                                                  |
| Query Params      | Path param `{id}`: ID kontainer; `{action}`: `start`, `stop`, `restart`, `pause`, `unpause`, `delete` |
| Request Body      | Tidak ada                                                                                             |
| Response          | HTTP 200 `{"ok": true, "message": "Aksi restart pada kontainer berhasil"}`                            |
| Notes             | Mengontrol siklus hidup kontainer; aksi delete memerlukan konfirmasi modal pengguna.                  |

| Field             | Detail                                                                       |
| ----------------- | ---------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/containers/{id}/logs`                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                 |
| Headers           | Tidak ada                                                                    |
| Query Params      | `lines` (int, default: 200)                                                  |
| Request Body      | Tidak ada                                                                    |
| Response          | HTTP 200 `{"ok": true, "logs": "[2026-10-25 20:00:00] Starting service..."}` |
| Notes             | Mengambil cuplikan log kontainer dari driver log daemon.                     |

| Field             | Detail                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/images`                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                |
| Headers           | Tidak ada                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "images": [{"id": "sha256:...", "repository": "nginx", "tag": "alpine", "size_human": "45.2 MB", "containers": 1}]}` |
| Notes             | Menampilkan seluruh citra yang telah tersimpan di repositori lokal.                                                                         |

| Field             | Detail                                                                      |
| ----------------- | --------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/images/pull`                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                      |
| Query Params      | Tidak ada                                                                   |
| Request Body      | `image` (string, misal: `"redis:7-alpine"`)                                 |
| Response          | HTTP 200 `{"ok": true, "message": "Citra redis:7-alpine berhasil diunduh"}` |
| Notes             | Menarik citra resmi dari registri Docker Hub atau registri privat aktif.    |

| Field             | Detail                                                       |
| ----------------- | ------------------------------------------------------------ |
| Method + Endpoint | `DELETE /api/docker/images/{id}`                             |
| Auth Required     | Yes (Cookie `panel_session`)                                 |
| Headers           | `X-Panel-Request: 1`                                         |
| Query Params      | `force` (bool, opsional)                                     |
| Request Body      | Tidak ada                                                    |
| Response          | HTTP 200 `{"ok": true, "message": "Citra berhasil dihapus"}` |
| Notes             | Menghapus citra dari penyimpanan lokal host.                 |

| Field             | Detail                                                                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/images/search`                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                   |
| Headers           | Tidak ada                                                                                                                                                      |
| Query Params      | `q` (string kata kunci pencarian)                                                                                                                              |
| Request Body      | Tidak ada                                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "results": [{"name": "postgres", "description": "The PostgreSQL object-relational database...", "stars": 14000, "is_official": true}]}` |
| Notes             | Melakukan kueri langsung ke Docker Hub Registry API untuk menemukan citra komunitas dan resmi.                                                                 |

| Field             | Detail                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/volumes`                                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "volumes": [{"name": "db_data", "driver": "local", "mountpoint": "/var/lib/docker/volumes/db_data/_data", "size_human": "240 MB", "ref_count": 1}]}` |
| Notes             | Mengembalikan daftar volume persisten host beserta referensi keterikatannya.                                                                                                |

| Field             | Detail                                                        |
| ----------------- | ------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/volumes`                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`        |
| Query Params      | Tidak ada                                                     |
| Request Body      | `name` (string, wajib), `driver` (string, default: `"local"`) |
| Response          | HTTP 200 `{"ok": true, "message": "Volume berhasil dibuat"}`  |
| Notes             | Menginisialisasi volume baru pada sistem berkas host.         |

| Field             | Detail                                                                          |
| ----------------- | ------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/docker/volumes/{name}`                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                    |
| Headers           | `X-Panel-Request: 1`                                                            |
| Query Params      | Tidak ada                                                                       |
| Request Body      | Tidak ada                                                                       |
| Response          | HTTP 200 `{"ok": true, "message": "Volume berhasil dihapus"}`                   |
| Notes             | Menghapus volume persisten dari sistem berkas host setelah konfirmasi pengguna. |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/volumes/prune`                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | `X-Panel-Request: 1`                                                                              |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | Tidak ada                                                                                         |
| Response          | HTTP 200 `{"ok": true, "message": "Volume tak terpakai berhasil dibersihkan"}`                    |
| Notes             | Menjalankan perintah prune untuk mengosongkan seluruh volume yang tidak lagi digunakan kontainer. |

| Field             | Detail                                                                                                                                                                  |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/networks`                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                            |
| Headers           | Tidak ada                                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "networks": [{"id": "net1", "name": "app-net", "driver": "bridge", "subnet": "172.28.0.0/16", "gateway": "172.28.0.1", "containers_count": 2}]}` |
| Notes             | Menampilkan seluruh jaringan virtual Docker aktif.                                                                                                                      |

| Field             | Detail                                                                           |
| ----------------- | -------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/networks`                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                           |
| Query Params      | Tidak ada                                                                        |
| Request Body      | `name` (string, wajib), `driver` (string), `subnet` (string), `gateway` (string) |
| Response          | HTTP 200 `{"ok": true, "message": "Network berhasil dibuat"}`                    |
| Notes             | Membuat jaringan virtual baru dengan isolasi subnet khusus.                      |

| Field             | Detail                                                         |
| ----------------- | -------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/docker/networks/{id}`                             |
| Auth Required     | Yes (Cookie `panel_session`)                                   |
| Headers           | `X-Panel-Request: 1`                                           |
| Query Params      | Tidak ada                                                      |
| Request Body      | Tidak ada                                                      |
| Response          | HTTP 200 `{"ok": true, "message": "Network berhasil dihapus"}` |
| Notes             | Menghapus jaringan virtual non-bawaan dari host.               |

| Field             | Detail                                                                                                                                                                  |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/compose`                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                            |
| Headers           | Tidak ada                                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "projects": [{"name": "web-stack", "status": "running", "config_path": "/www/dk_project/web-stack/docker-compose.yml", "containers_count": 2}]}` |
| Notes             | Mengembalikan seluruh direktori proyek Docker Compose terdaftar di `/www/dk_project`.                                                                                   |

| Field             | Detail                                                                                             |
| ----------------- | -------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/compose/up`                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                       |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                             |
| Query Params      | Tidak ada                                                                                          |
| Request Body      | `name` (string, wajib), `yaml` (string YAML, wajib)                                                |
| Response          | HTTP 200 `{"ok": true, "message": "Stack Compose berhasil dijalankan"}`                            |
| Notes             | Menyimpan berkas `docker-compose.yml` ke direktori proyek dan mengeksekusi `docker compose up -d`. |

| Field             | Detail                                                                  |
| ----------------- | ----------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/compose/down`                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                  |
| Query Params      | Tidak ada                                                               |
| Request Body      | `name` (string, wajib)                                                  |
| Response          | HTTP 200 `{"ok": true, "message": "Stack Compose berhasil dihentikan"}` |
| Notes             | Mengeksekusi `docker compose down` pada direktori proyek.               |

| Field             | Detail                                                                                                                                                   |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/templates`                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                             |
| Headers           | Tidak ada                                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                                |
| Request Body      | Tidak ada                                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "templates": [{"id": "wordpress", "name": "WordPress + MariaDB", "category": "cms", "default_port": 8080, "env_params": [...]}]}` |
| Notes             | Mengambil katalog template aplikasi 1-klik terisolasi (WordPress, Redis, Postgres, MySQL, Nginx, Portainer, Uptime Kuma, dll.).                          |

| Field             | Detail                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/templates/deploy`                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                |
| Query Params      | Tidak ada                                                                                             |
| Request Body      | `template_id` (string), `name` (string), `port` (int), `volume_path` (string), `env_values` (object)  |
| Response          | HTTP 200 `{"ok": true, "message": "Aplikasi berhasil dipasang dan berjalan"}`                         |
| Notes             | Memasang dan menyalakan aplikasi instan dengan parameter port dan volume yang dikonfigurasi pengguna. |

| Field             | Detail                                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/registries`                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                            |
| Headers           | Tidak ada                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "registries": [{"id": "reg_default", "name": "Docker Hub Official", "url": "https://index.docker.io/v1/", "is_default": true}]}` |
| Notes             | Mengembalikan daftar kredensial registri privat yang telah didaftarkan.                                                                                 |

| Field             | Detail                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/registries`                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                  |
| Query Params      | Tidak ada                                                                               |
| Request Body      | `name` (string, wajib), `url` (string, wajib), `username` (string), `password` (string) |
| Response          | HTTP 200 `{"ok": true, "message": "Registri berhasil ditambahkan"}`                     |
| Notes             | Mendaftarkan akun autentikasi registri kontainer privat baru.                           |

| Field             | Detail                                                          |
| ----------------- | --------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/docker/registries/{id}`                            |
| Auth Required     | Yes (Cookie `panel_session`)                                    |
| Headers           | `X-Panel-Request: 1`                                            |
| Query Params      | Tidak ada                                                       |
| Request Body      | Tidak ada                                                       |
| Response          | HTTP 200 `{"ok": true, "message": "Registri berhasil dihapus"}` |
| Notes             | Menghapus registri privat terdaftar.                            |

### System & Performance Console (Host, Process, Network, Swap/Memory, Cleaner, Updates & Diagnostics)

Semua endpoint di bawah ini membutuhkan sesi autentikasi (`Cookie: panel_session`), dan seluruh permintaan mutasi (`POST`/`DELETE`) wajib menyertakan header `X-Panel-Request: 1` (serta `Content-Type: application/json` jika membawa payload JSON).

| Field             | Detail                                                                                                                                                                                                                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/overview`                                                                                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                             |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "overview": {"is_linux": true, "hostname": "vps01", "os": "Ubuntu 24.04", "kernel": "6.8.0", "cpu_cores": 4, "load_1": 0.42, "mem_used_pct": 54.1, "swap_used_pct": 4.2, "zombie_procs": 0, "oom_kills_recent": 0, "needs_reboot": false, "disks": [{"mountpoint": "/", "used_pct": 42.3, "inodes_pct": 12.1}]}}` |
| Notes             | Menyajikan telemetri host real dari `/etc/os-release`, `/proc/*`, status proses, deteksi `/var/run/reboot-required`, hitungan OOM Killer terbaru, serta partisi blok dan inode fisik (tanpa pseudo-fs).                                                                                                                                  |

| Field             | Detail                                                                                                                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/disk-hogs`                                                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                 |
| Request Body      | `path` (string, wajib, allowlist: `/`, `/var`, `/var/log`, `/www`, `/home`, `/opt`, `/usr`)                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "result": {"target_path": "/var", "total_bytes": 5368709120, "entries": [{"path": "/var/lib", "size_bytes": 2147483648, "percent": 40.0}]}}`; HTTP 400 bila path di luar allowlist |
| Notes             | Menjalankan `du -x -B1 --max-depth=1` dengan batas waktu 15 detik untuk mengembalikan 15 subdirektori terbesar tanpa melintas ke pseudo-filesystem.                                                       |

| Field             | Detail                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/system/reboot`                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                              |
| Request Body      | `confirm_hostname` (string, wajib persis sama dengan hostname host)                                                                                    |
| Response          | HTTP 200 `{"ok": true, "message": "Server akan reboot dalam 2 detik"}`; HTTP 400 bila hostname tidak cocok atau host non-Linux                         |
| Notes             | Mencatat audit `system.reboot` lalu menjadwalkan `systemctl reboot` (fallback `shutdown -r now`) setelah jeda 2 detik agar respons HTTP terkirim utuh. |

| Field             | Detail                                                                                                                                                                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/processes`                                                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                            |
| Headers           | Tidak ada                                                                                                                                                                                                                               |
| Query Params      | `limit` (int, default `60`, maks `200`), `sort` (`cpu`/`mem`/`pid`), `search` (string), `filter` (`all`/`nonroot`/`zombie`)                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "processes": [{"pid": 1234, "ppid": 1, "user": "www-data", "state": "R", "cpu": 1.5, "mem_pct": 2.3, "memory": 45.2, "threads": 4, "elapsed": "02:15:10", "command": "php-fpm: pool www", "protected": false}]}` |
| Notes             | Mengambil proses aktual dari `ps` dengan dukungan pengurutan, pencarian, filter kategori, dan flag `protected` untuk daemon vital.                                                                                                      |

| Field             | Detail                                                                                                                                                                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/system/processes/{pid}`                                                                                                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "process": {"pid": 1234, "name": "node", "user": "www-data", "exe": "/usr/bin/node", "cwd": "/www/app", "cmdline": "...", "rss_bytes": 134217728, "swap_bytes": 0, "threads": 6, "fd_count": 28, "nice": 0, "oom_score": 14, "protected": false}}`; HTTP 400 bila PID tidak ditemukan |
| Notes             | Membaca metadata proses mendalam langsung dari `/proc/<pid>/{status,cmdline,exe,cwd,fd,oom_score,stat}`.                                                                                                                                                                                                     |

| Field             | Detail                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/processes/{pid}/kill`                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                               |
| Headers           | `X-Panel-Request: 1`                                                                                                                                       |
| Query Params      | `signal` (`TERM`/`KILL`/`HUP`, default `TERM`) atau legacy `force=true` (`KILL`)                                                                           |
| Request Body      | Tidak ada                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "pid": 1234, "signal": "TERM"}`; HTTP 400 bila PID dilindungi atau sinyal tidak valid                                               |
| Notes             | Memblokir keras penghentian PID ≤ 1, proses daemon FikPanel sendiri, serta daemon vital (`init`, `systemd`, `sshd`). Mencatat audit `system.process_kill`. |

| Field             | Detail                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/processes/{pid}/renice`                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                |
| Query Params      | Tidak ada                                                                                             |
| Request Body      | `priority` (int, wajib, rentang `-10` sampai `19`)                                                    |
| Response          | HTTP 200 `{"ok": true, "pid": 1234, "priority": 5}`; HTTP 400 bila PID ≤ 1 atau nilai di luar rentang |
| Notes             | Mengubah prioritas penjadwalan CPU proses via `renice` dan mencatat audit `system.process_renice`.    |

| Field             | Detail                                                                                                                                                                                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/ports`                                                                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                          |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "is_linux": true, "ports": [{"proto": "tcp", "port": "80", "address": "0.0.0.0", "program": "nginx", "pid": 800, "exposed_public": true, "service": "HTTP", "can_kill": true}], "connections": {"ESTABLISHED": 14, "LISTEN": 8, "TIME-WAIT": 3, "SYN-RECV": 0, "CLOSE-WAIT": 0, "TOTAL": 25}}` |
| Notes             | Memindai soket listening (`ss -tulnp`) lengkap dengan deteksi IPv6, status eksposur publik/lokal, flag proteksi `can_kill`, serta ringkasan distribusi state koneksi TCP (`ss -tan`).                                                                                                                                 |

| Field             | Detail                                                                                                                                                                                                                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/memory`                                                                                                                                                                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "memory": {"is_linux": true, "mem_total_bytes": 4294967296, "mem_avail_bytes": 2147483648, "mem_cache_bytes": 1073741824, "swap_total_bytes": 2147483648, "swappiness": 30, "vfs_cache_pressure": 50, "swaps": [...], "has_fikpanel_swap": true, "root_free_bytes": 21474836480}}` |
| Notes             | Membaca pecahan RAM (`/proc/meminfo`), daftar perangkat swap aktif (`/proc/swaps`), nilai live `vm.swappiness`/`vm.vfs_cache_pressure`, dan kapasitas kosong partisi root.                                                                                                                                |

| Field             | Detail                                                                                                                                                                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/memory/swap`                                                                                                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                                                                               |
| Request Body      | `size_mb` (int, wajib, rentang `512` sampai `16384`)                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "message": "Swapfile 2048 MB berhasil diaktifkan dan disimpan ke /etc/fstab"}`; HTTP 400 bila ruang root tidak cukup                                                                                             |
| Notes             | Memvalidasi sisa ruang kosong root ≥ 2 GB, mengalokasikan `/swapfile.fikpanel` (`fallocate` dengan fallback `dd`), `chmod 0600`, `mkswap`, `swapon`, mencatat entri idempoten di `/etc/fstab`, dan mencatat audit `system.swap_create`. |

| Field             | Detail                                                                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/system/memory/swap`                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "message": "Swapfile FikPanel berhasil dinonaktifkan dan dihapus"}`; HTTP 400 bila gagal `swapoff` atau berkas tidak ada |
| Notes             | Menjalankan `swapoff`, menghapus `/swapfile.fikpanel`, membersihkan baris terkait di `/etc/fstab`, dan mencatat audit `system.swap_remove`.     |

| Field             | Detail                                                                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/memory/tuning`                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                        |
| Query Params      | Tidak ada                                                                                                                                     |
| Request Body      | `swappiness` (int, wajib `0`–`100`), `vfs_cache_pressure` (int, wajib `10`–`500`)                                                             |
| Response          | HTTP 200 `{"ok": true, "message": "Tuning memori kernel berhasil diterapkan secara persisten"}`                                               |
| Notes             | Menerapkan `sysctl -w` secara live dan menyimpan persisten ke `/etc/sysctl.d/99-fikpanel-memory.conf`. Mencatat audit `system.memory_tuning`. |

| Field             | Detail                                                                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/memory/drop-cache`                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                      |
| Headers           | `X-Panel-Request: 1`                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "freed_bytes": 314572800, "avail_after": 2462056448}`                                                                      |
| Notes             | Menjalankan `sync` lalu menulis `3` ke `/proc/sys/vm/drop_caches`, mengukur selisih RAM tersedia aktual, dan mencatat audit `system.drop_caches`. |

| Field             | Detail                                                                                                                                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/cleaner/scan`                                                                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "scan": {"is_linux": true, "apt_cache_bytes": 104857600, "journal_bytes": 268435456, "system_log_bytes": 52428800, "tmp_bytes": 20971520, "dev_cache_bytes": 83886080, "docker_reclaim_bytes": 0, "total_bytes": 530579456, "categories": [...]}}` |
| Notes             | Memindai 6 kategori sampah nyata: cache APT, Systemd Journald (`journalctl --disk-usage`), arsip log rotasi, berkas `/tmp` & `/var/tmp` yang berumur > 72 jam, cache developer (Composer/NPM/Pip), dan Docker reclaimable (`docker system df`).                           |

| Field             | Detail                                                                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/system/cleaner/clean`                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                                                                           |
| Request Body      | `clean_apt` (bool), `clean_journal` (bool), `clean_logs` (bool), `clean_tmp` (bool), `clean_dev_cache` (bool), `clean_docker` (bool), `drop_caches` (bool)                                                                          |
| Response          | HTTP 200 `{"ok": true, "report": {"before_total": 530579456, "after_total": 120000000, "reclaimed_bytes": 410579456, "ram_freed_bytes": 0, "actions": [...], "errors": []}, "message": "Pembersihan sistem berhasil diselesaikan"}` |
| Notes             | Mengeksekusi pembersihan selektif, menghitung byte disk dan RAM aktual yang direklamasi, serta mencatat audit `system.cleaner_run`.                                                                                                 |

| Field             | Detail                                                                                                                                                                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/updates`                                                                                                                                                                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                   |
| Query Params      | `refresh` (bool `1`/`true`, opsional, menjalankan `apt-get update -qq` terlebih dahulu)                                                                                                                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "updates": {"is_linux": true, "package_manager": "apt", "total_count": 5, "security_count": 2, "needs_reboot": false, "checked_at": 1793160893, "updates": [{"name": "openssl", "current_version": "...", "new_version": "...", "source": "jammy-security", "is_security": true}]}}` |
| Notes             | Mem-parsing daftar paket upgradable APT beserta klasifikasi patch keamanan (`security`) dan indikator `/var/run/reboot-required`.                                                                                                                                                                           |

| Field             | Detail                                                                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/system/updates/apply-security`                                                                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                       |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "message": "Berhasil memperbarui 2 paket keamanan."}`                                                                                                                                       |
| Notes             | Memasang hanya paket bertanda keamanan via `DEBIAN_FRONTEND=noninteractive apt-get install -y --only-upgrade -o Dpkg::Options::=--force-confold` (timeout 180 detik) dan mencatat audit `system.security_updates`. |

| Field             | Detail                                                                                                                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/system/diagnostics`                                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "diagnostics": {"is_linux": true, "oom_count": 1, "error_count": 4, "warn_count": 6, "entries": [{"timestamp": "...", "level": "oom", "source": "kernel", "message": "Out of memory: Killed process ...", "is_oom": true}]}}` |
| Notes             | Menggabungkan pesan galat/peringatan kernel (`dmesg -T --level=emerg,alert,crit,err,warn`) dan galat layanan systemd (`journalctl -p err -n 40`) dengan deteksi serta penyorotan khusus insiden OOM Killer.                                          |

### Software App Store & Toolkit Installer

| Field             | Detail                                                                                                                                     |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/appstore/catalog`                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                               |
| Headers           | Tidak ada                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "apps": [{"id": "redis", "name": "Redis Server", "category": "database", "installed": true, "version": "7.0.15"}]}` |
| Notes             | Mengembalikan katalog aplikasi bawaan OS dan toolkit 1-klik beserta status instalasinya.                                                   |

| Field             | Detail                                                                             |
| ----------------- | ---------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/install/{id}`                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                       |
| Headers           | `X-Panel-Request: 1`                                                               |
| Query Params      | Tidak ada                                                                          |
| Request Body      | Tidak ada                                                                          |
| Response          | HTTP 200 `{"ok": true, "task_id": "app_inst_123"}`                                 |
| Notes             | Memulai instalasi paket aplikasi di latar belakang via sistem antrean task worker. |

| Field             | Detail                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/appstore/tasks/{id}`                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                               |
| Headers           | Tidak ada                                                                                                  |
| Query Params      | Tidak ada                                                                                                  |
| Request Body      | Tidak ada                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "task": {"id": "app_inst_123", "status": "running", "progress": 80, "log": "..."}}` |
| Notes             | Memeriksa kemajuan eksekusi tugas instalasi aplikasi.                                                      |

### Persistent System Monitor History, Analytics, Export & Alert Engine

| Field             | Detail                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/monitor/config`                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                            |
| Headers           | Tidak ada                                                                               |
| Query Params      | Tidak ada                                                                               |
| Request Body      | Tidak ada                                                                               |
| Response          | HTTP 200 `{"ok": true, "config": {"enabled": true, "save_days": 30}}`                   |
| Notes             | Mengambil status aktif perekaman 60 detik dan lama retensi penyimpanan metrik historis. |

| Field             | Detail                                                                                                                         |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/monitor/config`                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                         |
| Query Params      | Tidak ada                                                                                                                      |
| Request Body      | `enabled` (bool, wajib), `save_days` (int, 1–365)                                                                              |
| Response          | HTTP 200 `{"ok": true, "config": {"enabled": true, "save_days": 30}, "message": "..."}`                                        |
| Notes             | Mengaktifkan/menonaktifkan perekam metrik background serta mengubah masa retensi hari. Mencatat audit `monitor.config_update`. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/monitor/history`                                                                                                                                                                                                                                                                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                  |
| Query Params      | `start` (int64 Unix detik), `end` (int64 Unix detik), `max_points` (int, default `360`, rentang `30`–`1500`)                                                                                                                                                                                                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "history": [{"timestamp": 1740000000, "cpu": 12.4, "cpu_iowait": 1.2, "cpu_steal": 0, "ram_used": ..., "disk_read": 4096, "disk_write": 2048, "net_in": 10240, "net_out": 20480, "load_1m": 0.45}], "summary": {"raw_count": 1440, "returned_count": 360, "cpu_avg": 14.2, "cpu_max": 82.1, "cpu_p95": 45.0, "ram_avg_pct": 52.1, "net_in_total_bytes": ...}, "thresholds": {...}}` |
| Notes             | Melakukan _peak-preserving downsampling_ agar kueri hingga 30 hari tetap ringan dan cepat, disertai analitik ringkasan periode (Avg/Peak/P95/Total Transfer) dan ambang alert aktif.                                                                                                                                                                                                                       |

| Field             | Detail                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/monitor/history/export`                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                       |
| Headers           | Tidak ada                                                                                                                                                          |
| Query Params      | `start` (int64 Unix detik), `end` (int64 Unix detik)                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                                          |
| Response          | HTTP 200 `text/csv; charset=utf-8` (attachment `fikpanel-monitor-YYYYMMDD-HHMM.csv`)                                                                               |
| Notes             | Mengekspor seluruh sampel metrik mentah pada rentang waktu terpilih mencakup CPU/IOWait/Steal, RAM, Load 1/5/15m, Disk Space, Disk Read/Write, dan Network In/Out. |

| Field             | Detail                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/monitor/history`                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                  |
| Headers           | `X-Panel-Request: 1`                                                                          |
| Query Params      | Tidak ada                                                                                     |
| Request Body      | Tidak ada                                                                                     |
| Response          | HTTP 200 `{"ok": true, "message": "Seluruh rekaman histori monitoring berhasil dikosongkan"}` |
| Notes             | Mengosongkan tabel `monitor_snapshots` dan mencatat audit `monitor.history_clear`.            |

| Field             | Detail                                                                                                                                                                                                                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/monitor/alerts`                                                                                                                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                    |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                       |
| Query Params      | `limit` (int, default `80`, maks `200`), `source` (`all`/`cpu`/`ram`/`disk`/`uptime`/`ssl`), `unacked` (`1`/`true`, opsional)                                                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "alerts": [{"id": 1, "source": "cpu", "severity": "critical", "target": "host", "metric_value": 94.2, "threshold": 85, "message": "...", "notified": true, "acknowledged": false, "created_at": 179...}], "unacked_count": 2, "webhooks_count": 1, "thresholds": {...}}` |
| Notes             | Menyajikan log alert ambang resource dan insiden Uptime/SSL terpadu beserta jumlah alert belum dibaca, jumlah webhook aktif, dan nilai ambang saat ini.                                                                                                                                         |

| Field             | Detail                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/monitor/alerts/thresholds`                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                       |
| Request Body      | `alert_cpu_pct` (50–99), `alert_ram_pct` (50–99), `alert_disk_pct` (50–99), `alert_ssl_days` (1–90), `alert_cooldown_min` (1–1440)                              |
| Response          | HTTP 200 `{"ok": true, "message": "...", "thresholds": {...}}`                                                                                                  |
| Notes             | Memperbarui ambang batas evaluasi alert langsung dari `/monitor` (tersinkron 1:1 dengan preferensi `/settings`) dan mencatat audit `monitor.thresholds_update`. |

| Field             | Detail                                              |
| ----------------- | --------------------------------------------------- |
| Method + Endpoint | `POST /api/monitor/alerts/{id}/ack`                 |
| Auth Required     | Yes (Cookie `panel_session`)                        |
| Headers           | `X-Panel-Request: 1`                                |
| Query Params      | Tidak ada                                           |
| Request Body      | Tidak ada                                           |
| Response          | HTTP 200 `{"ok": true}`                             |
| Notes             | Menandai satu peristiwa alert/insiden sudah dibaca. |

| Field             | Detail                                                                    |
| ----------------- | ------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/monitor/alerts/ack-all`                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                              |
| Headers           | `X-Panel-Request: 1`                                                      |
| Query Params      | Tidak ada                                                                 |
| Request Body      | Tidak ada                                                                 |
| Response          | HTTP 200 `{"ok": true, "message": "Seluruh alert ditandai sudah dibaca"}` |
| Notes             | Menandai seluruh alert belum dibaca menjadi acknowledged sekaligus.       |

| Field             | Detail                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/monitor/alerts`                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                   |
| Headers           | `X-Panel-Request: 1`                                                                           |
| Query Params      | Tidak ada                                                                                      |
| Request Body      | Tidak ada                                                                                      |
| Response          | HTTP 200 `{"ok": true, "message": "Riwayat alert & insiden berhasil dikosongkan"}`             |
| Notes             | Menghapus seluruh catatan di tabel `monitor_alerts` dan mencatat audit `monitor.alerts_clear`. |

### Keamanan, Firewall, & SSH Hardening

| Field             | Detail                                                                                                                                                               |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/firewall/status`                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "status": {"active": true, "backend": "ufw", "rules": [{"number": 1, "port": "22", "proto": "tcp", "action": "ALLOW", "from": "Anywhere"}]}}` |
| Notes             | Menampilkan status UFW/iptables dan daftar aturan port aktif.                                                                                                        |

| Field             | Detail                                                 |
| ----------------- | ------------------------------------------------------ |
| Method + Endpoint | `POST /api/firewall/toggle`                            |
| Auth Required     | Yes (Cookie `panel_session`)                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` |
| Query Params      | Tidak ada                                              |
| Request Body      | `enabled` (bool, wajib)                                |
| Response          | HTTP 200 `{"ok": true, "enabled": true}`               |
| Notes             | Menyalakan atau mematikan layanan firewall UFW host.   |

| Field             | Detail                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/firewall/rules`                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                        |
| Query Params      | Tidak ada                                                                                                                     |
| Request Body      | `port` (string, misal `"1405"`), `proto` (string: `"tcp"`, `"udp"`, atau `"any"`), `action` (string: `"allow"` atau `"deny"`) |
| Response          | HTTP 200 `{"ok": true}`                                                                                                       |
| Notes             | Menambahkan aturan penerusan port baru pada firewall.                                                                         |

| Field             | Detail                                                           |
| ----------------- | ---------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/firewall/rules/{number}`                            |
| Auth Required     | Yes (Cookie `panel_session`)                                     |
| Headers           | `X-Panel-Request: 1`                                             |
| Query Params      | Tidak ada                                                        |
| Request Body      | Tidak ada                                                        |
| Response          | HTTP 200 `{"ok": true}`                                          |
| Notes             | Menghapus aturan firewall berdasarkan nomor urut index rule UFW. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/ssh`                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | Tidak ada                                                                                       |
| Query Params      | Tidak ada                                                                                       |
| Request Body      | Tidak ada                                                                                       |
| Response          | HTTP 200 `{"ok": true, "ssh": {"port": 22, "password_auth": true, "permit_root_login": false}}` |
| Notes             | Membaca konfigurasi `/etc/ssh/sshd_config` aktif pada server.                                   |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/ssh`                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                            |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | `port` (int), `password_auth` (bool), `permit_root_login` (bool)                                  |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi SSH berhasil disimpan dan di-reload"}`             |
| Notes             | Memodifikasi parameter port dan autentikasi `sshd_config`, kemudian melakukan reload layanan SSH. |

| Field             | Detail                                                                                                                            |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/fail2ban`                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                      |
| Headers           | Tidak ada                                                                                                                         |
| Query Params      | Tidak ada                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "fail2ban": {"active": true, "jails": ["sshd"], "banned_ips": [{"jail": "sshd", "ip": "192.168.1.100"}]}}` |
| Notes             | Memeriksa status proteksi brute-force Fail2Ban beserta daftar IP yang sedang diblokir.                                            |

| Field             | Detail                                                        |
| ----------------- | ------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/fail2ban/unban`                           |
| Auth Required     | Yes (Cookie `panel_session`)                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`        |
| Query Params      | Tidak ada                                                     |
| Request Body      | `jail` (string, misal `"sshd"`), `ip` (string IP address)     |
| Response          | HTTP 200 `{"ok": true}`                                       |
| Notes             | Membuka blokir (unban) alamat IP tertentu dari jail Fail2Ban. |

| Field             | Detail                                                                                                                          |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/scan`                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                                                            |
| Query Params      | Tidak ada                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "report": {"score": 85, "checks": [{"name": "SSH Root Login", "status": "passed", "risk": "low"}]}}`     |
| Notes             | Menjalankan inspeksi audit keamanan menyeluruh terhadap sistem operasi, port terbuka, hak akses berkas, dan konfigurasi server. |

### Node.js & PM2 Process Manager

| Field             | Detail                                                                                                                                |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/node/status`                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                          |
| Headers           | Tidak ada                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "status": {"node_installed": true, "node_version": "v24.7.0", "pm2_installed": true, "pm2_version": "7.1.1"}}` |
| Notes             | Memeriksa ketersediaan biner runtime Node.js dan daemon PM2 di host.                                                                  |

| Field             | Detail                                                                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/node/processes`                                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                    |
| Headers           | Tidak ada                                                                                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "status": {...}, "processes": [{"id": 0, "name": "my-app", "status": "online", "pid": 1234, "cpu": 0.5, "memory": 45000000, "uptime": 1740000000, "restart_count": 0, "mode": "fork"}]}` |
| Notes             | Mengambil dan menggabungkan daftar proses nyata dari seluruh direktori `/root/.pm2` dan `/home/*/.pm2` menggunakan `sudo -u <username> pm2 jlist` beserta field pemilik `user`.                                 |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/node/processes/start`                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                   |
| Request Body      | `name` (string, wajib), `script` (string, wajib, misal `"server.js"`), `cwd` (string), `instances` (string, default `"1"`), `watch` (bool), `args` (string) |
| Response          | HTTP 200 `{"ok": true, "message": "Aplikasi PM2 berhasil dijalankan"}`                                                                                      |
| Notes             | Menjalankan aplikasi Node.js baru dengan PM2 dan menyimpan konfigurasi ke `pm2 save`.                                                                       |

| Field             | Detail                                                                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/node/processes/{id}/{action}`                                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                       |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "target": "0", "action": "restart"}`                                                                                                                                                        |
| Notes             | Mengontrol siklus hidup proses PM2 (`restart`, `stop`, `start`, `reload`, `delete`) atas nama user pemilik proses (`sudo -u <username> pm2 <action> <id>`). Mendukung parameter query opsional `?user=<username>`. |

| Field             | Detail                                                                                                                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/node/processes/{id}/logs`                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                   |
| Headers           | Tidak ada                                                                                                                                                                                      |
| Query Params      | `lines` (int, default: 60)                                                                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "target": "0", "logs": "..."}`                                                                                                                                          |
| Notes             | Mengambil baris log gabungan stdout dan stderr langsung dari daemon PM2 milik user pemilik proses (`sudo -u <username> pm2 logs <id>`). Mendukung parameter query opsional `?user=<username>`. |

---

### 1.14 Host Infrastructure Auto-Discovery & Reverse Adoption

| Field             | Detail                                                                                              |
| ----------------- | --------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/discovery/config`                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                        |
| Headers           | Tidak ada                                                                                           |
| Query Params      | Tidak ada                                                                                           |
| Request Body      | Tidak ada                                                                                           |
| Response          | HTTP 200 `{"ok": true, "roots": ["/home/fikfikk/projects", "/var/www"]}`                            |
| Notes             | Mengambil daftar direktori kustom yang dikonfigurasi untuk pemindaian file compose dan proyek host. |

| Field             | Detail                                                          |
| ----------------- | --------------------------------------------------------------- |
| Method + Endpoint | `POST /api/discovery/config`                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`          |
| Query Params      | Tidak ada                                                       |
| Request Body      | `roots` (array of string, contoh: `["/home/fikfikk/projects"]`) |
| Response          | HTTP 200 `{"ok": true, "message": "...", "roots": [...]}`       |
| Notes             | Menyimpan direktori pencarian kustom ke tabel `settings`.       |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/discovery/scan`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Request Body      | `custom_roots` (opsional, array of string)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "result": {"nginx_vhosts": [...], "docker_projects": [...], "pm2_apps": [...], "databases": [{"engine": "mysql", "port": 3306, "running": true, "databases": ["kostash", "fikvault"], "adopted": ["kostash"]}], "kubernetes_detected": bool, "kubernetes_type": "k3s"}}`                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| Notes             | Memindai konfigurasi vhost Nginx host (`/etc/nginx/**`), aturan ingress Cloudflare Tunnel (`/etc/cloudflared/`, `~/.cloudflared/`, `/home/*/.cloudflared/`), stack docker compose (kedalaman maks 2 subfolder & melewati folder berat `actions-runner`, `.cache`, `vendor`, `node_modules`, dll.), proses PM2 multi-user (`/root/.pm2` & `/home/*/.pm2`), port listening sistem via `ss -lptn` ter-cache dalam satu putaran, pemindaian basis data aktif host (MariaDB/MySQL, PostgreSQL, Redis, MongoDB) beserta daftar skema database pengguna via `SHOW DATABASES;`, verifikasi Cloudflare Anycast SSL secara paralel, dan status cluster K8s dengan batas waktu 25 detik. Mengembalikan HTTP 200 dengan flag `partial: true` bila terjadi timeout. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/discovery/adopt`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| Request Body      | `sites` (array of object: `primary_domain`, `aliases`, `document_root`, `has_php`, `proxy_pass`, `has_ssl`, `ssl_cert_path`, `ssl_key_path`, `ssl_issuer`, `ssl_not_after`, `kind`, `framework`, `php_version`), `databases` (opsional, array of object: `engine`, `name`)                                                                                                                                                                                                                                                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "adopted_sites": 2, "adopted_databases": 3, "message": "..."}`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Notes             | Mengadopsi vhost host, Cloudflare Tunnel ingress, dan skema basis data yang belum terdaftar ke dalam tabel `sites` dan `databases` SQLite dengan mempertahankan path document root asli atau upstream proxy. Menginspeksi runtime dan framework proyek (Laravel, Nuxt, Hono, Next.js, Go Service, dsb.), mendukung `ssl_mode` bernilai `none`, `letsencrypt`, `custom`, dan `cloudflare`, menyalin sertifikat fisik jika ada, menyaring protokol non-HTTP (seperti `ssh://` atau `tcp://`), serta mendaftarkan skema database host agar langsung dapat dikelola (backup, inspeksi tabel, akses SSO phpMyAdmin) dari menu Database. |

---

### 1.15 Kubernetes & K3s Orchestrator

| Field             | Detail                                                                                                                                                        |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/k8s/status`                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                  |
| Headers           | Tidak ada                                                                                                                                                     |
| Query Params      | Tidak ada                                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "status": {"available": true, "cluster_type": "k3s", "server_version": "v1.28.2", "nodes_count": 1, "pods_count": 5, "nodes": [...]}}` |
| Notes             | Memeriksa ketersediaan koneksi ke cluster K3s, MicroK8s, atau Kubernetes standar.                                                                             |

| Field             | Detail                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/k8s/nodes`                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "nodes": [{"name": "node-1", "status": "Ready", "roles": "control-plane,master", "version": "v1.28.2", "os_image": "Ubuntu 22.04"}]}` |
| Notes             | Menampilkan ringkasan status node worker dan control plane cluster.                                                                                          |

| Field             | Detail                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/k8s/namespaces`                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                   |
| Headers           | Tidak ada                                                                                      |
| Query Params      | Tidak ada                                                                                      |
| Response          | HTTP 200 `{"ok": true, "namespaces": [{"name": "default", "status": "Active", "age": "10d"}]}` |
| Notes             | Menampilkan daftar seluruh namespace isolasi cluster.                                          |

| Field             | Detail                                                                                                                                                                  |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/k8s/pods`                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                            |
| Headers           | Tidak ada                                                                                                                                                               |
| Query Params      | `namespace` (opsional string, kosong = semua namespace)                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "pods": [{"name": "web-pod-xxx", "namespace": "default", "status": "Running", "ready": "1/1", "restarts": 0, "age": "2h", "ip": "10.42.0.12"}]}` |
| Notes             | Mengambil daftar kontainer pod yang berjalan di cluster.                                                                                                                |

| Field             | Detail                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/k8s/deployments`                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                       |
| Headers           | Tidak ada                                                                                                                                                          |
| Query Params      | `namespace` (opsional string)                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "deployments": [{"name": "web-app", "namespace": "default", "ready_replicas": 2, "replicas": 2, "age": "3d", "images": ["nginx:alpine"]}]}` |
| Notes             | Mengambil daftar beban kerja deployment yang dapat di-scale.                                                                                                       |

| Field             | Detail                                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/k8s/services`                                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                 |
| Query Params      | `namespace` (opsional string)                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "services": [{"name": "web-svc", "namespace": "default", "type": "ClusterIP", "cluster_ip": "10.43.0.1", "external_ip": "-", "ports": "80/TCP"}]}` |
| Notes             | Menampilkan abstraksi exposure service jaringan internal dan eksternal.                                                                                                   |

| Field             | Detail                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/k8s/deployments/{name}/scale`                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                        |
| Query Params      | Tidak ada                                                                                     |
| Request Body      | `namespace` (string, default: "default"), `replicas` (int, non-negatif)                       |
| Response          | HTTP 200 `{"ok": true, "message": "Deployment demo-web berhasil di-scale menjadi 3 replika"}` |
| Notes             | Mengubah jumlah replika Pod yang berjalan secara instan via `kubectl scale`.                  |

| Field             | Detail                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/k8s/apply`                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                         |
| Query Params      | Tidak ada                                                                                      |
| Request Body      | `manifest` (string YAML deklaratif, wajib), `namespace` (opsional string)                      |
| Response          | HTTP 200 `{"ok": true, "message": "Manifest berhasil diterapkan ke cluster", "output": "..."}` |
| Notes             | Menerapkan definisi resource YAML langsung ke cluster via `kubectl apply -f -`.                |

| Field             | Detail                                                                                              |
| ----------------- | --------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/k8s/pods/{name}/logs`                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                        |
| Headers           | Tidak ada                                                                                           |
| Query Params      | `namespace` (string, default: "default"), `container` (opsional string), `tail` (int, default: 100) |
| Response          | HTTP 200 `{"ok": true, "logs": "..."}`                                                              |
| Notes             | Membaca riwayat baris log kontainer pod secara real-time via `kubectl logs`.                        |

| Field             | Detail                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/k8s/resources`                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                          |
| Query Params      | Tidak ada                                                                                                       |
| Request Body      | `kind` (string, wajib: `"pod"`, `"deployment"`, atau `"service"`), `name` (string, wajib), `namespace` (string) |
| Response          | HTTP 200 `{"ok": true, "message": "Resource deployment 'web' berhasil dihapus"}`                                |
| Notes             | Menghapus resource dari cluster via `kubectl delete <kind> <name> -n <namespace>`.                              |

| Field             | Detail                                                                                 |
| ----------------- | -------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| Method + Endpoint | `POST /api/k8s/install-k3s`                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                 |
| Query Params      | Tidak ada                                                                              |
| Request Body      | Tidak ada                                                                              |
| Response          | HTTP 200 `{"ok": true, "message": "Instalasi K3s telah dimulai di latar belakang..."}` |
| Notes             | Menjalankan skrip resmi Rancher K3s (`curl -sfL https://get.k3s.io                     | sh -s - --write-kubeconfig-mode 644`) di background. |

### 1.13 Penjadwal Tugas (Cron Manager)

| Field             | Detail                                                                                                                             |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/jobs`                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                       |
| Headers           | Tidak ada                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "jobs": [...], "server_time": {"unix": 1771747800, "iso": "...", "timezone_name": "UTC", "offset_sec": 0}}` |
| Notes             | Mengembalikan daftar tugas cron aktif beserta waktu server dan offset untuk sinkronisasi timezone klien.                           |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs`                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                   |
| Request Body      | `name` (string, wajib), `schedule_type` (string), `spec` (string crontab 5-kolom, wajib), `command` (string, wajib), `timeout_sec` (int), `save_log` (bool) |
| Response          | HTTP 201 `{"ok": true, "job": {...}}`                                                                                                                       |
| Notes             | Menjadwalkan tugas cron baru. Mendukung pola 5-kolom crontab (`m h dom mon dow`).                                                                           |

| Field             | Detail                                                                     |
| ----------------- | -------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/toggle`                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                     |
| Query Params      | Tidak ada                                                                  |
| Request Body      | `enabled` (bool, wajib)                                                    |
| Response          | HTTP 200 `{"ok": true, "id": 1, "enabled": false}`                         |
| Notes             | Mengaktifkan atau menjeda eksekusi cron job tertentu tanpa menghapus data. |

| Field             | Detail                                            |
| ----------------- | ------------------------------------------------- |
| Method + Endpoint | `DELETE /api/cron/jobs/{id}`                      |
| Auth Required     | Yes (Cookie `panel_session`)                      |
| Headers           | `X-Panel-Request: 1`                              |
| Query Params      | Tidak ada                                         |
| Request Body      | Tidak ada                                         |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                  |
| Notes             | Menghapus tugas cron dan riwayat log eksekusinya. |

| Field             | Detail                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/run`                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                               |
| Headers           | `X-Panel-Request: 1`                                                                                       |
| Query Params      | Tidak ada                                                                                                  |
| Request Body      | Tidak ada                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "log": {"status": "success", "exit_code": 0, "duration_ms": 120, "output": "..."}}` |
| Notes             | Memicu eksekusi tugas cron secara instan di luar siklus jadwal dan mencatat hasil eksekusi.                |

| Field             | Detail                                                                      |
| ----------------- | --------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/jobs/{id}/logs`                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                |
| Headers           | Tidak ada                                                                   |
| Query Params      | Tidak ada                                                                   |
| Request Body      | Tidak ada                                                                   |
| Response          | HTTP 200 `{"ok": true, "logs": [...]}`                                      |
| Notes             | Mengembalikan hingga 30 riwayat eksekusi terakhir dari tugas cron tertentu. |

### 1.14 PHP Multi-Version & FPM Tuning

| Field             | Detail                                                                                                                                                                                                                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/php/versions`                                                                                                                                                                                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "versions": [{"version": "8.5", "installed": true, "running": true, "fpm_socket": "/run/php/php8.5-fpm.sock", "settings": {...}, "sites": [{"id": 2, "domain": "yuha.fikfikk.my.id", "user": "fikpanel", "root_path": "/home/fikpanel/web/yuha.fikfikk.my.id/public", "enabled": true}], "sites_count": 1}]}` |
| Notes             | Memindai versi PHP dinamis di host OS (8.5, 8.4, 8.3, dst.) beserta status FPM socket, konfigurasi php.ini, dan pemetaan daftar situs virtual host yang terhubung (`sites`).                                                                                                                                                         |

| Field             | Detail                                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/php/versions/{version}/detail`                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                          |
| Headers           | Tidak ada                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "detail": {"version": "8.5", "installed": true, "running": true, "settings": {...}, "fpm_settings": {...}, "sites": [...], "sites_count": 1}}` |
| Notes             | Mengembalikan detail komprehensif versi PHP untuk modal manajemen (service status, php.ini, fpm pool, ekstensi, dan daftar situs terhubung).                          |

| Field             | Detail                                                                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/sites/{site_id}/switch`                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                         |
| Query Params      | Tidak ada                                                                                                                                                      |
| Request Body      | `php_version` (string, wajib: misalnya `"8.5"`, `"8.3"`)                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "message": "Versi PHP untuk yuha.fikfikk.my.id berhasil dialihkan ke PHP 8.5"}`                                                         |
| Notes             | Mengalihkan runtime PHP suatu situs virtual host ke versi PHP target, memperbarui record database, dan merender ulang blok Nginx fastcgi vhost tanpa downtime. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/settings`                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                          |
| Query Params      | Tidak ada                                                                                       |
| Request Body      | `key` (string, wajib: `memory_limit`, `upload_max_filesize`, dll), `value` (string, wajib)      |
| Response          | HTTP 200 `{"ok": true, "version": "8.5", "key": "memory_limit", "value": "512M"}`               |
| Notes             | Memperbarui parameter direktif pada berkas `php.ini` FPM dan me-reload layanan secara otomatis. |

| Field             | Detail                                                               |
| ----------------- | -------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/restart`                           |
| Auth Required     | Yes (Cookie `panel_session`)                                         |
| Headers           | `X-Panel-Request: 1`                                                 |
| Query Params      | Tidak ada                                                            |
| Request Body      | Tidak ada                                                            |
| Response          | HTTP 200 `{"ok": true, "message": "PHP 8.5 FPM berhasil direstart"}` |
| Notes             | Me-restart daemon FPM versi spesifik via systemctl (`php8.5-fpm`).   |

### 1.15 App Store & Repositori Global Linux

| Field             | Detail                                                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/appstore/catalog`                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                             |
| Headers           | Tidak ada                                                                                                                |
| Query Params      | Tidak ada                                                                                                                |
| Request Body      | Tidak ada                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "apps": [...]}`                                                                                   |
| Notes             | Mengembalikan katalog paket unggulan web stack (Nginx, PHP, MariaDB, Redis, Node, dll.) dengan status deteksi real-time. |

| Field             | Detail                                                                                                           |
| ----------------- | ---------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/appstore/search`                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                     |
| Headers           | Tidak ada                                                                                                        |
| Query Params      | `q` (string, wajib: kata kunci pencarian paket Linux)                                                            |
| Request Body      | Tidak ada                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "packages": [{"name": "htop", "description": "...", "installed": true}]}`                 |
| Notes             | Mencari paket di seluruh repositori resmi OS (APT) via `apt-cache search` dan memeriksa status via `dpkg-query`. |

| Field             | Detail                                                                                                                  |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/install/{id}`                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                            |
| Headers           | `X-Panel-Request: 1`                                                                                                    |
| Query Params      | Tidak ada                                                                                                               |
| Request Body      | Tidak ada                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "message": "Instalasi telah dimulai di background"}`                                             |
| Notes             | Menjalankan instalasi paket software di latar belakang via APT. Mendukung prefix `pkg:<nama_paket>` untuk paket global. |

| Field             | Detail                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/uninstall/{id}`                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                |
| Headers           | `X-Panel-Request: 1`                                                                                        |
| Query Params      | Tidak ada                                                                                                   |
| Request Body      | Tidak ada                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "message": "Pencopotan paket telah dimulai di background"}`                          |
| Notes             | Menghapus paket dari sistem via `apt-get remove -y` di latar belakang. Mendukung prefix `pkg:<nama_paket>`. |

| Field             | Detail                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/appstore/tasks/{id}`                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                              |
| Headers           | Tidak ada                                                                                                 |
| Query Params      | Tidak ada                                                                                                 |
| Request Body      | Tidak ada                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "task": {"app_id": "...", "status": "running/success/failed", "logs": "..."}}`     |
| Notes             | Membaca output baris terminal instalasi/pencopotan paket software yang sedang berjalan di latar belakang. |

| Field             | Detail                                                                                                                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/overview`                                                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                    |
| Headers           | Tidak ada                                                                                                                                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "overview": {"is_linux": true, "hostname": "...", "enabled_count": 5, "total_count": 6, "client_ip": "...", "is_client_whitelisted": true, "last_ssh_login": {...}, "last_panel_login": {...}, "latest_scan": {...}, "pillars": [...]}}` |
| Notes             | Mengembalikan agregasi status aktual 6 pilar proteksi (Firewall UFW, SSH Guard, Nginx WAF real, Brute Force Guard, Fail2Ban IPS, FIM), login SSH/Panel terakhir aktual, dan laporan audit terbaru dari SQLite.                                                  |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/firewall/extended`                                                                                                                                                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "status": {"is_linux": true, "installed": true, "enabled": true, "hostname": "...", "default_incoming": "deny", "default_outgoing": "allow", "block_icmp": false, "ssh_port": 22, "panel_port": 1405, "inbound_count": 4, "outbound_count": 0, "listening_count": 6, "rules": [...], "listening_ports": [...], "site_logs_path": "/var/log/nginx", "site_logs_size": "120.40 KB"}}` |
| Notes             | Menyajikan daftar aturan UFW aktual (IPv4/IPv6, Inbound/Outbound, komentar, status port listening & proses), kebijakan default, daftar soket `ss -tulnp`, dan ukuran log web.                                                                                                                                                                                                                              |

| Field             | Detail                                                                                 |
| ----------------- | -------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/firewall/default-policy`                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                 |
| Query Params      | Tidak ada                                                                              |
| Request Body      | `incoming` (`allow` \| `deny` \| `reject`), `outgoing` (`allow` \| `deny` \| `reject`) |
| Response          | HTTP 200 `{"ok": true, "incoming": "deny", "outgoing": "allow"}`                       |
| Notes             | Mengatur kebijakan bawaan paket masuk dan keluar UFW (`ufw default`).                  |

| Field             | Detail                                                                                                                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/firewall/rules/extended`                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                 |
| Request Body      | `port` (string, tunggal/rentang), `protocol` (`tcp` \| `udp` \| `any`), `action` (`allow` \| `deny` \| `reject` \| `limit`), `direction` (`in` \| `out`), `source_ip` (IP/CIDR), `remarks` (komentar UFW) |
| Response          | HTTP 200 `{"ok": true, "message": "Aturan firewall berhasil ditambahkan"}`                                                                                                                                |
| Notes             | Menambahkan aturan UFW tervalidasi tanpa shell interpolation, mendukung CIDR sumber/tujuan dan komentar asli UFW.                                                                                         |

| Field             | Detail                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/firewall/rules/batch-delete`                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                         |
| Query Params      | Tidak ada                                                                                                      |
| Request Body      | `numbers` (array of int, wajib), `force` (bool, opsional untuk melewati proteksi lockout port SSH/Panel)       |
| Response          | HTTP 200 `{"ok": true, "deleted": 2}` atau HTTP 409 jika terkena proteksi lockout                              |
| Notes             | Menghapus beberapa aturan UFW berurutan dari nomor terbesar ke terkecil agar indeks aturan UFW tidak bergeser. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/firewall/rules/{number}`                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                            |
| Query Params      | `force` (`true` \| `1`, opsional untuk melewati proteksi lockout)                               |
| Request Body      | Tidak ada                                                                                       |
| Response          | HTTP 200 `{"ok": true}` atau HTTP 409 bila aturan adalah satu-satunya izin port SSH/panel aktif |
| Notes             | Menghapus satu aturan UFW berdasarkan nomornya dengan proteksi anti-lockout.                    |

| Field             | Detail                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/firewall/icmp`                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                            |
| Query Params      | Tidak ada                                                                                                         |
| Request Body      | `block` (boolean, wajib: true untuk memblokir ping ICMP)                                                          |
| Response          | HTTP 200 `{"ok": true, "blocked": true}`                                                                          |
| Notes             | Mengatur `net.ipv4.icmp_echo_ignore_all` secara live dan persisten ke `/etc/sysctl.d/99-fikpanel-hardening.conf`. |

| Field             | Detail                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/firewall/logs/clear`                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                            |
| Headers           | `X-Panel-Request: 1`                                                                                    |
| Query Params      | Tidak ada                                                                                               |
| Request Body      | Tidak ada                                                                                               |
| Response          | HTTP 200 `{"ok": true, "message": "Berkas log web berhasil dikosongkan"}`                               |
| Notes             | Mengosongkan berkas `.log` webserver menggunakan `os.Truncate(..., 0)` tanpa memutus handle file Nginx. |

| Field             | Detail                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/ssh/stats`                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                        |
| Headers           | Tidak ada                                                                                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                                           |
| Request Body      | Tidak ada                                                                                                                                                                           |
| Response          | HTTP 200 `{"ok": true, "stats": {"config": {...}, "log_source": "journalctl (ssh/sshd)", "successful_logins": 12, "failed_logins": 3, "daily_stats": [...], "recent_logs": [...]}}` |
| Notes             | Mem-parsing konfigurasi OpenSSH efektif (`sshd -T` + deteksi override `cloud-init`) dan statistik autentikasi 7 hari aktual dari `journalctl`/`auth.log`/`secure`.                  |

| Field             | Detail                                                                                                                                                                                 |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/ssh`                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                              |
| Request Body      | `port` (int), `password_auth` (bool), `pubkey_auth` (bool), `permit_root_login` (`yes` \| `prohibit-password` \| `no`), `max_auth_tries` (int 1-20), `force` (bool opsional)           |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi SSH berhasil divalidasi (sshd -t), disimpan, dan dimuat ulang"}`                                                                        |
| Notes             | Menulis ke `/etc/ssh/sshd_config.d/01-fikpanel.conf`, memvalidasi via `sshd -t` (auto-rollback bila gagal), mencegah lockout tanpa SSH key, dan otomatis mengizinkan port baru di UFW. |

| Field             | Detail                                                                   |
| ----------------- | ------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/security/ssh/restart`                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                             |
| Headers           | `X-Panel-Request: 1`                                                     |
| Query Params      | Tidak ada                                                                |
| Request Body      | Tidak ada                                                                |
| Response          | HTTP 200 `{"ok": true, "message": "Layanan SSH berhasil dimulai ulang"}` |
| Notes             | Memulai ulang daemon SSH (`systemctl restart ssh/sshd`).                 |

| Field             | Detail                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/ssh/keys` / `POST /api/security/ssh/keys` / `DELETE /api/security/ssh/keys/{id}`                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk mutasi)                                                         |
| Query Params      | Tidak ada                                                                                                                     |
| Request Body      | POST: `public_key` (string, satu baris kunci publik SSH valid)                                                                |
| Response          | HTTP 200 `{"ok": true, "keys": [...]}` / `{"ok": true, "key": {...}}`                                                         |
| Notes             | Mengelola daftar SSH Public Key pada `~/.ssh/authorized_keys` (izin 0600) dengan validasi kriptografis & fingerprint SHA-256. |

| Field             | Detail                                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/ssh/accounts`                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                          |
| Headers           | Tidak ada                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "accounts": [{"username": "root", "uid": 0, "gid": 0, "shell": "/bin/bash", "locked": false, "lock_reason": "active", "is_protected": true}]}` |
| Notes             | Membaca akun sistem dari `/etc/passwd` sekaligus memverifikasi status kunci sebenarnya dari `/etc/shadow` dan `passwd -S`.                                            |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/ssh/accounts/{user}/toggle`                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                            |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | `lock` (boolean, wajib: true untuk mengunci akun)                                                 |
| Response          | HTTP 200 `{"ok": true}`                                                                           |
| Notes             | Mengunci atau membuka kunci password akun Linux via `passwd -l/-u`; menolak mengunci akun `root`. |

| Field             | Detail                                                                                                                                                                                                                                                        |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/scan` & `GET /api/security/scan/latest`                                                                                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                  |
| Headers           | `X-Panel-Request: 1` (untuk POST)                                                                                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "report": {"score": 85, "rating": "Aman", "scanned_at": ..., "risk_count": 0, "malware_count": 0, "vuln_count": 1, "baseline_pass": 11, "baseline_total": 12, "findings": [...]}}`                                                     |
| Notes             | Menjalankan audit 12-poin (UFW, eksposur DB, SSH, Fail2Ban, TLS panel, 2FA/Passkey, Brute Force, kernel sysctl, FIM, izin `/etc/shadow`, pemindaian webshell/`.env`/`.git` webroot situs DB, SSL expired) dan menyimpannya ke SQLite `security_scan_reports`. |

| Field             | Detail                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/fix`                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                     |
| Query Params      | Tidak ada                                                                                                                                                  |
| Request Body      | `action_key` (allowlist aman: `enable_ufw`, `set_ufw_default_deny`, `start_fail2ban`, `enable_bruteforce`, `apply_kernel_baseline`, `create_fim_baseline`) |
| Response          | HTTP 200 `{"ok": true, "message": "...", "report": {...}}`                                                                                                 |
| Notes             | Menerapkan perbaikan otomatis yang aman tanpa risiko lockout SSH, lalu menjalankan ulang pemindaian keamanan secara otomatis.                              |

| Field             | Detail                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/security/bruteforce`                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "client_ip": "...", "is_client_whitelisted": true, "config": {...}, "whitelist": [...], "blacklist": [...], "history": [...]}`        |
| Notes             | Membaca konfigurasi brute force, whitelist, blacklist aktif, dan riwayat percobaan login aktual dari SQLite (`security_ip_lists` & `security_login_events`). |

| Field             | Detail                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/security/bruteforce/config`                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                                                        |
| Request Body      | `enabled`, `username_protection`, `username_max_retries`, `ip_protection`, `ip_max_retries`, `ip_ban_duration_minutes`, `retention_minutes`, `notify_on_login`, `notify_on_ban`, `auto_sync_ufw` |
| Response          | HTTP 200 `{"ok": true, "config": {...}, "message": "Konfigurasi proteksi brute force berhasil disimpan"}`                                                                                        |
| Notes             | Menyimpan konfigurasi proteksi brute force secara persisten ke SQLite `settings` dan langsung ditegakkan oleh `handleLogin` serta middleware HTTP.                                               |

| Field             | Detail                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/bruteforce/whitelist` & `POST /api/security/bruteforce/whitelist/remove`              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                    |
| Query Params      | Tidak ada                                                                                                 |
| Request Body      | Tambah: `ip` (IP/CIDR), `remarks`; Hapus: `id` (int64) atau `ip` (string)                                 |
| Response          | HTTP 200 `{"ok": true}`                                                                                   |
| Notes             | Mengelola daftar putih IP/CIDR persisten (endpoint `/remove` berbasis JSON aman untuk subnet CIDR `/24`). |

| Field             | Detail                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/bruteforce/blacklist` & `POST /api/security/bruteforce/blacklist/remove`                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                              |
| Query Params      | Tidak ada                                                                                                                           |
| Request Body      | Tambah: `ip` (IP/CIDR), `reason`, `duration_minutes` (0 = permanen), `sync_ufw` (bool); Hapus: `id` (int64) atau `ip` (string)      |
| Response          | HTTP 200 `{"ok": true}`                                                                                                             |
| Notes             | Memblokir/membuka blokir IP secara persisten dengan proteksi anti self-lockout dan opsi sinkronisasi ke aturan `ufw insert 1 deny`. |

| Field             | Detail                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/hardening` & `POST /api/security/hardening/sysctl`                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk POST)                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                           |
| Request Body      | POST: `key` (salah satu dari 6 parameter sysctl terkelola), `enabled` (bool)                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "hardening": {"is_linux": true, "compiler_blocked": false, "compilers_found": [...], "sysctl_params": [...], "fim_enabled": true, "fim_baseline_count": 8}}` |
| Notes             | Membaca nilai kernel live dari `/proc/sys` dan menerapkan perubahan `sysctl -w` secara persisten ke `/etc/sysctl.d/99-fikpanel-hardening.conf`.                                     |

| Field             | Detail                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/security/hardening/compiler`                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                         |
| Query Params      | Tidak ada                                                                                      |
| Request Body      | `block` (boolean, wajib: true untuk membatasi ke root saja)                                    |
| Response          | HTTP 200 `{"ok": true, "blocked": true}`                                                       |
| Notes             | Mengubah izin biner compiler (`/usr/bin/gcc`, `g++`, `make`, `as`) menjadi `0700` atau `0755`. |

| Field             | Detail                                                                                                                                             |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/hardening/fim` / `POST /api/security/hardening/fim/baseline` / `DELETE /api/security/hardening/fim`                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                       |
| Headers           | `X-Panel-Request: 1` (untuk POST/DELETE)                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "fim": {"enabled": true, "total_files": 8, "ok_count": 8, "modified_count": 0, "missing_count": 0, "items": [...]}}`        |
| Notes             | Mengelola File Integrity Monitor berbasis SHA-256: membuat snapshot baseline, memverifikasi drift/perubahan berkas kritis, atau menonaktifkan FIM. |

| Field             | Detail                                                                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/security/fail2ban` / `POST /api/security/fail2ban/service` / `POST /api/security/fail2ban/ban` / `POST /api/security/fail2ban/unban` |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk POST)                                                                            |
| Query Params      | Tidak ada                                                                                                                                      |
| Request Body      | Service: `action` (`start` \| `stop` \| `restart`); Ban/Unban: `jail`, `ip`                                                                    |
| Response          | HTTP 200 `{"ok": true, ...}`                                                                                                                   |
| Notes             | Membaca status jail Fail2Ban aktual, mengontrol layanan systemd `fail2ban`, serta memblokir/membuka blokir IP secara manual per jail.          |

---

### 1.14 Berkas Log Tugas Cron (Dynamic File Log)

| Field             | Detail                                                                                                                                |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/jobs/{id}/file-log`                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                          |
| Headers           | Tidak ada                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "content": "...", "path": "/var/cronlog/myjob.log", "exists": true, "size_bytes": 1024}`                       |
| Notes             | Membaca isi berkas log langsung dari disk server (maksimal 256 KB terakhir). Mengembalikan exists: false jika berkas belum terbentuk. |

| Field             | Detail                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/file-log/clear`                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                  |
| Headers           | `X-Panel-Request: 1`                                                                          |
| Query Params      | Tidak ada                                                                                     |
| Request Body      | Tidak ada                                                                                     |
| Response          | HTTP 200 `{"ok": true, "path": "/var/cronlog/myjob.log"}`                                     |
| Notes             | Mengosongkan berkas log yang tersimpan di disk server tanpa menghapus path konfigurasi tugas. |

---

### 1.15 WAF (Web Application Firewall) & Peta Serangan

| Field             | Detail                                                                                                                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/waf/overview`                                                                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                       |
| Headers           | Tidak ada                                                                                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "overview": {"today_requests": 765, "malicious_requests": 23, "realtime_qps": 0.2, "origin_latency_ms": 14, "recent_events": [...], "top_attack_ips": [...], "attacked_domains": [...], "traffic_ranking": [...], "visited_pages": [...]}}` |
| Notes             | Menyediakan statistik agregasi proteksi WAF, QPS real-time, top IP penyerang, dan telemetri koordinat untuk visualisasi peta dunia.                                                                                                                                |

| Field             | Detail                                                                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/sites`                                                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "sites": [{"domain": "example.com", "total_interceptions": 1047, "fake_spider": false, "using_cdn": false, "smart_cc": 0, "crawl_protection": false, "waiting_room": false, "cc_defense": 210, "status": "active"}]}` |
| Notes             | Mengembalikan daftar domain yang dilindungi WAF beserta konfigurasi filter dan counter intersepsi.                                                                                                                                           |

| Field             | Detail                                                                                                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/waf/sites/{domain}`                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                             |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                                |
| Request Body      | `fake_spider` (bool), `using_cdn` (bool), `smart_cc` (int), `crawl_protection` (bool), `waiting_room` (bool), `cc_defense` (int), `status` (string: "active"/"disabled") |
| Response          | HTTP 200 `{"ok": true, "site": {...}}`                                                                                                                                   |
| Notes             | Memperbarui parameter proteksi dan mode pertahanan WAF untuk domain tertentu.                                                                                            |

| Field             | Detail                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/rules`                                                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                        |
| Headers           | Tidak ada                                                                                                                                                                           |
| Query Params      | `type` (string, opsional: "ip_whitelist", "ip_blacklist", "ua_whitelist", "ua_blacklist", "url_whitelist", "url_blacklist")                                                         |
| Request Body      | Tidak ada                                                                                                                                                                           |
| Response          | HTTP 200 `{"ok": true, "rules": [{"id": 1, "rule_type": "ip_blacklist", "target_value": "192.168.1.100", "ip_type": "IPv4", "remarks": "Malicious scanner", "created_at": "..."}]}` |
| Notes             | Menyajikan aturan filter daftar hitam dan putih IP, User-Agent, dan URL.                                                                                                            |

| Field             | Detail                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/waf/rules`                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                       |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                             |
| Query Params      | Tidak ada                                                                                                          |
| Request Body      | `rule_type` (string, wajib), `target_value` (string, wajib), `ip_type` (string: "IPv4"/"IPv6"), `remarks` (string) |
| Response          | HTTP 200 `{"ok": true, "rule": {...}}`                                                                             |
| Notes             | Menambahkan aturan filter baru ke basis data WAF.                                                                  |

| Field             | Detail                                      |
| ----------------- | ------------------------------------------- |
| Method + Endpoint | `DELETE /api/waf/rules/{id}`                |
| Auth Required     | Yes (Cookie `panel_session`)                |
| Headers           | `X-Panel-Request: 1`                        |
| Query Params      | Tidak ada                                   |
| Request Body      | Tidak ada                                   |
| Response          | HTTP 200 `{"ok": true}`                     |
| Notes             | Menghapus aturan filter WAF berdasarkan ID. |

| Field             | Detail                                                                                                                                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/events`                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                                    |
| Query Params      | `limit` (int, opsional, default: 50)                                                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "events": [{"id": 1, "source_ip": "...", "country": "US", "city": "Ashburn", "attack_type": "SQL Injection", "action": "block", "target_domain": "...", "request_url": "...", "created_at": "..."}]}` |
| Notes             | Mengembalikan log insiden penyerangan real-time beserta data atribusi negara untuk visualisasi feed radar insiden.                                                                                                           |

---

### 1.16 Cloudflare Hub & Integrasi Edge DNS

| Field             | Detail                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cloudflare/config`                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                              |
| Headers           | Tidak ada                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "config": {"connected": true, "account_email": "user@example.com", "server_ip": "103.189.23.45"}}` |
| Notes             | Memeriksa status konektivitas token Cloudflare dan IP publik host server saat ini. API token disensor.                    |

| Field             | Detail                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/cloudflare/connect`                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                               |
| Query Params      | Tidak ada                                                                                                                            |
| Request Body      | `api_token` (string, wajib)                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "message": "Berhasil terhubung ke Cloudflare"}`                                                               |
| Notes             | Memvalidasi API token ke `api.cloudflare.com/client/v4/user/tokens/verify`, mendeteksi identitas akun, dan menyimpannya ke database. |

| Field             | Detail                                                              |
| ----------------- | ------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cloudflare/disconnect`                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                        |
| Headers           | `X-Panel-Request: 1`                                                |
| Query Params      | Tidak ada                                                           |
| Request Body      | Tidak ada                                                           |
| Response          | HTTP 200 `{"ok": true, "message": "Koneksi Cloudflare diputuskan"}` |
| Notes             | Menghapus token konfigurasi Cloudflare dari database.               |

| Field             | Detail                                                                                                                                                                                                        |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cloudflare/zones`                                                                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                  |
| Headers           | Tidak ada                                                                                                                                                                                                     |
| Query Params      | Tidak ada                                                                                                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "zones": [{"id": "...", "name": "example.com", "status": "active", "points_to_this_server": true, "proxied": true, "ssl_mode": "full", "development_mode": 0, "dns_records": [...]}]}` |
| Notes             | Mengambil seluruh zona dan rekaman DNS dari Cloudflare, otomatis membandingkan target IP DNS dengan IP server lokal dan menandai status `points_to_this_server`.                                              |

| Field             | Detail                                                                                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cloudflare/zones/{id}/dns`                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                        |
| Headers           | Tidak ada                                                                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                           |
| Request Body      | Tidak ada                                                                                                                                                           |
| Response          | HTTP 200 `{"ok": true, "records": [{"id": "...", "name": "example.com", "type": "A", "content": "103.189.23.45", "proxied": true, "points_to_this_server": true}]}` |
| Notes             | Mengembalikan daftar rekaman DNS lengkap untuk zona tertentu.                                                                                                       |

| Field             | Detail                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/cloudflare/zones/{id}/point-here`                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                           |
| Query Params      | Tidak ada                                                                                        |
| Request Body      | `proxied` (bool, opsional: status Cloudflare Orange Cloud proxy)                                 |
| Response          | HTTP 200 `{"ok": true, "message": "DNS domain dan www diarahkan ke server ini (103.189.23.45)"}` |
| Notes             | Otomatis memperbarui atau membuat rekaman A `@` dan `www` agar mengarah ke IP publik server ini. |

| Field             | Detail                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cloudflare/zones/{id}/purge-cache`                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                         |
| Headers           | `X-Panel-Request: 1`                                                                                 |
| Query Params      | Tidak ada                                                                                            |
| Request Body      | Tidak ada                                                                                            |
| Response          | HTTP 200 `{"ok": true, "message": "Seluruh cache Cloudflare untuk domain ini berhasil dibersihkan"}` |
| Notes             | Mengirim perintah `purge_everything: true` ke Cloudflare Edge Cache.                                 |

| Field             | Detail                                                                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cloudflare/zones/{id}/dev-mode`                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                        |
| Query Params      | Tidak ada                                                                                                                                     |
| Request Body      | `enable` (bool, wajib)                                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "message": "Development mode berhasil diatur", "development_mode": 10800}`                                             |
| Notes             | Mengaktifkan atau menonaktifkan mode pengembang (Development Mode) Cloudflare selama 3 jam untuk bypass cache sementara saat debugging situs. |

---

### 1.25 Konsol Terminal, Remote Server SSH & Pintasan Perintah

| Field             | Detail                                                                                                                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/terminal/exec`                                                                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                 |
| Request Body      | `command` (string, wajib), `cwd` (string, opsional, default `~`), `server_id` (int64, opsional: `0`/kosong = server lokal)                                                                                |
| Response          | HTTP 200 `{"ok": true, "command": "uptime", "output": "...", "cwd": "~", "server_id": 0, "server_name": "Local server", "prompt_user": "root", "prompt_host": "fikpanel"}`                                |
| Notes             | Menjalankan perintah pada server lokal (default `$HOME` / `~`, timeout 10 menit) atau pada server SSH remote melalui `SSHPool` + verifikasi TOFU. Path di dalam `$HOME` otomatis diringkas ke notasi `~`. |

| Field             | Detail                                                                                                                                                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/terminal/exec/stream`                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                             |
| Headers           | `Content-Type: application/json`, `Accept: text/event-stream`, `X-Panel-Request: 1`                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                                                |
| Request Body      | `command` (string, wajib), `cwd` (string, opsional, default `~`), `server_id` (int64, opsional)                                                                                                                          |
| Response          | HTTP 200 SSE stream: `event: chunk` (`{"stream": "stdout"                                                                                                                                                                | "stderr", "text": "..."}`), `event: done` (`{"ok", "exit_code", "cwd", "duration_ms", "prompt_user", "prompt_host", "aborted"}`), `event: error` |
| Notes             | Mengalirkan output perintah secara real-time hingga 512KB tanpa terkena WriteTimeout HTTP. Memutus koneksi (AbortSignal / `Ctrl+C`) langsung menghentikan process group lokal atau mengirim `SIGINT` ke sesi remote SSH. |

| Field             | Detail                                                                                                                                                                                                                           |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/terminal/servers`                                                                                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                     |
| Headers           | Tidak ada                                                                                                                                                                                                                        |
| Query Params      | Tidak ada                                                                                                                                                                                                                        |
| Request Body      | Tidak ada                                                                                                                                                                                                                        |
| Response          | HTTP 200 `[{"id": 1, "name": "AWS Node", "host": "10.0.0.1", "port": 22, "username": "ubuntu", "auth_type": "password", "has_password": true, "has_key": false, "host_key_fingerprint": "SHA256:...", "remarks": "Production"}]` |
| Notes             | Mengambil daftar seluruh remote server beserta status sidik jari host key TOFU; kredensial sensitif disensor (`has_password`, `has_key`).                                                                                        |

| Field             | Detail                                                                                                                                                                                              |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/terminal/servers`                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                                           |
| Request Body      | `name` (string), `host` (string, wajib), `port` (int), `username` (string), `auth_type` (`password`\|`key`), `password` (string), `private_key` (string), `passphrase` (string), `remarks` (string) |
| Response          | HTTP 201 `{"ok": true, "id": 1}`                                                                                                                                                                    |
| Notes             | Menyimpan konfigurasi remote server baru ke SQLite dengan enkripsi kredensial at-rest **AES-256-GCM** (`enc:v1:`).                                                                                  |

| Field             | Detail                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/terminal/servers/{id}`                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                    |
| Request Body      | `name`, `host`, `port`, `username`, `auth_type`, `password`, `private_key`, `passphrase`, `remarks`                                                                                          |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                                                                                                                                                             |
| Notes             | Memperbarui konfigurasi remote server (tetap terenkripsi AES-256-GCM) dan menginvalidasi koneksi lama di `SSHPool`. Jika password/key kosong, kredensial tersimpan sebelumnya dipertahankan. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/terminal/servers/{id}`                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                            |
| Query Params      | Tidak ada                                                                                       |
| Request Body      | Tidak ada                                                                                       |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                                                                |
| Notes             | Menutup koneksi aktif di `SSHPool` dan menghapus konfigurasi server remote dari database panel. |

| Field             | Detail                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/terminal/servers/{id}/host-key`                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                               |
| Headers           | `X-Panel-Request: 1`                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "host_port": "10.0.0.1:22", "message": "..."}`                                                                                      |
| Notes             | Menghapus sidik jari host key TOFU dari tabel `terminal_known_hosts` dan menginvalidasi pool SSH agar server dapat diverifikasi ulang setelah rebuild VPS. |

| Field             | Detail                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/terminal/servers/test`                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                              |
| Request Body      | `server_id` (opsional jika menguji server tersimpan) ATAU `host`, `port`, `username`, `auth_type`, `password`, `private_key`, `passphrase`             |
| Response          | HTTP 200 `{"ok": true, "latency_ms": 32, "banner": "Linux 6.8.0-45-generic", "fingerprint": "SHA256:...", "message": "Koneksi berhasil (32 ms)"}`      |
| Notes             | Menguji konektivitas SSH live dengan timeout 6 detik dan validasi host key TOFU; mengembalikan `host_key_mismatch: true` apabila kunci server berubah. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/terminal/commands`                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | Tidak ada                                                                                       |
| Query Params      | Tidak ada                                                                                       |
| Request Body      | Tidak ada                                                                                       |
| Response          | HTTP 200 `[{"id": 1, "name": "Uptime & Load Average", "content": "uptime", "created_at": ...}]` |
| Notes             | Mengembalikan daftar pintasan perintah shell yang tersimpan.                                    |

| Field             | Detail                                                 |
| ----------------- | ------------------------------------------------------ |
| Method + Endpoint | `POST /api/terminal/commands`                          |
| Auth Required     | Yes (Cookie `panel_session`)                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` |
| Query Params      | Tidak ada                                              |
| Request Body      | `name` (string, wajib), `content` (string, wajib)      |
| Response          | HTTP 201 `{"ok": true, "id": 1}`                       |
| Notes             | Menyimpan pintasan perintah shell baru.                |

| Field             | Detail                                                  |
| ----------------- | ------------------------------------------------------- |
| Method + Endpoint | `PUT /api/terminal/commands/{id}`                       |
| Auth Required     | Yes (Cookie `panel_session`)                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`  |
| Query Params      | Tidak ada                                               |
| Request Body      | `name` (string, wajib), `content` (string, wajib)       |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                        |
| Notes             | Memperbarui nama dan konten pintasan perintah yang ada. |

| Field             | Detail                                           |
| ----------------- | ------------------------------------------------ |
| Method + Endpoint | `DELETE /api/terminal/commands/{id}`             |
| Auth Required     | Yes (Cookie `panel_session`)                     |
| Headers           | `X-Panel-Request: 1`                             |
| Query Params      | Tidak ada                                        |
| Request Body      | Tidak ada                                        |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                 |
| Notes             | Menghapus pintasan perintah dari database panel. |

---

### 1.26 Mesin Database, Quick Install & Web GUI phpMyAdmin

| Field             | Detail                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/engines`                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                  |
| Headers           | Tidak ada                                                                                                                     |
| Query Params      | Tidak ada                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                     |
| Response          | HTTP 200 `[{"name": "mysql", "displayName": "MySQL / MariaDB", "installed": true, "version": "10.11", "running": true, ...}]` |
| Notes             | Mendeteksi ketersediaan layanan engine database di sistem host beserta jumlah database yang terkelola.                        |

| Field             | Detail                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/{engine}/create`                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                       |
| Request Body      | `name` (string, wajib), `username` (string, wajib), `password` (string, wajib), `access_host` (string, opsional default "localhost"), `note` (string, opsional) |
| Response          | HTTP 201 `{"ok": true, "database": {"id": 1, "name": "coba", "username": "coba_user", ...}}`                                                                    |
| Notes             | Memprovisi skema database fisik, akun pengguna, dan hak akses di server database (MySQL), lalu mencatatnya ke SQLite panel.                                     |

| Field             | Detail                                                                                                                            |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/databases/{engine}/{name}`                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                      |
| Headers           | `X-Panel-Request: 1`                                                                                                              |
| Query Params      | Tidak ada                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "message": "Database coba berhasil dihapus"}`                                                              |
| Notes             | Menghapus database dan akun pengguna terkait dari engine database fisik secara atomik serta membersihkan baris dari SQLite panel. |

| Field             | Detail                                                                                                                                                                                                                                                                           |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/install`                                                                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                        |
| Request Body      | `engine` (string, wajib, misal "phpmyadmin"), `version` (string, misal "5.2.1"), `mode` (string, misal "fast" atau "native")                                                                                                                                                     |
| Response          | HTTP 202 `{"task_id": "task_install_phpmyadmin_177...", "message": "Instalasi phpmyadmin 5.2.1 telah dimulai di latar belakang"}`                                                                                                                                                |
| Notes             | Mendaftarkan background task instalasi. Untuk phpMyAdmin, melakukan pengunduhan fisik arsip resmi, ekstraksi native dengan flattening folder, dan pembuatan Blowfish Secret acak. Kemajuan tugas dialirkan melalui Server-Sent Events (SSE) `GET /api/system/tasks/{id}/stream`. |

| Field             | Detail                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/databases/webgui/sso`                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                       |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                          |
| Request Body      | `database` (string), `mode` (string, misal "domain" atau "builtin"), `domain` (string, opsional)                                                                   |
| Response          | HTTP 200 `{"url": "/phpmyadmin/index.php?sso_token=...&db=coba&user=coba_user", "token": "...", "message": "Sesi SSO phpMyAdmin berhasil dibuat, mengalihkan..."}` |
| Notes             | Menghasilkan sesi login otomatis satu kali pakai (burn-after-reading) dengan masa berlaku 5 menit untuk akses phpMyAdmin tanpa input password manual.              |

| Field             | Detail                                                                                                                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /phpmyadmin/` (dan `/pma/`, `/phpMyAdmin/`)                                                                                                                                                                                            |
| Auth Required     | No (Proteksi autentikasi internal phpMyAdmin & SSO)                                                                                                                                                                                         |
| Headers           | Sesuai protokol HTTP browser                                                                                                                                                                                                                |
| Query Params      | `route` (string, opsional), `db` (string, opsional), `sso_token` (string, opsional), `user` (string, opsional)                                                                                                                              |
| Request Body      | Form POST standar phpMyAdmin                                                                                                                                                                                                                |
| Response          | HTTP 200 / HTTP 302 HTML & aset resmi phpMyAdmin                                                                                                                                                                                            |
| Notes             | Reverse proxy terintegrasi ke proses daemon PHP internal (`127.0.0.1:8885`). Dilengkapi auto-fill kredensial SSO, normalisasi cookie path, proteksi CSP, serta mekanisme auto-recovery on-demand jika berkas fisik belum terpasang di disk. |

---

### 1.27 Pengelolaan Runtime PHP (PHP Manager Multi-Version & Editor php.ini)

| Field             | Detail                                                                                                                                                                                                                                                                                                                                     |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/php/versions`                                                                                                                                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "versions": [{"version": "8.3", "installed": true, "running": true, "is_cli_default": true, "fpm_socket": "/run/php/php8.3-fpm.sock", "ini_path": "/etc/php/8.3/fpm/php.ini", "settings": {"memory_limit": "256M", "upload_max_filesize": "64M", "max_execution_time": "300"}, "sites": [...], "sites_count": 2}]}` |
| Notes             | Mendeteksi instalasi multi-versi PHP host, status FPM socket, status CLI default (`is_cli_default`), serta mengurutkan versi terpasang & berjalan di urutan terdepan. Situs tanpa versi PHP eksplisit hanya dilampirkan ke satu versi FPM aktif pertama.                                                                                   |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/php/versions/{version}/detail`                                                                                                                                                                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                           |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Response          | HTTP 200 `{"ok": true, "detail": {"version": "8.3", "installed": true, "running": true, "is_cli_default": true, "fpm_socket": "/run/php/php8.3-fpm.sock", "ini_path": "/etc/php/8.3/fpm/php.ini", "service_status": {"active": true, "pid": "1234", "memory": "24.6 MB", "since": "..."}, "settings": {...}, "fpm_settings": {...}, "opcache_settings": {...}, "disabled_functions": [...], "all_extensions": [...], "sites": [...]}}` |
| Notes             | Mengembalikan inspeksi lengkap runtime PHP FPM termasuk PID, memori RSS cgroup nyata (`MemoryCurrent`), parser `php.ini`, `conf.d/*opcache*.ini`, pool `www.conf`, serta daftar ekstensi via `php -m`. Memvalidasi format `{version}` (`X.Y`).                                                                                                                                                                                         |

| Field             | Detail                                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/service`                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                              |
| Query Params      | Tidak ada                                                                                                           |
| Request Body      | `action` (string, wajib: `start`, `stop`, `restart`, `reload`)                                                      |
| Response          | HTTP 200 `{"ok": true, "version": "8.3", "action": "restart", "message": "Layanan php8.3-fpm berhasil di-restart"}` |
| Notes             | Mengendalikan daemon systemd `php{version}-fpm` dan merekam riwayat aksi ke tabel audit log.                        |

| Field             | Detail                                                                                                                                             |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/set-default`                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                       |
| Headers           | `X-Panel-Request: 1`                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "version": "8.3", "message": "PHP 8.3 berhasil ditetapkan sebagai versi CLI default"}`                                      |
| Notes             | Menetapkan `/usr/bin/php{version}` sebagai binary CLI default sistem via `update-alternatives --set php` dan mencatat audit log `php.cli_default`. |

| Field             | Detail                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/php/versions/{version}/save-config`                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                               |
| Query Params      | Tidak ada                                                                                                                            |
| Request Body      | `directives` (map string-to-string, contoh: `{"upload_max_filesize": "128M", "memory_limit": "1024M", "max_execution_time": "300"}`) |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi PHP 8.5 berhasil disimpan & direload"}`                                               |
| Notes             | Memperbarui baris direktif secara atomik pada berkas fisik `php.ini`, membuat cadangan `.bak`, dan me-reload layanan FPM.            |

| Field             | Detail                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/save-fpm`                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                            |
| Query Params      | Tidak ada                                                                                                         |
| Request Body      | `settings` (map string-to-string, contoh: `{"pm": "dynamic", "pm.max_children": "60", "pm.start_servers": "10"}`) |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi FPM Pool PHP 8.5 berhasil disimpan & direload"}`                   |
| Notes             | Memodifikasi parameter worker pool pada `pool.d/www.conf` secara atomik dengan backup `.bak` dan reload FPM.      |

| Field             | Detail                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/php/versions/{version}/disabled-functions`                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                       |
| Query Params      | Tidak ada                                                                                                    |
| Request Body      | `functions` (array of strings, contoh: `["exec", "system", "passthru", "shell_exec", "proc_open"]`)          |
| Response          | HTTP 200 `{"ok": true, "message": "Daftar fungsi terlarang PHP 8.5 berhasil diperbarui"}`                    |
| Notes             | Mengatur nilai `disable_functions` pada `php.ini` dan memicu reload FPM agar fungsi berbahaya dinonaktifkan. |

| Field             | Detail                                                                                |
| ----------------- | ------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/php/versions/{version}/raw-ini`                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                          |
| Headers           | Tidak ada                                                                             |
| Query Params      | Tidak ada                                                                             |
| Request Body      | Tidak ada                                                                             |
| Response          | HTTP 200 `{"content": "[PHP]\nengine = On\n...", "path": "/etc/php/8.5/fpm/php.ini"}` |
| Notes             | Mengambil isi mentah berkas konfigurasi fisik `php.ini` untuk editor kode antarmuka.  |

| Field             | Detail                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/raw-ini`                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                |
| Query Params      | Tidak ada                                                                                                             |
| Request Body      | `content` (string, wajib)                                                                                             |
| Response          | HTTP 200 `{"ok": true, "message": "Berkas php.ini PHP 8.5 berhasil disimpan & layanan direload"}`                     |
| Notes             | Menyimpan isi mentah berkas `php.ini` ke disk host, otomatis mencadangkan ke file `.bak`, lalu me-reload service FPM. |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/php/versions/{version}/raw-fpm`                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | Tidak ada                                                                                         |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | Tidak ada                                                                                         |
| Response          | HTTP 200 `{"content": "[www]\nuser = www-data\n...", "path": "/etc/php/8.5/fpm/pool.d/www.conf"}` |
| Notes             | Mengambil isi mentah berkas konfigurasi pool FPM `www.conf`.                                      |

| Field             | Detail                                                                                             |
| ----------------- | -------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/raw-fpm`                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                       |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                             |
| Query Params      | Tidak ada                                                                                          |
| Request Body      | `content` (string, wajib)                                                                          |
| Response          | HTTP 200 `{"ok": true, "message": "Berkas www.conf PHP 8.5 berhasil disimpan & layanan direload"}` |
| Notes             | Menyimpan isi berkas pool FPM `www.conf`, mencadangkan file `.bak`, dan me-reload daemon FPM.      |

| Field             | Detail                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/php/versions/{version}/logs`                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                              |
| Headers           | Tidak ada                                                                                                 |
| Query Params      | `type` (string, opsional: `error` atau `slow`, default `error`)                                           |
| Request Body      | Tidak ada                                                                                                 |
| Response          | HTTP 200 `{"log": "[27-Oct-2026 04:30:00] NOTICE: fpm is running...", "path": "/var/log/php8.5-fpm.log"}` |
| Notes             | Mengambil 250 baris terakhir log FPM atau slow log untuk pemantauan runtime langsung di panel.            |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/php/versions/{version}/logs/clear`                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                            |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | `type` (string, opsional: `error` atau `slow`)                                                    |
| Response          | HTTP 200 `{"ok": true, "message": "Log PHP 8.5 berhasil dikosongkan"}`                            |
| Notes             | Mengosongkan berkas log FPM di `/var/log/` secara aman (truncate) tanpa menghapus file handle OS. |

| Field             | Detail                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/php/versions/{version}/phpinfo`                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                           |
| Headers           | Tidak ada                                                                                              |
| Query Params      | Tidak ada                                                                                              |
| Request Body      | Tidak ada                                                                                              |
| Response          | HTTP 200 `{"html": "<!DOCTYPE html>...phpinfo()..."}`                                                  |
| Notes             | Menghasilkan render diagnostik resmi `phpinfo()` via biner CLI PHP host untuk pemecahan masalah modul. |

| Field             | Detail                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/php/versions/{version}/extensions/install`                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                               |
| Query Params      | Tidak ada                                                                                                                            |
| Request Body      | `extension` (string, wajib, contoh: "redis", "imagick", "memcached")                                                                 |
| Response          | HTTP 200 `{"ok": true, "message": "Ekstensi redis berhasil dipasang untuk PHP 8.5", "output": "..."}`                                |
| Notes             | Menjalankan instalasi paket APT `php<version>-<ext>` secara otomatis di host dan me-restart daemon PHP-FPM untuk mengaktifkan modul. |

| Field             | Detail                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/php/versions/{version}/extensions/uninstall`                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                               |
| Query Params      | Tidak ada                                                                                                                            |
| Request Body      | `extension` (string, wajib, contoh: "redis", "imagick")                                                                              |
| Response          | HTTP 200 `{"ok": true, "message": "Ekstensi redis berhasil dicopot dari PHP 8.5", "output": "..."}`                                  |
| Notes             | Mencopot paket modul ekstensi non-inti via APT `apt-get remove` dan me-restart daemon PHP-FPM. Menolak pencopotan modul inti (core). |

---

### 1.15 Web Application Firewall (WAF) & Telemetri Serangan

Semua endpoint: Auth Required = Yes (Cookie `panel_session`); mutasi wajib menyertakan header `Content-Type: application/json` dan `X-Panel-Request: 1`.

| Field             | Detail                                                                                                                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/overview`                                                                                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "overview": {"today_requests": 1420, "today_malicious": 179, "yesterday_malicious": 65, "intercept_pct": 12.6, "realtime_qps": 0.8, "origin_latency_ms": 4, "top_attack_ips": [...], "attack_paths": [...], "top_domains": [...]}}` |
| Notes             | Menyediakan data ringkasan metrik pencegatan WAF, daftar 10 IP penyerang teratas dengan metadata negara/kota/ISP, jalur URL yang di-probe, dan peringkat domain yang diserang.                                                                             |

| Field             | Detail                                                                                                                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/sites`                                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                   |
| Headers           | Tidak ada                                                                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                      |
| Request Body      | Tidak ada                                                                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "sites": [{"site_name": "example.com", "waf_enabled": true, "cc_defense": true, "sql_defense": true, "xss_defense": true, "scan_defense": true, "total_blocked": 42}]}` |
| Notes             | Menampilkan konfigurasi status modul proteksi WAF per virtual host domain.                                                                                                                     |

| Field             | Detail                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/waf/sites/{domain}`                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                       |
| Query Params      | Tidak ada                                                                                                    |
| Request Body      | Objek konfigurasi WAF situs (`waf_enabled`, `cc_defense`, `sql_defense`, `xss_defense`, `scan_defense`, dll) |
| Response          | HTTP 200 `{"ok": true, "message": "Konfigurasi WAF situs berhasil diperbarui", "site": {...}}`               |
| Notes             | Memperbarui modul proteksi WAF domain dan dicatat ke audit log `waf.site_update`.                            |

| Field             | Detail                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/rules`                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                                   |
| Query Params      | `type` (string, opsional: "ip_blacklist", "ip_whitelist", "url_rule", dll)                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "rules": [{"id": 1, "rule_type": "ip_blacklist", "match_value": "103.145.13.22", "action": "block", "remark": "Automated probe", "enabled": true}]}` |
| Notes             | Mengembalikan aturan penyaringan akses IP atau URL.                                                                                                                         |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/waf/rules`                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                   |
| Request Body      | `rule_type` (string, wajib), `match_value` (string, wajib), `action` (string, default "block"), `remark` (string, opsional), `enabled` (bool, default true) |
| Response          | HTTP 201 `{"ok": true, "rule": {...}}`                                                                                                                      |
| Notes             | Menambahkan aturan blacklist / whitelist baru. Dicatat ke audit log `waf.rule_add`.                                                                         |

| Field             | Detail                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/waf/rules/{id}`                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                |
| Headers           | `X-Panel-Request: 1`                                                                        |
| Query Params      | Tidak ada                                                                                   |
| Request Body      | Tidak ada                                                                                   |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                                                            |
| Notes             | Menghapus aturan penyaringan WAF berdasarkan ID dan dicatat ke audit log `waf.rule_delete`. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/events`                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| Query Params      | `limit` (int, default 50, maks 500)                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "events": [{"id": 1, "ts": 1771747200, "client_ip": "103.145.13.22", "country_code": "VN", "country_name": "Vietnam", "region": "Hanoi", "city": "Hanoi", "isp": "VNPT", "latitude": 21.0285, "longitude": 105.8542, "device": "Bot / Scanner", "os": "Linux", "browser": "LeakIX Scanner", "attack_type": "Sensitive File Probe", "rule_name": "Sensitive File Probe", "request_path": "/.env", "http_method": "GET", "action_taken": "block"}]}` |
| Notes             | Menghasilkan daftar kronologis log ancaman lengkap dengan telemetri geolokasi akurat hingga koordinat latitude/longitude, ISP, perangkat klien, OS, peramban, serta vektor serangan. Digunakan oleh Leaflet Attack Map Studio untuk merender laser busur trajektori dan beacon animasi.                                                                                                                                                                                   |

| Field             | Detail                                                                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/waf/tiles/{z}/{x}/{y}`                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                                    |
| Response          | HTTP 200 `image/png` / `image/jpeg` data biner tile peta; HTTP 400 bila koordinat di luar batas Web Mercator (`0 <= z <= 20`, `0 <= x,y < 2^z`)                                                              |
| Notes             | Proxy dan in-memory LRU cache tile peta dunia gelap (Esri World Dark Gray Base dengan fallback OSM) memakai koordinat integer tervalidasi dan klien anti-SSRF tanpa redirect. Mematuhi Content Security Policy `'self'`. |

### 1.18 Penjadwal Tugas (Cron Jobs)

| Field             | Detail                                                                                                                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/jobs`                                                                                                                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "jobs": [{"id": 1, "name": "...", "spec": "0 2 * * *", "command": "...", "enabled": true, "save_log": true, "log_file": "..."}], "server_time": {"unix": 1771747200, "iso": "...", "timezone_name": "UTC", "offset_sec": 0}}` |
| Notes             | Mengembalikan daftar seluruh tugas terjadwal beserta waktu dan zona waktu server aktual untuk sinkronisasi waktu klien.                                                                                                                              |

| Field             | Detail                                                                                                                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs`                                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                        |
| Query Params      | Tidak ada                                                                                                                                                                                                                     |
| Request Body      | `name` (string, wajib), `schedule_type` (string, wajib), `spec` (string 5 kolom crontab, wajib), `command` (string, wajib), `save_log` (bool, default true), `log_file` (string, opsional), `timeout_sec` (int, default 3600) |
| Response          | HTTP 201 `{"ok": true, "job": {"id": 2, "name": "...", ...}}`                                                                                                                                                                 |
| Notes             | Mendaftarkan tugas cron baru ke database dan mencatat audit log `cron.create`.                                                                                                                                                |

| Field             | Detail                                                                                                                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/cron/jobs/{id}`                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                               |
| Request Body      | `name` (string, wajib), `schedule_type` (string, wajib), `spec` (string 5 kolom crontab, wajib), `command` (string, wajib), `save_log` (bool), `log_file` (string), `timeout_sec` (int) |
| Response          | HTTP 200 `{"ok": true, "job": {"id": 1, ...}}`                                                                                                                                          |
| Notes             | Memperbarui in-place konfigurasi tugas cron terjadwal yang sudah ada dan mencatat audit log `cron.update`.                                                                              |

| Field             | Detail                                                                |
| ----------------- | --------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/toggle`                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                |
| Query Params      | Tidak ada                                                             |
| Request Body      | `enabled` (bool, wajib)                                               |
| Response          | HTTP 200 `{"ok": true, "id": 1, "enabled": false}`                    |
| Notes             | Mengaktifkan atau menjeda eksekusi tugas cron tanpa menghapus jadwal. |

| Field             | Detail                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/cron/jobs/{id}`                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                          |
| Headers           | `X-Panel-Request: 1`                                                                                                  |
| Query Params      | Tidak ada                                                                                                             |
| Request Body      | Tidak ada                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "id": 1}`                                                                                      |
| Notes             | Menghapus tugas cron dan seluruh riwayat eksekusi terkait dari tabel `cron_logs`. Dicatat di audit log `cron.delete`. |

| Field             | Detail                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/run`                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                      |
| Headers           | `X-Panel-Request: 1`                                                                                              |
| Query Params      | Tidak ada                                                                                                         |
| Request Body      | Tidak ada                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "log": {"id": 10, "job_id": 1, "status": "success", "exit_code": 0, "duration_ms": 1420}}` |
| Notes             | Memaksa eksekusi tugas cron seketika di latar belakang secara asinkron dan mengembalikan hasil log eksekusi.      |

| Field             | Detail                                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/jobs/{id}/logs`                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                 |
| Headers           | Tidak ada                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "logs": [{"id": 1, "status": "success", "output": "...", "exit_code": 0, "started_at": 1771747200}]}` |
| Notes             | Mengambil 50 catatan riwayat eksekusi database terbaru untuk tugas cron terkait.                                             |

| Field             | Detail                                                                     |
| ----------------- | -------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/jobs/{id}/file-log`                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                               |
| Headers           | Tidak ada                                                                  |
| Query Params      | Tidak ada                                                                  |
| Request Body      | Tidak ada                                                                  |
| Response          | HTTP 200 `{"ok": true, "path": "/var/cronlog/task.log", "content": "..."}` |
| Notes             | Membaca isi berkas log fisik dari disk hingga ukuran 256KB terakhir.       |

| Field             | Detail                                                                            |
| ----------------- | --------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/file-log/clear`                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                      |
| Headers           | `X-Panel-Request: 1`                                                              |
| Query Params      | Tidak ada                                                                         |
| Request Body      | Tidak ada                                                                         |
| Response          | HTTP 200 `{"ok": true, "path": "/var/cronlog/task.log"}`                          |
| Notes             | Mengosongkan (truncate) berkas log pada disk menjadi 0 byte tanpa menghapus file. |

---

### 1.19 Manajemen Layanan Sistem & Supervisor (Services)

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/services`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| Query Params      | `scope` (string, opsional, `'running'` \| `'all'` \| `'managed'`, default: `'running'`), `category` (string, opsional, `'web'` \| `'database'` \| `'security'` \| `'supervisor'` \| `'system'`), `search` (string, opsional, pencarian nama unit/label/deskripsi)                                                                                                                                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| Response          | HTTP 200 `{"services": [{"unit": "nginx.service", "name": "nginx", "label": "Nginx Reverse Proxy & Web Server", "category": "web", "active_state": "active", "sub_state": "running", "unit_file_state": "enabled", "main_pid": 44753, "memory_current": 7172096, "memory_peak": 10010624, "tasks_current": 3, "uptime": "1d 3h", "exec_start": "/usr/sbin/nginx -g daemon on...", "protected": false}], "counts": {"total": 30, "running": 30, "stopped": 0, "failed": 0, "total_memory": 367722496}, "scope": "running"}` |
| Notes             | Mengembalikan daftar unit systemd host secara dinamis dan super detail dengan agregasi statistik cgroup RAM dan thread.                                                                                                                                                                                                                                                                                                                                                                                                    |

| Field             | Detail                                                                                                                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/services/{unit}/action`                                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                               |
| Request Body      | `action` (string, wajib: `'start'`, `'stop'`, `'restart'`, `'reload'`, `'enable'`, `'disable'`)                                                                                         |
| Response          | HTTP 200 `{"ok": true, "unit": "cron.service", "action": "restart"}` atau HTTP 400 `{"error": "layanan fikpanel.service dilindungi sistem (PROTECTED)...", "unit": "fikpanel.service"}` |
| Notes             | Mengeksekusi aksi lifecycle systemd aktual pada server host. Unit terproteksi (`fikpanel.service`, `sshd.service`, `ssh.service`) dilarang di-stop atau di-disable.                     |

| Field             | Detail                                                                                                               |
| ----------------- | -------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/services/{unit}/logs`                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                         |
| Headers           | Tidak ada                                                                                                            |
| Query Params      | `lines` (integer, opsional, default 100, max 1000)                                                                   |
| Request Body      | Tidak ada                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "unit": "nginx.service", "lines": 100, "logs": "Oct 28 03:26:45 ... systemd[1]: Started..."}` |
| Notes             | Mengambil log jurnal peristiwa sistem real-time via `journalctl -u <unit> -n <lines> --no-pager`.                    |

| Field             | Detail                                                                                                                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/services/{unit}/inspect`                                                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                      |
| Headers           | Tidak ada                                                                                                                                                                                         |
| Query Params      | Tidak ada                                                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "unit": "nginx.service", "properties": {"MainPID": "44753", "Restart": "no", "LoadState": "loaded", "UnitFileState": "enabled", "ExecStart": "...", "TasksCurrent": "3"}}` |
| Notes             | Mengambil metadata teknis lengkap properti bus systemd kernel via `systemctl show <unit>`.                                                                                                        |

| Field             | Detail                                                                                                                                                                                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/terminal/complete`                                                                                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                           |
| Request Body      | `command` (string, baris perintah yang sedang diketik), `cwd` (string, opsional, default `~`), `server_id` (int64, opsional, `0` untuk node lokal atau ID server SSH remote), `init_only` (bool, opsional, hanya mengambil `cwd` & `panel_version` tanpa scan file) |
| Response          | HTTP 200 `{"ok": true, "cwd": "~", "panel_version": "0.4.1", "prefix": "da", "common_prefix": "data", "completed_command": "cd data/", "dirs_only": true, "matches": [...]}`                                                                                        |
| Notes             | Menangani inisialisasi sesi ringan (`init_only=true`) serta auto-complete `Tab` 1x (LCP) dan `Tab 2x` (`ls -la`) menggunakan `SSHPool` untuk remote node. Default direktori kerja selalu `$HOME` (`~`).                                                             |

---

### 1.20 Site Builder Dinamis, Integrasi GitHub, Batch Create & Backup Restore

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/git/status`                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                                   |
| Response          | HTTP 200 `{"connected": true, "mode": "token", "username": "FikFikk", "avatar_url": "/api/sites/git/avatar?u=FikFikk"}`                                     |
| Notes             | Memeriksa status koneksi akun GitHub yang tersimpan di server panel (`token` untuk akses penuh Public & Private, atau `public` untuk mode username publik). |

| Field             | Detail                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/git/avatar`                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                             |
| Headers           | Tidak ada                                                                                                                                |
| Query Params      | `u` (string, opsional, username GitHub)                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                |
| Response          | HTTP 200 `image/png` / `image/jpeg` / `image/webp` / `image/gif` (dengan `X-Content-Type-Options: nosniff`, `Cache-Control: public, max-age=3600`); HTTP 404 bila username/URL tidak valid |
| Notes             | Mem-proxy foto profil GitHub melalui origin server panel sendiri (`'self'`) dengan allowlist host HTTPS GitHub (`github.com` / `*.githubusercontent.com`), klien anti-SSRF, dan sanitasi MIME raster-only (menolak SVG/HTML). |

| Field             | Detail                                                                                                                                |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/git/connect`                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                |
| Query Params      | Tidak ada                                                                                                                             |
| Request Body      | `mode` (`"pat"` \| `"public"`), `token` (string, wajib jika `mode="pat"`), `username` (string, wajib jika `mode="public"`)            |
| Response          | HTTP 200 `{"ok": true, "mode": "pat", "username": "FikFikk", "name": "Fikri", "avatar_url": "...", "scopes": "repo"}`                 |
| Notes             | Memvalidasi token atau profil GitHub langsung ke `https://api.github.com` dan menyimpannya ke pengaturan terenkripsi/persisten panel. |

| Field             | Detail                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/git/device/start`                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                               |
| Query Params      | Tidak ada                                                                                                                                            |
| Request Body      | `client_id` (string, wajib, Client ID GitHub OAuth App)                                                                                              |
| Response          | HTTP 200 `{"device_code": "...", "user_code": "ABCD-1234", "verification_uri": "https://github.com/login/device", "expires_in": 900, "interval": 5}` |
| Notes             | Memulai alur otorisasi GitHub OAuth Device Flow tanpa memerlukan Callback URL publik.                                                                |

| Field             | Detail                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/git/device/poll`                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                      |
| Query Params      | Tidak ada                                                                                                   |
| Request Body      | `client_id` (string, wajib), `device_code` (string, wajib)                                                  |
| Response          | HTTP 200 `{"status": "connected", "username": "FikFikk", "avatar_url": "..."}` atau `{"status": "pending"}` |
| Notes             | Memeriksa apakah pengguna sudah menekan tombol _Authorize_ di halaman `github.com/login/device`.            |

| Field             | Detail                                                                   |
| ----------------- | ------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/sites/git/disconnect`                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                             |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                   |
| Query Params      | Tidak ada                                                                |
| Request Body      | `{}`                                                                     |
| Response          | HTTP 200 `{"ok": true}`                                                  |
| Notes             | Menghapus token dan profil GitHub yang terhubung dari pengaturan server. |

| Field             | Detail                                                                                                                                                                                                                            |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/git/repos`                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                      |
| Headers           | Tidak ada                                                                                                                                                                                                                         |
| Query Params      | Tidak ada                                                                                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                                                                                         |
| Response          | HTTP 200 `{"repos": [{"name": "app", "full_name": "FikFikk/app", "private": true, "clone_url": "https://github.com/FikFikk/app.git", "ssh_url": "git@github.com:FikFikk/app.git", "default_branch": "main", "language": "PHP"}]}` |
| Notes             | Mengambil hingga 100 repositori terbaru (termasuk repositori Private bila terhubung menggunakan mode Token Akses / OAuth).                                                                                                        |

| Field             | Detail                                                           |
| ----------------- | ---------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/git/branches`                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                     |
| Headers           | Tidak ada                                                        |
| Query Params      | `repo` (string, wajib, format `owner/repo`)                      |
| Request Body      | Tidak ada                                                        |
| Response          | HTTP 200 `{"branches": ["main", "develop", "production"]}`; HTTP 400 bila slug `repo` tidak valid                                |
| Notes             | Mengambil daftar branch & deteksi manifest root (`composer.json`/`package.json`) dengan validasi ketat slug `owner/name` (anti traversal/query) dan klien anti-SSRF tanpa redirect agar token Bearer GitHub tidak bocor. |

| Field             | Detail                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/git/ssh-key`                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                    |
| Query Params      | Tidak ada                                                                                                                 |
| Request Body      | `{}`                                                                                                                      |
| Response          | HTTP 200 `{"public_key": "ssh-ed25519 AAAAC3Nza... fikpanel@server", "path": "/root/.ssh/id_ed25519.pub"}`                |
| Notes             | Membaca atau men-generate kunci publik SSH Ed25519 server untuk dipasang sebagai Deploy Key pada GitHub/GitLab/Bitbucket. |

| Field             | Detail                                                                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/backups/archives`                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                      |
| Headers           | Tidak ada                                                                                                                                                         |
| Query Params      | Tidak ada                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                         |
| Response          | HTTP 200 `{"archives": [{"name": "site-backup.tar.gz", "path": "/var/backups/fikpanel/site-backup.tar.gz", "size": 1048576, "mod_time": "2026-10-28 15:00:00"}]}` |
| Notes             | Memindai berkas arsip `.tar.gz`, `.tgz`, dan `.zip` pada direktori backup standar server untuk fitur _Create from backup_.                                        |

| Field             | Detail                                                                                                               |
| ----------------- | -------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/backups/upload`                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                         |
| Headers           | `Content-Type: multipart/form-data`, `X-Panel-Request: 1`                                                            |
| Query Params      | Tidak ada                                                                                                            |
| Request Body      | Form field `file` (berkas `.tar.gz`, `.tgz`, atau `.zip`, maks 512 MB)                                               |
| Response          | HTTP 200 `{"ok": true, "path": "/var/backups/fikpanel/uploads/site.tar.gz", "name": "site.tar.gz", "size": 1048576}` |
| Notes             | Mengunggah arsip backup dari komputer lokal pengguna ke server untuk langsung dipulihkan menjadi situs baru.         |

| Field             | Detail                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/batch`                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                   |
| Request Body      | `lines` (string multi-baris format `domain\|root_path\|kind\|php_or_port\|create_db`), `auto_ssl` (bool)                                                                    |
| Response          | HTTP 200 `{"ok": true, "created_count": 3, "total_lines": 3, "results": [{"domain": "app1.example.com", "kind": "php", "ok": true, "message": "Situs aktif di Nginx..."}]}` |
| Notes             | Memproses pembuatan banyak situs sekaligus beserta database MySQL dan penjadwalan SSL Let's Encrypt otomatis.                                                               |

| Field             | Detail                                                                                                                                                               |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/{id}/laravel-admin`                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "is_laravel": true, "is_filament": true, "users": [{"id": 1, "name": "Super Admin", "email": "admin@domain.com", "roles": ["super_admin"]}]}` |
| Notes             | Memeriksa apakah situs merupakan proyek Laravel/Filament dan membaca daftar akun pengguna di tabel `users` beserta role Spatie Permission.                           |

| Field             | Detail                                                                                                                                                                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/laravel-admin`                                                                                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                         |
| Request Body      | `name` (string, opsional, default `"Super Admin"`), `email` (string, wajib), `password` (string, wajib, minimal 4 karakter)                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "is_laravel": true, "is_filament": true, "users": [...]}`                                                                                                                                                                  |
| Notes             | Membuat atau memperbarui akun di tabel `users` dengan hash bcrypt/Argon2 Laravel, menyetel `email_verified_at`, membuat dan memberikan role `super_admin` serta `admin` (Filament Shield / Spatie Permission), dan membersihkan cache permission. |

| Field             | Detail                                                                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/sites/deploy-progress`                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                                                                                   |
| Query Params      | `domain` (string, opsional, nama domain utama yang sedang di-deploy)                                                                                                                                                        |
| Request Body      | Tidak ada                                                                                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "progress": {"domain": "yuha.fikfikk.my.id", "percent": 72, "stage": "migrate", "step_label": "Menjalankan migrasi skema database & seeder (php artisan migrate)...", "updated_at": 1793259200000}}` |
| Notes             | Mengembalikan persentase dan deskripsi tahapan provisioning/deployment situs secara real-time untuk ditampilkan pada progress bar modal Add Site.                                                                           |

| Field             | Detail                                                                                                                                                                                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/git-pull`                                                                                                                                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                             |
| Request Body      | `command` (string, opsional, contoh `"git pull origin main && php artisan optimize:clear"`), `run_composer` (bool, fallback), `run_migrate` (bool, fallback), `clear_cache` (bool, fallback)                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "domain": "yuha.fikfikk.my.id", "branch": "main", "repo": "developerct/gsjs", "old_commit": "e12ec75", "new_commit": "e12ec75", "commit_message": "init", "updated": false, "output": "..."}`                                                                                                  |
| Notes             | Mengeksekusi perintah sinkronisasi Git dinamis di direktori root proyek tanpa menimpa file `.env` lokal, menyinkronkan kredensial global Git (`/root/.git-credentials`), menyetel `core.fileMode=false` serta `safe.directory`, menyelaraskan Policy Filament Shield, dan merapikan kepemilikan direktori `www-data`. |

| Field             | Detail                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/sites/{id}/logs`                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                           |
| Headers           | Tidak ada                                                                                                                                              |
| Query Params      | `type` (string, opsional: `"access"` atau `"error"`, default `"access"`)                                                                               |
| Request Body      | Tidak ada                                                                                                                                              |
| Response          | HTTP 200 `{"ok": true, "type": "access", "content": "..."}`                                                                                            |
| Notes             | Membaca hingga 200 baris terakhir dari berkas `/var/log/nginx/{domain}.access.log` atau `/var/log/nginx/{domain}.error.log` secara langsung dari disk. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/access-logs`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| Query Params      | `limit` (int, opsional, default `200`, maks `350`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "logs": [{"id": 120, "site_name": "yuha.fikfikk.my.id", "client_ip": "182.8.100.74", "country": "Indonesia", "country_code": "ID", "city": "Surabaya", "isp": "PT Telkom Indonesia", "latitude": -7.2492, "longitude": 112.7508, "method": "POST", "url_path": "/livewire/update", "protocol": "HTTP/2.0", "status_code": 200, "bytes_sent": 4128, "referer": "https://yuha.fikfikk.my.id/admin", "user_agent": "Mozilla/5.0...", "device": "Desktop (PC)", "os": "Windows 10/11", "browser": "Chrome", "is_threat": false, "action": "allow", "timestamp": 1793341200}]}` |
| Notes             | Mengembalikan rekaman log akses HTTP real-time dari ring buffer `waf.LogWatcher` yang mencakup lalu lintas pengunjung normal maupun percobaan serangan/probe biner, lengkap dengan geolokasi, perangkat, ukuran byte, dan klasifikasi WAF.                                                                                                                                                                                                                                                                                                                                                        |

| Field             | Detail                                                                                                                                                                                                                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cloudflare/zones/{id}/dns`                                                                                                                                                                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                         |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                      |
| Request Body      | `record_id` (string, opsional untuk update), `type` (`"A"`, `"AAAA"`, `"CNAME"`, `"TXT"`, `"MX"`), `name` (string, wajib), `content` (string, opsional; jika kosong pada `A`/`AAAA` otomatis diisi IP publik server), `proxied` (bool), `ttl` (int, default `1` = Auto), `priority` (int, opsional untuk `MX`) |
| Response          | HTTP 200 `{"ok": true, "record": {"id": "...", "type": "A", "name": "yuha.fikfikk.my.id", "content": "54.254.187.53", "proxied": true, "ttl": 1}}`                                                                                                                                                             |
| Notes             | Membuat atau memperbarui rekaman DNS pada zona Cloudflare secara langsung (membutuhkan izin token `Zone -> DNS -> Edit`).                                                                                                                                                                                      |

| Field             | Detail                                                              |
| ----------------- | ------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/cloudflare/zones/{id}/dns/{record_id}`                 |
| Auth Required     | Yes (Cookie `panel_session`)                                        |
| Headers           | `X-Panel-Request: 1`                                                |
| Query Params      | Tidak ada                                                           |
| Request Body      | Tidak ada                                                           |
| Response          | HTTP 200 `{"ok": true}`                                             |
| Notes             | Menghapus rekaman DNS berdasarkan `record_id` dari zona Cloudflare. |

| Field             | Detail                                                                                                                                                                                                                                                                          |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cloudflare/zones/{id}/settings`                                                                                                                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                       |
| Request Body      | `setting` (`"ssl"`, `"security_level"`, `"always_use_https"`, `"automatic_https_rewrites"`, `"brotli"`, `"tls_1_3"`, `"development_mode"`), `value` (`"off"`, `"flexible"`, `"full"`, `"strict"`, `"under_attack"`, `"high"`, `"medium"`, `"low"`, `"essentially_off"`, `"on"`) |
| Response          | HTTP 200 `{"ok": true, "setting": "security_level", "value": "under_attack"}`                                                                                                                                                                                                   |
| Notes             | Mengubah pengaturan keamanan dan performa Cloudflare Edge secara langsung via `PATCH /client/v4/zones/{id}/settings/{setting}` (membutuhkan izin token `Zone -> Zone Settings -> Edit`).                                                                                        |

---

### 1.18 Pengaturan Panel, 2FA TOTP, Sesi Aktif, TLS Panel, Update Center, Webhook & Migrasi

| Field             | Detail                                                                                                                                                                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/settings/public`                                                                                                                                                                                                                                        |
| Auth Required     | No (Publik — dikecualikan dari IP Allowlist & Auth)                                                                                                                                                                                                               |
| Headers           | Tidak ada                                                                                                                                                                                                                                                         |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "appearance": {"theme_mode": "dark", "accent_preset": "lava", "accent_custom": "#FF5A2B", "surface_style": "obsidian", "density": "comfortable", "radius_style": "default", "brand_name": "fikpanel", "env_badge": ""}, "language": "id"}` |
| Notes             | Menyediakan preferensi tampilan, white-label brand, lencana lingkungan, dan bahasa sebelum pengguna login agar layar Login langsung selaras.                                                                                                                      |

| Field             | Detail                                                                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/settings/preferences`                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "preferences": {...}, "client_ip": "103.x.x.x"}`                                                                                   |
| Notes             | Mengembalikan seluruh preferensi panel (tampilan, bahasa, `session_hours`, `ip_allowlist`, dan ambang batas alert global) serta alamat IP klien saat ini. |

| Field             | Detail                                                                                                                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/settings/preferences`                                                                                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                   |
| Request Body      | `theme_mode`, `accent_preset`, `accent_custom`, `surface_style`, `density`, `radius_style`, `brand_name`, `env_badge`, `language`, `session_hours`, `ip_allowlist` (`[]string`), `alert_cpu_pct`, `alert_ram_pct`, `alert_disk_pct`, `alert_ssl_days`, `alert_cooldown_min` |
| Response          | HTTP 200 `{"ok": true, "preferences": {...}, "message": "..."}`; HTTP 400 bila format IP/CIDR tidak valid atau IP klien saat ini tidak masuk `ip_allowlist`                                                                                                                 |
| Notes             | Proteksi anti-lockout: menolak `ip_allowlist` non-kosong yang mengecualikan IP pemanggil saat ini; loopback (`127.0.0.1`/`::1`) selalu diizinkan middleware.                                                                                                                |

| Field             | Detail                                                                                |
| ----------------- | ------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/auth/2fa/status`                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                          |
| Headers           | Tidak ada                                                                             |
| Query Params      | Tidak ada                                                                             |
| Request Body      | Tidak ada                                                                             |
| Response          | HTTP 200 `{"ok": true, "enabled": false, "recovery_remaining": 0}`                    |
| Notes             | Mengembalikan status aktivasi 2FA TOTP dan jumlah sisa kode pemulihan pengguna aktif. |

| Field             | Detail                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/2fa/setup`                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                         |
| Headers           | `X-Panel-Request: 1`                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "secret": "JBSWY3DPEHPK3PXP...", "otpauth_uri": "otpauth://totp/..."}`                                                        |
| Notes             | Menghasilkan secret Base32 20-byte pending di SQLite `settings` hingga diverifikasi via `/api/auth/2fa/enable`; QR code dirender offline di browser. |

| Field             | Detail                                                                                                                            |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/2fa/enable`                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                            |
| Query Params      | Tidak ada                                                                                                                         |
| Request Body      | `code` (string 6 digit, wajib)                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "recovery_codes": ["XXXX-XXXX", ...], "message": "..."}`; HTTP 400 kode tidak valid                        |
| Notes             | Mengaktifkan 2FA permanen pada `users.totp_secret` dan menerbitkan 8 kode pemulihan sekali pakai (disimpan sebagai hash SHA-256). |

| Field             | Detail                                                                                            |
| ----------------- | ------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/2fa/disable`                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                            |
| Query Params      | Tidak ada                                                                                         |
| Request Body      | `password` (string, opsional) atau `code` (string OTP 6 digit, opsional — salah satu wajib valid) |
| Response          | HTTP 200 `{"ok": true, "message": "..."}`; HTTP 400 verifikasi gagal                              |
| Notes             | Menghapus `totp_secret` dan seluruh hash kode pemulihan, serta mencatat audit `auth.2fa_disable`. |

| Field             | Detail                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/auth/2fa/recovery-regenerate`                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                         |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                               |
| Query Params      | Tidak ada                                                                                                                            |
| Request Body      | `password` (string, opsional) atau `code` (string OTP 6 digit, opsional — salah satu wajib valid)                                    |
| Response          | HTTP 200 `{"ok": true, "recovery_codes": ["XXXX-XXXX", ...], "recovery_remaining": 8, "message": "..."}`                             |
| Notes             | Menerbitkan 8 kode pemulihan 2FA baru (menggantikan dan membatalkan seluruh kode lama) dan mencatat audit `auth.2fa_recovery_regen`. |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/auth/passkeys`                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "passkeys": [{"id": 1, "name": "Windows · Chrome", "transports": "internal,hybrid", "created_at": 179..., "last_used_at": 179...}]}` |
| Notes             | Mengembalikan daftar perangkat Passkey/WebAuthn terdaftar milik pengguna aktif.                                                                             |

| Field             | Detail                                                                                                                                                                 |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/passkey/register/begin`, `POST /api/auth/passkey/register/finish`                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                              |
| Request Body      | `begin`: kosong; `finish`: `session_id` (string), `name` (string label perangkat), `credential` (objek attestation WebAuthn JSON)                                      |
| Response          | `begin`: HTTP 200 `{"ok": true, "session_id": "...", "publicKey": {...}}`; `finish`: HTTP 200 `{"ok": true, "passkey": {...}, "message": "..."}`                       |
| Notes             | Mewajibkan akses domain HTTPS atau `localhost` (menolak IP mentah HTTP 400). Menyimpan kredensial ke tabel `user_passkeys` dan mencatat audit `auth.passkey_register`. |

| Field             | Detail                                                                                |
| ----------------- | ------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/auth/passkeys/{id}`                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                          |
| Headers           | `X-Panel-Request: 1`                                                                  |
| Query Params      | Tidak ada                                                                             |
| Request Body      | Tidak ada                                                                             |
| Response          | HTTP 200 `{"ok": true, "message": "Passkey berhasil dihapus"}`                        |
| Notes             | Menghapus satu Passkey milik pengguna aktif dan mencatat audit `auth.passkey_delete`. |

| Field             | Detail                                                                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/auth/passkey/login/begin`, `POST /api/auth/passkey/login/finish`                                                                                                                                        |
| Auth Required     | No (Publik — dilindungi rate limiter)                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                                                                          |
| Request Body      | `begin`: kosong; `finish`: `session_id` (string), `credential` (objek assertion WebAuthn JSON)                                                                                                                     |
| Response          | `begin`: HTTP 200 `{"ok": true, "session_id": "...", "publicKey": {...}}`; `finish`: HTTP 200 `{"ok": true, "user": {...}}` + Cookie `panel_session`                                                               |
| Notes             | Login discoverable tanpa kata sandi/2FA (mendukung Windows Hello PIN, QR HP hybrid, Touch ID/Face ID, USB key). Menolak `CloneWarning`, memperbarui sign counter, dan mencatat audit `auth.passkey_login_success`. |

| Field             | Detail                                                                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/auth/sessions`                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                   |
| Headers           | Tidak ada                                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                      |
| Request Body      | Tidak ada                                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "sessions": [{"id": "a1b2c3d4...", "ip": "...", "user_agent": "...", "created_at": 179..., "expires_at": 179..., "is_current": true}]}` |
| Notes             | Menampilkan daftar sesi aktif milik pengguna saat ini dengan prefix ID aman (16 karakter hash).                                                                |

| Field             | Detail                                                   |
| ----------------- | -------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/auth/sessions/{id}`                         |
| Auth Required     | Yes (Cookie `panel_session`)                             |
| Headers           | `X-Panel-Request: 1`                                     |
| Query Params      | Tidak ada                                                |
| Request Body      | Tidak ada                                                |
| Response          | HTTP 200 `{"ok": true, "message": "..."}`                |
| Notes             | Mencabut satu sesi perangkat berdasarkan prefix ID sesi. |

| Field             | Detail                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/auth/sessions/revoke-others`                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                     |
| Headers           | `X-Panel-Request: 1`                                                                             |
| Query Params      | Tidak ada                                                                                        |
| Request Body      | Tidak ada                                                                                        |
| Response          | HTTP 200 `{"ok": true, "revoked": 2, "message": "..."}`                                          |
| Notes             | Mencabut seluruh sesi perangkat lain milik pengguna sambil mempertahankan sesi browser saat ini. |

| Field             | Detail                                                                                                                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/settings/tls`                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                    |
| Headers           | Tidak ada                                                                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "tls": {"enabled": true, "self_signed": true, "subject": "...", "issuer": "...", "not_after": 182..., "days_remaining": 396, "fingerprint": "..."}, "client_ip": "..."}` |
| Notes             | Mengembalikan metadata X.509 sertifikat HTTPS panel yang sedang aktif dilayani listener.                                                                                                        |

| Field             | Detail                                                                                                                         |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/settings/tls/custom`                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                   |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                         |
| Query Params      | Tidak ada                                                                                                                      |
| Request Body      | `cert_pem` (string PEM, wajib), `key_pem` (string PEM, wajib)                                                                  |
| Response          | HTTP 200 `{"ok": true, "tls": {...}, "message": "..."}`; HTTP 400 pasangan sertifikat/kunci tidak cocok                        |
| Notes             | Memvalidasi pasangan kunci TLS, menyimpannya secara atomik, dan menerapkan sertifikat secara hot-reload tanpa restart layanan. |

| Field             | Detail                                                                                                    |
| ----------------- | --------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/settings/tls/self-signed`                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                              |
| Headers           | `X-Panel-Request: 1`                                                                                      |
| Query Params      | Tidak ada                                                                                                 |
| Request Body      | Tidak ada                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "tls": {...}, "message": "..."}`                                                   |
| Notes             | Membuat ulang sertifikat self-signed ECDSA P-256 baru (397 hari) dan memuat ulang `certManager` seketika. |

| Field             | Detail                                                                                                                                                                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/settings/system`                                                                                                                                                                                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "system": {"hostname": "...", "os_pretty": "Ubuntu 24.04...", "kernel": "6.8.0...", "go_version": "go1.26.0", "cpu_cores": 4, "uptime_sec": 86400, "version": "0.7.0", "db_path": "...", "db_size_bytes": 102400, "timezone": "Asia/Jakarta", "tz_abbr": "WIB"}, "timezones": [...]}` |
| Notes             | Membaca informasi lingkungan host nyata dari `/etc/os-release`, `/proc/sys/kernel/osrelease`, `/proc/uptime`, ukuran file SQLite aktual, serta daftar timezone umum.                                                                                                                                         |

| Field             | Detail                                                                                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/settings/system/hostname`, `POST /api/settings/system/timezone`, `POST /api/settings/system/restart`                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                    |
| Request Body      | `hostname` (string RFC1123) / `timezone` (string IANA `Area/City`) / kosong untuk restart                                                                                    |
| Response          | HTTP 200 `{"ok": true, "message": "..."}`                                                                                                                                    |
| Notes             | Menjalankan `hostnamectl set-hostname`, `timedatectl set-timezone`, atau restart daemon `fikpanel.service` secara detached (`systemd-run --no-block` dengan jeda 1,5 detik). |

| Field             | Detail                                                                                                                                                   |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/settings/updater/status`, `GET /api/settings/updater/check`, `POST /api/settings/updater/run`, `POST /api/settings/updater/autoupdate`         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                             |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk `POST`)                                                                                    |
| Query Params      | `check`: `force=1` (opsional, melewati cache versi 2 menit)                                                                                              |
| Request Body      | `run`: `{"target": "latest"}`; `autoupdate`: `{"enabled": true}`                                                                                         |
| Response          | HTTP 200 status auto-update timer & log terakhir / hasil cek rilis GitHub (`latest_tag`, `update_available`, `release_url`) / konfirmasi eksekusi update |
| Notes             | Antarmuka API resmi untuk Update Center GUI (`internal/updater`: SHA-256 verified + rollback + resolusi tag tahan rate-limit via redirect `/releases/latest` -> Atom feed -> API + cache 2 menit). |

| Field             | Detail                                                                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/webhooks/{id}`, `POST /api/webhooks/{id}/test`                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                                                   |
| Request Body      | `PUT`: `name`, `channel` (`telegram`/`discord`/`generic`), `webhook_url` (mendukung skema `tg://<token>/<chat_id>`), `notify_on_high_cpu`, `notify_on_high_ram`, `notify_on_backup`, `notify_on_ssl_expiry`; `test`: kosong |
| Response          | HTTP 200 `{"ok": true, "message": "..."}`                                                                                                                                                                                   |
| Notes             | Memperbarui konfigurasi webhook atau mengirim pesan uji coba langsung (Telegram Bot API, Discord Embed, atau Custom JSON POST) dan melaporkan HTTP status respons secara real-time.                                         |

| Field             | Detail                                                                                                                                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/settings/backup/db`, `GET /api/settings/config/export`, `POST /api/settings/config/import`                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`; **`backup/db` wajib Step-Up Vault Unlocked**)                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk `POST import`)                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                                               |
| Request Body      | `import`: JSON profil hasil ekspor (`preferences`, `terminal_commands`, `webhooks`)                                                                                                                                                                     |
| Response          | `backup/db`: attachment `.db` atomik (`VACUUM INTO`, ditulis ke direktori sementara privat `0700`/`0600`) atau HTTP `423 Locked` jika Vault terkunci; `config/export`: attachment `.json` (`webhooks_redacted: true` dengan `webhook_url` kosong selama Vault terkunci; URL penuh hanya disertakan saat Vault terbuka); `config/import`: HTTP 200 ringkasan jumlah item yang diimpor |
| Notes             | Seluruh kolom rahasia SQLite (termasuk `system_webhooks.webhook_url`) dienkripsi AES-256-GCM memakai master key eksternal `.panel.key` (`0600`) dan kredensial terminal memakai `.terminal.key` (`0600`) di luar berkas SQLite. Ekspor JSON secara sengaja tidak menyertakan kata sandi, hash 2FA, sesi, ataupun kunci privat SSH/SSL demi keamanan migrasi antar-server. |

---

### 1.19 Uptime & SSL Monitor serta Public Status Page

| Field             | Detail                                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/uptime/monitors`                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                          |
| Headers           | Tidak ada                                                                                                                                                             |
| Query Params      | Tidak ada                                                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "monitors": [{... , "uptime_24h_pct": 100, "avg_latency_ms": 42, "ssl_days_remaining": 68, "recent_checks": [...]}], "status_url": "/status"}` |
| Notes             | Mengembalikan seluruh monitor uptime terdaftar beserta 30 titik heartbeat kronologis terakhir dan statistik uptime 24 jam.                                            |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/uptime/monitors`                                                                                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                 |
| Request Body      | `name` (string, wajib), `target` (string URL atau `host:port`, wajib), `monitor_type` (`http` / `tcp`), `interval_sec` (30–3600, default 60), `timeout_sec` (2–30, default 10), `expected_status` (0 = 2xx–3xx atau kode HTTP spesifik), `keyword` (string, opsional), `notify_webhook` (bool), `public_visible` (bool), `enabled` (bool) |
| Response          | HTTP 201 `{"ok": true, "monitor": {...}, "message": "..."}`                                                                                                                                                                                                                                                                               |
| Notes             | Menambahkan target baru ke SQLite dan langsung menjalankan pemeriksaan perdana secara asinkron jika `enabled: true`.                                                                                                                                                                                                                      |

| Field             | Detail                                                                                                                                                                   |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `PUT /api/uptime/monitors/{id}`                                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                             |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                                |
| Request Body      | Field konfigurasi monitor (`name`, `target`, `monitor_type`, `interval_sec`, `timeout_sec`, `expected_status`, `keyword`, `notify_webhook`, `public_visible`, `enabled`) |
| Response          | HTTP 200 `{"ok": true, "monitor": {...}, "message": "..."}`                                                                                                              |
| Notes             | Memperbarui konfigurasi atau menjeda/mengaktifkan kembali monitor tanpa menghapus histori heartbeat.                                                                     |

| Field             | Detail                                                                       |
| ----------------- | ---------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/uptime/monitors/{id}`                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                 |
| Headers           | `X-Panel-Request: 1`                                                         |
| Query Params      | Tidak ada                                                                    |
| Request Body      | Tidak ada                                                                    |
| Response          | HTTP 200 `{"ok": true, "message": "Monitor dihapus"}`                        |
| Notes             | Menghapus monitor beserta seluruh histori pemeriksaan (`ON DELETE CASCADE`). |

| Field             | Detail                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/uptime/monitors/{id}/check`                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                        |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                                                           |
| Request Body      | Tidak ada                                                                                                                                                                           |
| Response          | HTTP 200 `{"ok": true, "outcome": {"Status": "up", "Code": 200, "LatencyMs": 15, "SSLDays": 72}, "monitor": {...}}`                                                                 |
| Notes             | Menjalankan pemeriksaan probe HTTP/TCP/SSL secara langsung, mencatat hasil ke `uptime_checks` serta log insiden `monitor_alerts`, dan memicu webhook bila terjadi perubahan status. |

| Field             | Detail                                                                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/uptime/monitors/{id}/history`                                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                        |
| Headers           | Tidak ada                                                                                                                                                                                                                           |
| Query Params      | `limit` (int, default `120`, maks `200`)                                                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                                                                                           |
| Response          | HTTP 200 `{"ok": true, "detail": {"monitor": {...}, "checks": [...], "uptime_24h_pct": 100, "uptime_7d_pct": 99.95, "min_latency_ms": 14, "avg_latency_ms": 38, "p95_latency_ms": 84, "max_latency_ms": 112, "down_count_24h": 0}}` |
| Notes             | Menyajikan riwayat panjang pemeriksaan beserta kalkulasi persentil latensi (Min/Avg/P95/Max) dan rasio SLA 24 jam serta 7 hari untuk modal detail latensi.                                                                          |

| Field             | Detail                                                                                                                       |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/uptime/check-all`                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                 |
| Headers           | `X-Panel-Request: 1`                                                                                                         |
| Query Params      | Tidak ada                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "checked": 5, "monitors": [...], "message": "5 monitor selesai diperiksa"}`                           |
| Notes             | Menjalankan pemeriksaan paralel (maks 6 worker) pada seluruh monitor aktif secara serentak dan mengembalikan status terkini. |

| Field             | Detail                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/uptime/import-sites`                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                               |
| Headers           | `X-Panel-Request: 1`                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "added": 3, "message": "3 situs berhasil ditambahkan ke Uptime Monitor"}`                                                           |
| Notes             | Mengimpor 1-klik seluruh situs aktif di tabel `sites` FikPanel yang belum terdaftar di Uptime Monitor (otomatis mendeteksi skema `https://` vs `http://`). |

| Field             | Detail                                                                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/status/public`                                                                                                                                                                  |
| Auth Required     | No (Publik — dikecualikan dari IP Allowlist)                                                                                                                                              |
| Headers           | Tidak ada                                                                                                                                                                                 |
| Query Params      | Tidak ada                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "brand_name": "FikPanel", "overall_status": "operational", "overall_uptime_pct": 100, "down_count": 0, "total_count": 3, "updated_at": 179..., "monitors": [...]}` |
| Notes             | Feed JSON publik untuk monitor berstatus `enabled = 1` dan `public_visible = 1` tanpa mengekspos target internal/error sensitif.                                                          |

| Field             | Detail                                                                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /status`                                                                                                                                                                        |
| Auth Required     | No (Publik — dikecualikan dari IP Allowlist)                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                                            |
| Response          | HTTP 200 `text/html; charset=utf-8` (halaman HTML mandiri bertema gelap dengan meta auto-refresh 30 detik dan strip 30-heartbeat)                                                    |
| Notes             | Halaman status publik mandiri bergaya statuspage yang menampilkan nama brand white-label panel, status agregat (`operational`/`degraded`/`outage`), sisa SSL, dan riwayat heartbeat. |

---

### 1.20 Built-in MCP Server (Google Antigravity) & Token Akses API

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /mcp`, `GET /mcp`, `DELETE /mcp`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| Auth Required     | Yes (Header `Authorization: Bearer fkp_<token>` atau `X-API-Key` + `IPAllowlistMiddleware`)                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| Headers           | `Authorization: Bearer fkp_...`, `Content-Type: application/json`, `Accept: application/json, text/event-stream`, `Mcp-Session-Id` (terikat ke ID token & scope via `auth.TokenInfo`)                                                                                                                                                                                                                                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| Request Body      | JSON-RPC 2.0 MCP Streamable HTTP (`initialize`, `tools/list`, `tools/call`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| Response          | HTTP 200 JSON / SSE Streamable HTTP sesuai spesifikasi MCP 2025-03-26; HTTP 401 bila token tidak valid/dicabut atau sesi tidak cocok token/scope; HTTP 429 rate-limit terpisah khusus MCP                                                                                                                                                                                                                                                                                                                                                   |
| Notes             | Mengekspos **18 tools Read-Only** + 2 prompts untuk scope `readonly`, dan **+8 tools Operator** + prompt `deploy_and_verify` untuk scope `operator`. `read_site_app_log` hanya mengizinkan berkas `.log` reguler di `storage/logs/` atau `logs/`, `restart_pm2_process` terverifikasi terhadap proses aktif, `list_docker_containers` & `list_cron_jobs` disensor melalui `ai.RedactSecrets`, `git_pull_site` dijalankan sebagai `www-data` tanpa menulis PAT ke disk, dan seluruh panggilan tercatat ke `audit_log` dengan `actor = "ai"`. |

| Field             | Detail                                                                                                                                     |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/mcp/tokens`                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                               |
| Headers           | Tidak ada                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "endpoint": "/mcp", "transport": "streamable-http", "protocol": "MCP 2025-03-26", "tokens": [...], "tools": [...]}` |
| Notes             | Mengembalikan daftar token MCP terdaftar (hanya prefix aman, tanpa nilai rahasia) beserta katalog 14 tools MCP.                            |

| Field             | Detail                                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/mcp/tokens`                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                              |
| Query Params      | Tidak ada                                                                                                           |
| Request Body      | `name` (string, wajib), `scope` (`readonly` atau `operator`)                                                        |
| Response          | HTTP 201 `{"ok": true, "token": "fkp_...", "item": {...}, "message": "..."}`                                        |
| Notes             | Menerbitkan token 256-bit baru (`token` mentah hanya dikembalikan satu kali) dan mencatat audit `mcp.token_create`. |

| Field             | Detail                                                                                        |
| ----------------- | --------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/mcp/tokens/{id}`                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                        |
| Query Params      | Tidak ada                                                                                     |
| Request Body      | `name` (string), `scope` (`readonly`/`operator`), `enabled` (bool)                            |
| Response          | HTTP 200 `{"ok": true, "message": "Token MCP diperbarui"}`                                    |
| Notes             | Mengubah nama, menurunkan/menaikkan scope, atau menjeda sementara token MCP secara real-time. |

| Field             | Detail                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------- |
| Method + Endpoint | `DELETE /api/mcp/tokens/{id}`                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                            |
| Headers           | `X-Panel-Request: 1`                                                                    |
| Query Params      | Tidak ada                                                                               |
| Request Body      | Tidak ada                                                                               |
| Response          | HTTP 200 `{"ok": true, "message": "Token MCP berhasil dicabut"}`                        |
| Notes             | Menghapus token permanen dari SQLite sehingga sesi MCP aktif langsung ditolak HTTP 401. |

---

### 1.21 ACME DNS-01 Wildcard SSL (`go-acme/lego`) & Auto-SSL Panel Hot-Reload

| Field             | Detail                                                                                                                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/ssl/dns-providers`                                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                                                                            |
| Request Body      | Tidak ada                                                                                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "providers": [{"id": "cloudflare", "name": "Cloudflare DNS", "configured": true, "source": "cloudflare_hub", "fields": [...]}]}`                                                                              |
| Notes             | Mengembalikan 5 provider DNS-01 ringan (`cloudflare`, `digitalocean`, `porkbun`, `namecheap`, `duckdns`) beserta status apakah kredensial sudah tersimpan (`saved`) atau terdeteksi otomatis dari Cloudflare Hub (`cloudflare_hub`). |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/ssl/dns-providers/{provider}`                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                      |
| Query Params      | Path param `{provider}` (`cloudflare`, `digitalocean`, `porkbun`, `namecheap`, `duckdns`)                                                                   |
| Request Body      | `credentials` (object `map[string]string`, wajib minimal 1 kunci non-kosong sesuai spesifikasi provider)                                                    |
| Response          | HTTP 200 `{"ok": true, "providers": [...], "message": "Kredensial DNS-01 ... berhasil disimpan"}`                                                           |
| Notes             | Menyimpan kredensial API DNS provider ke tabel SQLite `acme_dns_providers` untuk penerbitan & auto-renew DNS-01 dan mencatat audit `ssl.dns_provider_save`. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                              |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/ssl` _(diperluas untuk DNS-01 Wildcard)_                                                                                                                                                                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                              |
| Query Params      | Path param `{id}` (ID situs)                                                                                                                                                                                                                                                                                                                        |
| Request Body      | `enabled` (bool), `force_https` (bool), `hsts` (bool), `issue` (bool), `skip_dns` (bool), `cloudflare` (bool), `challenge_type` (`"http01"` default / `"dns01"`), `dns_provider` (string, mis. `"cloudflare"`), `include_wildcard` (bool, otomatis tambah `"*.<domain>"`), `dns_credentials` (opsional `map[string]string` yang sekaligus disimpan) |
| Response          | HTTP 200 `{"ok": true, "issuing": true, ...}`                                                                                                                                                                                                                                                                                                       |
| Notes             | Ketika `challenge_type: "dns01"`, pengecekan A-record HTTP-01 dilewati dan penerbitan dijalankan asinkron via `go-acme/lego v4` (timeout 4 menit) dengan resolver propagasi `1.1.1.1:53` & `8.8.8.8:53`. Metode dan provider disimpan ke tabel `certificates` agar auto-renew berkala tetap menggunakan DNS-01.                                     |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/settings/tls/acme`                                                                                                                                                                                                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                 |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                       |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                    |
| Request Body      | `domain` (string FQDN panel, wajib, bukan IP/localhost), `dns_provider` (string, default `"cloudflare"`), `include_wildcard` (bool, opsional), `credentials` (opsional `map[string]string`)                                                                                                                                                  |
| Response          | HTTP 200 `{"ok": true, "tls": {...}, "acme_domain": "...", "acme_provider": "...", "domains": [...], "not_after": 1790000000, "message": "..."}`                                                                                                                                                                                             |
| Notes             | Menerbitkan sertifikat Let's Encrypt ECDSA P-256 melalui DNS-01 (tanpa membuka port 80) lalu langsung memasang & melakukan _hot-reload_ sertifikat HTTPS panel (`panel.crt`/`panel.key`) tanpa restart layanan `fikpanel.service`. Menonaktifkan `WriteDeadline` selama propagasi DNS (maks 4 menit) dan mencatat audit `settings.tls_acme`. |

---

### 1.22 Hardening Auto-Deploy Laravel/Filament, Webhook Push-to-Deploy & Rollback

| Field             | Detail                                                                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/sites/{id}/deploy`                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                         |
| Headers           | Tidak ada                                                                                                                                                                            |
| Query Params      | Path param `{id}` (ID situs)                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                                            |
| Response          | HTTP 200 `{"ok": true, "config": {...}, "webhook_url": "https://.../api/webhooks/git/1/<secret>", "php_binary": "/usr/bin/php8.3", "scheduler_enabled": true, "deployments": [...]}` |
| Notes             | Menginisialisasi otomatis secret webhook 256-bit bila belum ada, mendeteksi status Laravel/Filament & Cron Scheduler, serta mengembalikan 20 riwayat deploy terbaru.                 |

| Field             | Detail                                                                                                                                                            |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/sites/{id}/deploy/config`                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                      |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                            |
| Query Params      | Path param `{id}`                                                                                                                                                 |
| Request Body      | `webhook_enabled` (bool), `auto_optimize` (bool), `maintenance_mode` (bool), `rebuild_assets` (bool), `branch` (string opsional), `rotate_secret` (bool opsional) |
| Response          | HTTP 200 `{"ok": true, "config": {...}, "webhook_url": "...", "message": "..."}`                                                                                  |
| Notes             | Mengatur opsi pipeline auto-deploy dan rotasi secret webhook 256-bit secara instan.                                                                               |

| Field             | Detail                                                                                                                                                                     |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/webhooks/git/{id}/{secret}`                                                                                                                                     |
| Auth Required     | No (Public webhook; autentikasi constant-time 256-bit URL secret + HMAC `X-Hub-Signature-256` GitHub / `X-Gitlab-Token` GitLab)                                            |
| Headers           | `X-GitHub-Event`, `X-Hub-Signature-256` (opsional), `X-Gitlab-Token` (opsional)                                                                                            |
| Query Params      | Path param `{id}` & `{secret}`                                                                                                                                             |
| Request Body      | Payload JSON push event GitHub/GitLab                                                                                                                                      |
| Response          | HTTP 200 `pong` (event `ping`) / `skipped` (branch tidak cocok); HTTP 202 `{"ok": true, "queued": true, ...}` (deploy berjalan di latar belakang)                          |
| Notes             | Dikecualikan dari `CSRFMiddleware` & `IPAllowlistMiddleware`; menolak 403 bila webhook nonaktif dan 401 bila secret/HMAC tidak valid; memakai per-site mutex anti-overlap. |

| Field             | Detail                                                                                                                                                                                                                     |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/deploy/rollback`                                                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                               |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                     |
| Query Params      | Path param `{id}`                                                                                                                                                                                                          |
| Request Body      | `commit` (string hash hex 6–40 karakter, wajib), `run_composer` (bool, default `true`)                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "old_commit": "...", "new_commit": "...", "output": "...", "message": "..."}`                                                                                                                       |
| Notes             | Mengembalikan repositori ke commit target (`git reset --hard`) dalam mode maintenance aman dengan cadangan `.env` (`0640`), optimasi ulang Laravel/Filament, reload PHP-FPM, dan pencatatan riwayat `trigger: "rollback"`. |

| Field             | Detail                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/laravel/scheduler`                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                      |
| Query Params      | Path param `{id}`                                                                                                                           |
| Request Body      | `enabled` (bool, wajib)                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "scheduler_enabled": true, "scheduler_cron_id": 5, "message": "..."}`                                                |
| Notes             | Mendaftarkan atau menonaktifkan cron `* * * * * cd "<projectDir>" && <phpBin> artisan schedule:run >> /dev/null 2>&1` di tabel `cron_jobs`. |

| Field             | Detail                                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/cron/system`                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                            |
| Headers           | Tidak ada                                                                                                                                               |
| Query Params      | Tidak ada                                                                                                                                               |
| Request Body      | Tidak ada                                                                                                                                               |
| Response          | HTTP 200 `{"ok": true, "entries": [{"source": "cron.d", "file": "/etc/cron.d/certbot", "schedule": "0 */12 * * *", "user": "root", "command": "..."}]}` |
| Notes             | Memindai secara hanya-baca crontab OS (`crontab -l`, `/etc/crontab`, dan `/etc/cron.d/*`) pada host Linux.                                              |

| Field             | Detail                                                                                                                                                                      |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/cron/jobs/{id}/stop`                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                        |
| Query Params      | Path param `{id}` (ID tugas cron)                                                                                                                                           |
| Request Body      | Tidak ada                                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "id": 1, "message": "Sinyal henti telah dikirim ke seluruh grup proses tugas cron"}`; HTTP 409 bila tugas sedang tidak berjalan                      |
| Notes             | Membatalkan konteks tugas dan mengirim `SIGKILL` ke seluruh process group (`-pid`) agar tidak menyisakan subproses orphan; mencatat status `stopped` dan audit `cron.stop`. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `DELETE /api/cron/jobs/{id}/logs`                                                                                                                                                                                                                                                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                           |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                                                                   |
| Query Params      | Path param `{id}` (ID tugas cron)                                                                                                                                                                                                                                                                                                                                                                      |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                              |
| Response          | HTTP 200 `{"ok": true, "message": "Riwayat eksekusi database berhasil dibersihkan"}`                                                                                                                                                                                                                                                                                                                   |
| Notes             | Menghapus seluruh riwayat eksekusi SQLite (`cron_logs`) milik tugas terkait. Pembuatan/pembaruan tugas (`POST`/`PUT /api/cron/jobs`) kini mendukung `working_dir`, `notify_on_fail`, validasi penuh 5-field/`@macro`, blokir perintah berbahaya, whitelist prefix `log_file`, serta `POST /api/cron/jobs/{id}/run` berjalan _detached_ (HTTP 200 selesai cepat / HTTP 202 berjalan di latar belakang). |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/backup`                                                                                                                                                                                                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                 |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                         |
| Query Params      | Path param `{id}` (ID situs)                                                                                                                                                                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "domain": "example.com", "file_name": "example.com-20261124-142000.tar.gz", "path": "/var/backups/fikpanel/...", "size_bytes": 4521984, "db_included": true, "backup_count": 1, "message": "..."}`; HTTP 400 bila direktori proyek tidak ditemukan                                                                    |
| Notes             | Membuat arsip cadangan `.tar.gz` proyek situs secara langsung ke `/var/backups/fikpanel/` (mengecualikan `node_modules`, `.cache`, `storage/framework/cache`, `storage/framework/views`), menyertakan dump MySQL bila `.env` proyek memuat `DB_DATABASE`, menonaktifkan `WriteDeadline` (timeout 3 menit), dan mencatat audit `site.backup`. |

| Field             | Detail                                                                                                                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/laravel/optimize`                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                   |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                           |
| Query Params      | Path param `{id}`                                                                                                                                                                              |
| Request Body      | Tidak ada                                                                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "output": "...", "message": "Cache produksi Laravel & Filament berhasil dioptimasi"}`                                                                                   |
| Notes             | Menjalankan 1-klik `optimize:clear`, `storage:link`, `filament:assets`, `optimize` (fallback `config:cache + view:cache`), `filament:optimize`, perbaikan izin `www-data`, dan reload PHP-FPM. |

---

### 1.23 Web Application Firewall (WAF), CVE Threat Intel, Virtual Patch & Auto-Ban

| Field             | Detail                                                                                                                                                                                                                                |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/waf/attach-vhosts`                                                                                                                                                                                                         |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                          |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                                  |
| Query Params      | Tidak ada                                                                                                                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "modified": 3, "enforcement": {...}, "message": "Berhasil memasang aturan WAF ke 3 berkas vhost Nginx"}`                                                                                                       |
| Notes             | Menyisipkan directive `include <waf-rules.conf>;` ke seluruh berkas virtual host Nginx yang belum terproteksi, memvalidasi dengan `nginx -t` (rollback otomatis bila gagal), me-reload Nginx, dan mencatat audit `waf.attach_vhosts`. |

| Field             | Detail                                                                                                                                                                                                                                                       |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/waf/cve`                                                                                                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                                                                    |
| Query Params      | `refresh` (string, opsional: `1` / `true` untuk menarik ulang feed live dari CISA KEV & GitHub Security Advisories)                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "report": {"last_fetched_at": 1795668000, "sources_status": {...}, "installed_stack": [...], "total_count": 25, "kev_count": 12, "host_matched_count": 6, "active_patches_count": 2, "advisories": [...], "virtual_patches": [...]}}` |
| Notes             | Mengembalikan berita CVE yang dikorelasikan terhadap stack runtime/framework terpasang di host (`affected`, `installed_stack`, `global`) dengan cache SQLite 6 jam (`waf_cve_cache`) dan fallback katalog kritis saat offline.                               |

| Field             | Detail                                                                                                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/virtual-patches`                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                             |
| Headers           | Tidak ada                                                                                                                                |
| Query Params      | Tidak ada                                                                                                                                |
| Request Body      | Tidak ada                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "patches": [{"id": "vp-php-cgi-2024-4577", "cve_ids": ["CVE-2024-4577"], "title": "...", "enabled": true, ...}]}` |
| Notes             | Menampilkan 10 paket Virtual Patch CVE bawaan beserta status aktif dan payload uji referensinya.                                         |

| Field             | Detail                                                                                                                                                                                                  |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/waf/virtual-patches/{id}`                                                                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                  |
| Query Params      | Path param `{id}` (mis. `vp-php-cgi-2024-4577`, `vp-react2shell-2025-55182`, `vp-nextjs-2025-29927`)                                                                                                    |
| Request Body      | `enabled` (bool, wajib)                                                                                                                                                                                 |
| Response          | HTTP 200 `{"ok": true, "patch_id": "...", "enabled": true, "enforcement": {...}, "message": "..."}`                                                                                                     |
| Notes             | Menyimpan status patch pada `waf_virtual_patches`, langsung menulis ulang `waf-rules.conf` + reload Nginx, dan mencatat audit `waf.virtual_patch`. Mengembalikan HTTP 400 bila ID patch tidak dikenali. |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/waf/autoban`                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "autoban": {"enabled": false, "threshold": 5, "window_minutes": 10, "ban_minutes": 60, "sync_ufw": false, "exclude_private": true}}` |
| Notes             | Mengambil konfigurasi Auto-Ban IP penyerang berulang dari pengaturan `waf.autoban_config`.                                                                  |

| Field             | Detail                                                                                                                                                |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/waf/autoban`                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                          |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                |
| Query Params      | Tidak ada                                                                                                                                             |
| Request Body      | `enabled` (bool), `threshold` (int, 2–500), `window_minutes` (int, 1–1440), `ban_minutes` (int, 5–43200), `sync_ufw` (bool), `exclude_private` (bool) |
| Response          | HTTP 200 `{"ok": true, "autoban": {...}, "message": "Konfigurasi Auto-Ban WAF berhasil disimpan"}`                                                    |
| Notes             | Memvalidasi batas aman nilai Auto-Ban, menyimpannya ke SQLite, dan mencatat audit `waf.autoban_update`.                                               |

| Field             | Detail                                                                                                                                                                                      |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/waf/test-payload`                                                                                                                                                                |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                   |
| Request Body      | `method` (string, default `GET`), `path` (string), `user_agent` (string), `client_ip` (string), `site_name` (string opsional), `headers` (object `map[string]string` opsional)              |
| Response          | HTTP 200 `{"ok": true, "result": {"blocked": true, "attack_type": "CVE Virtual Patch (CVE-2024-4577)", "action": "block", "rule_name": "...", "matched_patch_id": "vp-php-cgi-2024-4577"}}` |
| Notes             | Mensimulasikan permintaan HTTP terhadap kebijakan WAF aktif, daftar putih/hitam, Virtual Patch aktif, dan signature OWASP tanpa mengubah log atau memblokir IP nyata.                       |

---

### 1.24 App Store, Stack Bundles 1-Klik, Kontrol Layanan & Inspektor Paket APT

| Field             | Detail                                                                                                                                                                                                                                                              |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/appstore/catalog` _(diperluas)_                                                                                                                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                        |
| Headers           | Tidak ada                                                                                                                                                                                                                                                           |
| Query Params      | `refresh` (string, opsional: `1`/`true` untuk memindai ulang host tanpa cache 10 detik)                                                                                                                                                                             |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                           |
| Response          | HTTP 200 `{"ok": true, "apps": [{"id": "nginx", "version": "1.24.0", "installed_version": "1.24.0", "candidate_version": "1.26.2", "update_available": true, "disk_size_kb": 1840, "service_unit": "nginx", "manager_route": "#/website", "critical": true, ...}]}` |
| Notes             | Memindai 27 software server kurasi menggunakan 1 batch `dpkg-query`, 1 batch `systemctl is-active`, cache `apt list --upgradable`, dan fallback deteksi biner/socket.                                                                                               |

| Field             | Detail                                                                                                                                                                                                                                       |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/appstore/bundles`                                                                                                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                 |
| Headers           | Tidak ada                                                                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                                                                    |
| Response          | HTTP 200 `{"ok": true, "bundles": [{"id": "bundle-laravel", "name": "Laravel & Filament Production", "installed_count": 4, "total_count": 7, "missing_app_ids": ["redis", "composer", "supervisor"], "ready": false, "components": [...]}]}` |
| Notes             | Mengembalikan 5 Stack Bundles 1-klik beserta status komponen terpasang di host saat ini.                                                                                                                                                     |

| Field             | Detail                                                                                                                                                                             |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/bundles/{id}/install`                                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                       |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                               |
| Query Params      | Path param `{id}` (`bundle-laravel`, `bundle-nextjs`, `bundle-golang`, `bundle-wordpress`, `bundle-devops`)                                                                        |
| Request Body      | Tidak ada                                                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "task_id": "bundle:bundle-laravel", "message": "Instalasi Stack Bundle telah dijadwalkan di background"}`                                                   |
| Notes             | Hanya memasang komponen bundel yang belum terpasang dalam satu transaksi `apt-get install` live streaming di belakang antrean mutex APT; mencatat audit `appstore.bundle_install`. |

| Field             | Detail                                                                                                                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/upgrade/{id}`                                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                  |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                          |
| Query Params      | Path param `{id}` (ID katalog atau `pkg:<nama-paket-debian>`)                                                                                                                                                                 |
| Request Body      | Tidak ada                                                                                                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "task_id": "upgrade:nginx", "message": "Pembaruan paket telah dijadwalkan di background"}`                                                                                                             |
| Notes             | Menjalankan `apt-get install -y --only-upgrade -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold` secara live streaming dengan validasi ketat regex nama paket Debian; mencatat audit `appstore.upgrade`. |

| Field             | Detail                                                                                                                                                                          |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/apt-update`                                                                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                            |
| Query Params      | Tidak ada                                                                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "task_id": "sys:apt-update", "message": "Sinkronisasi indeks repositori APT dimulai"}`                                                                   |
| Notes             | Menjalankan `apt-get update` nyata secara asinkron dengan live log streaming dan menghapus cache status katalog/upgradable pasca selesai; mencatat audit `appstore.apt_update`. |

| Field             | Detail                                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/appstore/service/{id}/{action}`                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                          |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                  |
| Query Params      | Path param `{id}` (ID katalog ber-daemon), `{action}` (`start`, `stop`, `restart`, `reload`)                                                                          |
| Request Body      | Tidak ada                                                                                                                                                             |
| Response          | HTTP 200 `{"ok": true, "message": "Layanan nginx berhasil di-restart"}`                                                                                               |
| Notes             | Menjalankan kontrol unit systemd terkait secara langsung dengan allowlist aksi ketat dan invalidasi cache status katalog; mencatat audit `appstore.service_<action>`. |

| Field             | Detail                                                                                                                                                                                                                                                                          |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/appstore/inspect/{name}`                                                                                                                                                                                                                                              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                    |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                       |
| Query Params      | Path param `{name}` (ID katalog atau nama paket Debian)                                                                                                                                                                                                                         |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "detail": {"name": "nginx", "installed": true, "installed_version": "1.24.0", "candidate_version": "1.26.2", "update_available": true, "section": "web", "installed_size_kb": 1840, "download_size": "520 KB", "depends": "...", "description": "..."}}` |
| Notes             | Menggabungkan hasil `dpkg-query` dan `apt-cache show` dengan validasi regex nama paket Debian.                                                                                                                                                                                  |

| Field             | Detail                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/appstore/upgradable` & `GET /api/appstore/tasks`                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                           |
| Headers           | Tidak ada                                                                                                                                              |
| Query Params      | `refresh=1` (opsional pada `/upgradable`)                                                                                                              |
| Request Body      | Tidak ada                                                                                                                                              |
| Response          | HTTP 200 `{"ok": true, "packages": [...]}` / `{"ok": true, "tasks": [{"app_id": "...", "action": "install", "status": "running", "started_at": ...}]}` |
| Notes             | Menyajikan daftar paket APT yang memiliki versi lebih baru serta antrean/riwayat maksimal 30 tugas App Store terbaru.                                  |

---

### 1.25 Universal Auto-Deploy, Alokasi Port Bebas, Proses Aplikasi, Editor `.env` & Kesiapan Laravel/Filament

| Field             | Detail                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/sites/next-port`                                                                                                                                                                       |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                     |
| Headers           | Tidak ada                                                                                                                                                                                        |
| Query Params      | `kind` (string, opsional: `node`, `go`, `python`, `proxy`; default `node`)                                                                                                                       |
| Request Body      | Tidak ada                                                                                                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "kind": "node", "port": 3100, "upstream": "http://127.0.0.1:3100"}`                                                                                                       |
| Notes             | Memilih port TCP lokal yang bebas di tabel `sites` sekaligus diverifikasi dengan `net.Listen` (`3100–3999` Node, `8100–8499` Go, `8500–8999` Python) untuk mencegah bentrok port antar aplikasi. |

| Field             | Detail                                                                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/sites/{id}/env` & `PUT /api/sites/{id}/env`                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                     |
| Headers           | `PUT`: `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                    |
| Query Params      | Tidak ada                                                                                                                                                                                                                                        |
| Request Body      | `PUT`: `mode` (`structured` atau `raw`), `entries` (`[{key, value, secret}]`), `raw` (string), `apply_cache` (bool — jalankan `artisan optimize` atau restart PM2/systemd setelah simpan)                                                        |
| Response          | HTTP 200 `{"ok": true, "exists": true, "path": "/.../project/.env", "raw": "...", "entries": [{"key": "APP_ENV", "value": "production", "secret": false}], "message": "..."}`                                                                    |
| Notes             | Memvalidasi nama variabel (`^[A-Za-z_][A-Za-z0-9_]*$`), menyamarkan kunci rahasia secara default di UI (`PASS`/`SECRET`/`TOKEN`/`KEY`), menyimpan berkas dengan izin `0640` (`www-data:www-data` untuk PHP), dan mencatat audit `site.env.save`. |

| Field             | Detail                                                                                                                                                                                                                                                                                                                              |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --- | ------------------------------------------------------------ |
| Method + Endpoint | `POST /api/sites/{id}/process/action`                                                                                                                                                                                                                                                                                               |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                        |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                                                                                                              |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                           |
| Request Body      | `action` (string, wajib: `start`, `restart`, `stop`)                                                                                                                                                                                                                                                                                |
| Response          | HTTP 200 `{"ok": true, "manager": "systemd                                                                                                                                                                                                                                                                                          | pm2 | php-fpm", "unit": "...", "output": "...", "message": "..."}` |
| Notes             | Mengontrol daemon aplikasi terkelola (`fikpanel-app-<slug>.service` untuk Go/Python, PM2 dengan `cmd.Dir` proyek untuk Node.js, atau reload PHP-FPM + Queue Worker untuk PHP). Jika aplikasi Node/Go/Python belum memiliki service saat `start`/`restart`, engine otomatis melakukan bootstrap `ecosystem.config.cjs`/unit systemd. |

| Field             | Detail                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| Method + Endpoint | `GET /api/sites/{id}/process/logs`                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                |
| Headers           | Tidak ada                                                                                                                                                   |
| Query Params      | `target` (string, opsional: `app` atau `queue`; default `app`)                                                                                              |
| Request Body      | Tidak ada                                                                                                                                                   |
| Response          | HTTP 200 `{"ok": true, "source": "systemd:fikpanel-app-...                                                                                                  | pm2:...", "content": "..."}` |
| Notes             | Mengambil 120 baris log stdout/stderr terbaru dari `journalctl -u` (untuk Go, Python, dan Laravel Queue Worker) atau `pm2 logs --nostream` (untuk Node.js). |

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                             |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/sites/{id}/laravel/readiness`                                                                                                                                                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                       |
| Headers           | Tidak ada                                                                                                                                                                                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                                                                                                                                                                          |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                          |
| Response          | HTTP 200 `{"ok": true, "php_binary": "/usr/bin/php8.3", "extensions": [{"name": "intl", "installed": true, "required": true}], "missing_extensions": [], "storage_linked": true, "vendor_ready": true, "filament_user_ok": true, "app_env": "production", "app_debug": "false", "queue_worker_enabled": true, "scheduler_enabled": true, "redis_available": true}` |
| Notes             | Mengaudit kesiapan produksi proyek Laravel/Filament terhadap binary PHP-FPM situs (ekstensi `intl`/`bcmath`/`mbstring`/`xml`/`zip`/`pdo_mysql`/`curl`/`gd`, symlink storage, implementasi `FilamentUser`, status Queue Worker & Scheduler, serta konektivitas Redis).                                                                                              |

| Field             | Detail                                                                                                                                                                                                        |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/laravel/install-extensions`                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                  |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                          |
| Query Params      | Tidak ada                                                                                                                                                                                                     |
| Request Body      | Tidak ada                                                                                                                                                                                                     |
| Response          | HTTP 200 `{"ok": true, "installed": ["php8.3-intl", "php8.3-bcmath"], "output": "...", "message": "..."}`                                                                                                     |
| Notes             | Memasang seluruh ekstensi wajib Laravel/Filament yang belum terpasang sesuai versi PHP situs via `apt-get install -y` non-interaktif lalu me-reload `php<ver>-fpm`; mencatat audit `site.laravel.extensions`. |

| Field             | Detail                                                                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/sites/{id}/laravel/queue`                                                                                                                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                     |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                                           |
| Query Params      | Tidak ada                                                                                                                                                                                                                                        |
| Request Body      | `enabled` (bool), `tries` (int, default `3`, rentang 1–10), `timeout` (int, default `120`, rentang 1–600)                                                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "queue_worker_enabled": true, "queue_unit": "fikpanel-queue-<slug>.service", "message": "..."}`                                                                                                                           |
| Notes             | Membuat/menjalankan atau mencopot unit systemd `fikpanel-queue-<slug>.service` (`www-data`, `php<ver> artisan queue:work --sleep=3 --tries=3 --max-time=3600`); otomatis menerima sinyal `artisan queue:restart` setiap selesai deploy/rollback. |

---

### 1.26 Database Command Center, SQL Studio, Redis Live Console, RAM Tuner & Backup S3 SigV4

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/{engine}/sync`                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| Query Params      | Path param `{engine}` (`mysql`, `postgresql`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "discovered": 2, "updated": 6, "credentials_recovered": 4, "total_host": 8, "message": "..."}`                                                                                                                                                                                                                                                                                                                                                                                          |
| Notes             | Memindai skema fisik dari server host (`information_schema` / `pg_database`), otomatis memulihkan `username` & `password` plaintext yang masih kosong dari berkas `.env`/`wp-config.php`/`docker-compose.yml`/`/etc/phpmyadmin/config-db.php` proyek di server tanpa mengubah server DB, serta memperbarui ukuran disk aktual. Endpoint `PUT /api/databases/{engine}/{name}/password` juga mendukung field opsional `username` dan `vault_only: true` untuk mencatat kredensial eksisting ke vault panel saja. |

| Field             | Detail                                                                                                                                                                 |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/{engine}/root-password`                                                                                                                           |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                 |
| Query Params      | Path param `{engine}` (`mysql`, `postgresql`, `redis`)                                                                                                                 |
| Request Body      | `password` (string, wajib, minimal 6 karakter)                                                                                                                         |
| Response          | HTTP 200 `{"ok": true, "message": "Kata sandi root untuk mysql berhasil diperbarui di server"}`                                                                        |
| Notes             | Menerapkan pembaruan kata sandi administrator langsung ke daemon (`ALTER USER 'root'`, `ALTER USER postgres`, atau `redis-cli CONFIG SET requirepass` + `redis.conf`). |

| Field             | Detail                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `PUT /api/databases/{engine}/{name}/quota`                                                                      |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                          |
| Query Params      | Path param `{engine}`, `{name}`                                                                                 |
| Request Body      | `quota_mb` (int, `0` = tanpa batas)                                                                             |
| Response          | HTTP 200 `{"ok": true, "quota_mb": 500, "message": "..."}`                                                      |
| Notes             | Menyimpan batas kuota kapasitas per database secara persisten di tabel `settings` (`db_quota:<engine>:<name>`). |

| Field             | Detail                                                                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/databases/{engine}/{name}/dump` & `GET /api/databases/{engine}/{name}/backups`                                                                                                 |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                              |
| Headers           | `POST`: `X-Panel-Request: 1`                                                                                                                                                              |
| Query Params      | Path param `{engine}` (`mysql`, `postgresql`), `{name}`                                                                                                                                   |
| Request Body      | Tidak ada                                                                                                                                                                                 |
| Response          | `POST`: HTTP 200 `{"ok": true, "file_name": "db_mysql_app_20261126-120000.sql.gz", "size_bytes": 128400}`; `GET`: HTTP 200 `{"ok": true, "backups": [...]}`                               |
| Notes             | Mengekspor cadangan konsisten terkompresi gzip (`mysqldump --single-transaction --routines --triggers` / `pg_dump`) ke `/var/backups/fikpanel/` dan menghitung daftar arsip per database. |

| Field             | Detail                                                                                                                               |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `POST /api/databases/{engine}/{name}/restore`                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                         |
| Headers           | `X-Panel-Request: 1`, `Content-Type: application/json` atau `multipart/form-data`                                                    |
| Query Params      | Path param `{engine}`, `{name}`                                                                                                      |
| Request Body      | JSON `{"file_name": "db_...sql.gz"}` ATAU multipart field `file` (`.sql`/`.sql.gz`, maks 128 MB)                                     |
| Response          | HTTP 200 `{"ok": true, "message": "Berkas ... berhasil diimpor ke database ..."}`                                                    |
| Notes             | Melakukan dekompresi gzip murni Go secara aman tanpa shell injection lalu mengalirkan SQL langsung ke `mariadb`/`mysql` atau `psql`. |

| Field             | Detail                                                                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/backups/download` & `DELETE /api/databases/backups/file`                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                            |
| Headers           | `DELETE`: `X-Panel-Request: 1`                                                                                                          |
| Query Params      | `file` (string nama basename arsip `.sql`/`.sql.gz`/`.tar.gz`)                                                                          |
| Request Body      | Tidak ada                                                                                                                               |
| Response          | `GET`: binary attachment; `DELETE`: HTTP 200 `{"ok": true, "message": "..."}`                                                           |
| Notes             | Memvalidasi nama berkas secara ketat (`filepath.Base`, menolak `..`, `/`, `\`, dan ekstensi tidak sah) di dalam direktori backup panel. |

| Field             | Detail                                                                                                                                                                                                                         |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/databases/{engine}/{name}/tables`, `POST .../tables/optimize` & `POST .../query`                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                   |
| Headers           | `POST`: `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                                 |
| Query Params      | Path param `{engine}` (`mysql`, `postgresql`), `{name}`                                                                                                                                                                        |
| Request Body      | `optimize`: `{"table": ""}` (kosong = semua tabel); `query`: `{"query": "SELECT ..."}`                                                                                                                                         |
| Response          | `tables`: `{"ok": true, "tables": [{"name": "users", "engine": "InnoDB", "rows": 148, "size_bytes": 65536}]}`; `query`: `{"ok": true, "columns": [...], "rows": [[...]], "row_count": 50, "truncated": false, "time_ms": 4.2}` |
| Notes             | SQL Studio terautentikasi langsung ke database target (timeout 15 detik, batas aman 500 baris). Endpoint lama `/pma/api/tables` dan `/pma/api/query` dinonaktifkan (`HTTP 410`) demi keamanan.                                 |

| Field             | Detail                                                                                                                                                                                                     |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----- | ----- | ------- |
| Method + Endpoint | `GET /api/databases/{engine}/telemetry`, `GET .../processlist`, `POST .../processlist/{pid}/kill` & `POST .../tune`                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                               |
| Headers           | `POST`: `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                             |
| Query Params      | Path param `{engine}`, `{pid}`                                                                                                                                                                             |
| Request Body      | `tune`: `{"profile": "1gb"                                                                                                                                                                                 | "2gb" | "4gb" | "8gb"}` |
| Response          | `telemetry`: HTTP 200 `{"ok": true, "telemetry": {"uptime_sec": ..., "connections_active": ..., "cache_hit_pct": 99.4, "qps": 42.1, "slow_queries": 0}}`; `tune`: HTTP 200 `{"ok": true, "preset": {...}}` |
| Notes             | Menyediakan metrik real-time engine, penampil koneksi aktif + 1-klik Kill Query (`KILL <id>` / `pg_terminate_backend`), dan 1-klik RAM Tuner yang menulis drop-in config optimal lalu me-restart layanan.  |

| Field             | Detail                                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/redis/keys`, `GET .../redis/key`, `DELETE .../redis/key` & `POST /api/databases/redis/flush`                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                              |
| Headers           | `POST`/`DELETE`: `X-Panel-Request: 1`                                                                                                                                     |
| Query Params      | `db` (`0`–`15`), `pattern` (default `*`), `count` (maks `100`), `key` (nama kunci)                                                                                        |
| Request Body      | `flush`: `{"db": 0}`                                                                                                                                                      |
| Response          | `keys`: `{"ok": true, "db": 0, "keys": [{"key": "...", "type": "string", "ttl": 3540}]}`; `key`: `{"ok": true, "key": "...", "type": "...", "ttl": 3540, "value": "..."}` |
| Notes             | Menggunakan `redis-cli --scan` non-blocking serta pipeline batch `TYPE`/`TTL` untuk inspeksi aman pada server produksi.                                                   |

| Field             | Detail                                                                                                                                                                            |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/databases/{engine}/auto-backup` & `POST /api/databases/{engine}/auto-backup`                                                                                            |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                      |
| Headers           | `POST`: `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                    |
| Query Params      | Path param `{engine}`                                                                                                                                                             |
| Request Body      | `POST`: `{"enabled": true, "schedule": "0 2 * * *", "keep_days": 7}`                                                                                                              |
| Response          | HTTP 200 `{"ok": true, "enabled": true, "schedule": "0 2 * * *", "keep_days": 7, "cron_job_id": 4}`                                                                               |
| Notes             | Terintegrasi penuh dengan Cron Manager (`cron_jobs`) untuk menjalankan dump harian terkompresi seluruh database engine beserta pembersihan otomatis berkas melebihi masa retensi. |

| Field             | Detail                                                                                                                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/backups/records/{record_id}/download` & `DELETE /api/backups/records/{record_id}`                                                                                                                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                    |
| Headers           | `DELETE`: `X-Panel-Request: 1`                                                                                                                                                                                                                                  |
| Query Params      | Path param `{record_id}`                                                                                                                                                                                                                                        |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                       |
| Response          | `GET`: binary attachment; `DELETE`: HTTP 200 `{"ok": true, "message": "..."}`                                                                                                                                                                                   |
| Notes             | Melengkapi modul Backup & S3 Cloud (mendukung unggah AWS Signature v4 murni Go dengan proteksi anti-SSRF, pemangkasan retensi `keep_copies`, izin direktori/berkas `0700`/`0600`, dan penyamaran `s3_secret_key` pada seluruh respons GET/POST `/api/backups`). |

---

### 1.27 Vault Step-Up Security Lock (Biometrik Passkey / Password Admin) & Reveal Secret

| Field             | Detail                                                                                                                                         |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/auth/vault/status`                                                                                                                   |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                   |
| Headers           | Tidak ada                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                      |
| Request Body      | Tidak ada                                                                                                                                      |
| Response          | HTTP 200 `{"ok": true, "unlocked": false, "expires_at": 0, "remaining_sec": 0, "has_passkeys": true, "passkey_count": 1, "username": "admin"}` |
| Notes             | Memeriksa apakah sesi aktif telah membuka Vault kredensial (durasi 5 menit) serta apakah akun memiliki Passkey/Biometrik terdaftar.            |

| Field             | Detail                                                                                                                                    |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/vault/unlock/password`                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                              |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                    |
| Query Params      | Tidak ada                                                                                                                                 |
| Request Body      | `password` (string, wajib — kata sandi login akun admin aktif)                                                                            |
| Response          | HTTP 200 `{"ok": true, "unlocked": true, "expires_at": 179..., "remaining_sec": 300}`; HTTP 401 bila kata sandi salah                     |
| Notes             | Dilindungi rate limiter anti brute-force; membuka Vault 5 menit untuk hash sesi saat ini dan mencatat audit `auth.vault_unlock_password`. |

| Field             | Detail                                                                                                                                                                                                      |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/vault/unlock/passkey/begin` & `POST /api/auth/vault/unlock/passkey/finish`                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1`                                                                                                                                                      |
| Query Params      | Tidak ada                                                                                                                                                                                                   |
| Request Body      | `finish`: `{"session_id": "...", "credential": {...}}`                                                                                                                                                      |
| Response          | `begin`: HTTP 200 `{"ok": true, "session_id": "...", "publicKey": {...}}`; `finish`: HTTP 200 `{"ok": true, "unlocked": true, "expires_at": 179..., "remaining_sec": 300}`                                  |
| Notes             | Memakai WebAuthn FIDO2 dengan `UserVerification: required` (wajib biometrik/PIN perangkat atau QR HP) pada Passkey milik akun aktif; menolak `CloneWarning` dan mencatat audit `auth.vault_unlock_passkey`. |

| Field             | Detail                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/auth/vault/lock`                                                                     |
| Auth Required     | Yes (Cookie `panel_session`)                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                            |
| Query Params      | Tidak ada                                                                                       |
| Request Body      | Tidak ada                                                                                       |
| Response          | HTTP 200 `{"ok": true, "unlocked": false, "message": "Vault kredensial telah dikunci kembali"}` |
| Notes             | Mengunci kembali Vault sesi aktif secara instan dan mencatat audit `auth.vault_lock`.           |

| Field             | Detail                                                                                                                                                                                                                                           |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/databases/{engine}/{name}/secret`                                                                                                                                                                                                      |
| Auth Required     | Yes (Cookie `panel_session`) + Vault Unlocked                                                                                                                                                                                                    |
| Headers           | Tidak ada                                                                                                                                                                                                                                        |
| Query Params      | Path param `{engine}`, `{name}`                                                                                                                                                                                                                  |
| Request Body      | Tidak ada                                                                                                                                                                                                                                        |
| Response          | HTTP 200 `{"ok": true, "username": "...", "password": "...", "has_password": true, "host": "127.0.0.1", "port": 3306, "env_block": "...", "dsn_url": "..."}`; HTTP 423 `{"ok": false, "vault_locked": true, "error": "..."}` bila Vault terkunci |
| Notes             | Satu-satunya jalur untuk mengambil kredensial plaintext & blok `.env` database saat Vault terkunci (`GET /api/databases/{engine}/list` menyensor `password` menjadi `""` ketika Vault terkunci). Mencatat audit `database.reveal_secret`.        |

### 1.28 Docker Studio (Kontainer Exec PTY, Inspektor, Hub API v2, Streaming Pull/Build & System Prune)

| Field             | Detail                                                                                                                                                                                                                  |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/disk-usage` · `POST /api/docker/system/prune`                                                                                                                                                          |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                            |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk `POST`)                                                                                                                                                   |
| Query Params      | Tidak ada                                                                                                                                                                                                               |
| Request Body      | `POST`: `{"containers": true, "images": true, "all_images": false, "volumes": false, "networks": true, "build_cache": true}`                                                                                            |
| Response          | `GET`: HTTP 200 `{images, containers, volumes, build_cache, total_size_human, total_reclaimable_human}`; `POST`: HTTP 200 `{"ok": true, "result": {"reclaimed_bytes", "reclaimed_human", "details"}, "message": "..."}` |
| Notes             | Mengurai keluaran aktual `docker system df` dan membersihkan kategori ruang disk secara selektif dengan pencatatan audit `docker.system.prune`.                                                                         |

| Field             | Detail                                                                                                                                                                                                                                          |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/containers/{id}/inspect` · `POST /api/docker/containers/{id}/recreate` · `POST /api/docker/containers/bulk`                                                                                                                    |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                    |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk `POST`)                                                                                                                                                                           |
| Query Params      | Path param `{id}`                                                                                                                                                                                                                               |
| Request Body      | `recreate`: `{"pull_latest": true}`; `bulk`: `{"ids": ["..."], "action": "start\|stop\|restart\|pause\|unpause\|remove"}`                                                                                                                       |
| Response          | `inspect`: HTTP 200 `{id, name, image, state, pid, restart_policy, env[], mounts[], networks[], ports[], labels}`; `recreate`: HTTP 200 `{"ok": true, "id": "..."}`; `bulk`: HTTP 200 `{"ok": true, "result": {"succeeded": [], "failed": {}}}` |
| Notes             | Variabel lingkungan sensitif (`PASS`, `SECRET`, `TOKEN`, `KEY`, `DSN`) ditandai `secret: true` untuk penyensoran default di UI; `recreate` menarik citra baru sebelum menghentikan kontainer lama agar aman bila pull gagal.                    |

| Field             | Detail                                                                                                                                               |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/containers/{id}/exec/ws` · `GET /api/docker/containers/{id}/logs/stream`                                                            |
| Auth Required     | Yes (Cookie `panel_session`, verifikasi Same-Origin untuk WebSocket)                                                                                 |
| Headers           | Upgrade `websocket` (untuk `exec/ws`), `Accept: text/event-stream` (untuk `logs/stream`)                                                             |
| Query Params      | `exec/ws`: `shell` (`auto\|/bin/bash\|/bin/sh\|/bin/ash`), `cols`, `rows`; `logs/stream`: `lines` (maks `2000`), `timestamps` (`0\|1`)               |
| Request Body      | Tidak ada                                                                                                                                            |
| Response          | `exec/ws`: stream biner PTY + frame JSON kontrol (`resize`, `meta`, `exit`, `error`); `logs/stream`: event SSE `data: "<line>"` dan `event: done`    |
| Notes             | `exec/ws` menjalankan `docker exec -it` dengan pseudo-terminal asli (`creack/pty`) dan allowlist shell anti-injeksi; keepalive ping setiap 25 detik. |

| Field             | Detail                                                                                                                                                                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Method + Endpoint | `GET /api/docker/hub/tags` · `POST /api/docker/images/pull/stream` · `POST /api/docker/images/build` · `GET /api/docker/tasks/{id}/stream`                                                                                                             |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                           |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk `POST`)                                                                                                                                                                                  |
| Query Params      | `hub/tags`: `repo` (wajib, mis. `nginx` atau `n8nio/n8n`), `q` (filter tag opsional); `tasks/{id}/stream`: path param `{id}`                                                                                                                           |
| Request Body      | `pull/stream`: `{"image": "nginx:1.27-alpine"}`; `build`: `{"tag": "app:1.0", "dockerfile": "FROM ...", "no_cache": false, "pull": true}`                                                                                                              |
| Response          | `hub/tags`: HTTP 200 `{"repo": "...", "tags": [{name, full_size, size_human, last_updated, architectures[]}]}`; `pull/stream` & `build`: HTTP 200 `{"ok": true, "task_id": "dk_..."}`; `tasks/{id}/stream`: SSE real-time baris output + `event: done` |
| Notes             | Meniadakan batas timeout 30 detik HTTP untuk penarikan citra besar, build Dockerfile, maupun instalasi resmi Docker CE (`POST /api/docker/install` juga mengembalikan `task_id` untuk endpoint SSE yang sama).                                         |

| Field             | Detail                                                                                                                                                                                  |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `GET /api/docker/images/{id}/history` · `POST /api/docker/images/tag` · `POST /api/docker/images/prune` · `GET /api/docker/images/export` · `POST /api/docker/images/load`              |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                            |
| Headers           | `X-Panel-Request: 1` (untuk `POST`, `multipart/form-data` untuk `/load`)                                                                                                                |
| Query Params      | `export`: `ref` (nama `repo:tag` atau image ID)                                                                                                                                         |
| Request Body      | `tag`: `{"source": "...", "target": "..."}`; `prune`: `{"all": false}`; `load`: multipart field `file` (arsip `.tar`, maks 2 GB)                                                        |
| Response          | `history`: HTTP 200 `{"history": [{id, created_since, created_by, size_bytes, size_human}]}`; `export`: stream biner `application/x-tar`; `tag`/`prune`/`load`: HTTP 200 `{"ok": true}` |
| Notes             | Seluruh referensi citra divalidasi ketat dengan `IsValidDockerRef` agar bebas injeksi flag CLI.                                                                                         |

| Field             | Detail                                                                                                                                                                                                                                                                                                                        |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/docker/compose/action` · `GET /api/docker/compose/logs` · `POST /api/docker/networks/prune`                                                                                                                                                                                                                        |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                  |
| Headers           | `Content-Type: application/json`, `X-Panel-Request: 1` (untuk `POST`)                                                                                                                                                                                                                                                         |
| Query Params      | `compose/logs`: `name` (wajib), `config_path` (opsional), `lines` (default `200`, maks `2000`)                                                                                                                                                                                                                                |
| Request Body      | `compose/action`: `{"name": "stack-a", "config_path": "/path/docker-compose.yml", "action": "up\|down\|restart\|stop\|start\|pull"}`                                                                                                                                                                                          |
| Response          | `compose/action` & `networks/prune`: HTTP 200 `{"ok": true, "message": "..."}`; `compose/logs`: HTTP 200 `{"logs": "..."}`                                                                                                                                                                                                    |
| Notes             | `GET /api/docker/compose` otomatis menggabungkan hasil `docker compose ls --all --format json` di seluruh host dengan stack di `/www/dk_project`. Registri privat di `/api/docker/registries` dipersistensikan terenkripsi AES-256-GCM di SQLite (`docker.registries`) beserta eksekusi `docker login`/`docker logout` nyata. |

### 1.29 Isolasi Per-Situs & Enkripsi Rahasia at-Rest (v0.7.14)

| Field             | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Method + Endpoint | `POST /api/sites/{id}/isolate`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| Auth Required     | Yes (Cookie `panel_session`)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| Headers           | `X-Panel-Request: 1`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| Query Params      | Path param `{id}` (ID situs)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| Request Body      | Tidak ada                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| Response          | HTTP 200 `{"ok": true, "id": 1, "domain": "app.example.com", "unix_user": "fik_app_example_com_a1b2c3", "isolated": true, "php_pool_socket": "/run/php/fikpanel-fik_app_example_com_a1b2c3.sock", "message": "..."}`; HTTP 400 bila `root_path` masih berada di direktori sistem bersama (mis. `/var/www/html`)                                                                                                                                                                                                                                                                                                 |
| Notes             | Memigrasikan situs lawas (yang sebelumnya berjalan sebagai `www-data`) ke pengguna Unix khusus situs (`nologin`), menerapkan kepemilikan `<siteUser>:www-data` (`0750`, `other=0`), mengunci `.env`/`wp-config.php` ke `0600 <siteUser>:<siteUser>`, membuat pool PHP-FPM `pm = ondemand` dengan `open_basedir` & direktori sesi privat + validasi `php-fpm -t` (rollback otomatis bila gagal), lalu menerapkan ulang vhost Nginx. Status isolasi (`unix_user`, `isolated`, `php_pool_socket`) juga otomatis disertakan pada respons `GET /api/sites` dan `GET /api/sites/{id}`. Mencatat audit `site.isolate`. |

| Field                        | Detail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Catatan Keamanan Penyimpanan | Seluruh kolom rahasia di SQLite (`databases.password`, `backup_configs.s3_secret_key`, `ai_providers.api_key`, `site_deploy_configs.webhook_secret`, `acme_dns_providers.credentials_json`, `cloudflare_configs.api_token`, dan kunci sensitif `settings` seperti `github_token`, `docker.registries`, `telegram_bot_token`, `smtp_password`) kini dienkripsi transparan at-rest menggunakan AES-256-GCM (`enc:v1:...`) dengan master key 256-bit eksternal `<dataDir>/.panel.key` (`0600`) di luar SQLite, serta migrasi otomatis baris plaintext lawas saat panel dinyalakan. |

---

### 1.30 Webmail Native (IMAP/SMTP Gateway, Realtime SSE & Proxy Gambar HMAC) (v0.8.0)

| Method + Endpoint | Auth Required | Headers / Query / Request Body | Response | Notes |
| --- | --- | --- | --- | --- |
| `GET /api/mail/accounts` | Yes (`panel_session`) | – | `200 {"accounts": MailAccount[]}` | Terisolasi per `user_id`; tanpa dekripsi/eksposur password |
| `POST /api/mail/accounts` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `mailAccountInput` (email, imap/smtp host/port/security, username, password, label, display_name, signature, remote_images, save_sent) | `201 {"account": MailAccount}`; `400`/`409`/`422`/`429`/`502` | Uji login IMAP & SMTP wajib lulus sebelum simpan; rate limit probe 10/menit/user; mencatat audit `mail.account_create` |
| `PUT /api/mail/accounts/{id}` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `mailAccountInput` (password kosong = pertahankan password lama) | `200 {"account": MailAccount}`; `400`/`404`/`409`/`422`/`429` | Password kosong hanya boleh dipakai ulang bila host, port, keamanan, dan username IMAP/SMTP tidak berubah; memutus pool & watcher lama (`Forget`); audit `mail.account_update` |
| `DELETE /api/mail/accounts/{id}` | Yes (`panel_session`) | `X-Panel-Request: 1` | `200 {"ok": true}`; `404` | Memutus pool, watcher, dan cache akun; email di server asal tidak dihapus; audit `mail.account_delete` |
| `POST /api/mail/accounts/test` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `mailAccountInput` (+`id` opsional) | `200 {"ok": true}`; `400`/`404`/`422`/`429`/`502` | Menguji handshake & login IMAP+SMTP tanpa mengirim email; rate limit 10/menit/user; gagal login = `422` (bukan `401`) |
| `POST /api/mail/autoconfig` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `{"email": "..."}` | `200 {"suggestions": Suggestion[]}`; `400`/`429` | Mencoba probe lokal `127.0.0.1:993+(465/587)` → DNS SRV RFC 6186 → tebakan `mail.<domain>`; rate limit 20/menit/user |
| `GET /api/mail/accounts/{id}/folders` | Yes (`panel_session`) | – | `200 {"folders": MailFolder[]}` | Menggunakan `LIST-STATUS` & `SPECIAL-USE` bila didukung; cache memori 20 detik |
| `GET /api/mail/accounts/{id}/messages` | Yes (`panel_session`) | Query: `folder`, `before` (kursor UID), `limit` (≤100), `q` (≤200 char), `deep=1`, `unread=1` | `200 MailListPage {items, total, next_cursor, uid_validity}` | Paginasi kursor UID stabil; cache daftar UID 15 detik |
| `GET /api/mail/accounts/{id}/messages/{uid}` | Yes (`panel_session`) | Query: `folder`, `seen=1`, `images=1` | `200 MailMessage` (`Cache-Control: no-store`); `404`/`413` | Batas pesan 50 MB; isi HTML disanitasi 2 lapis; `cid:` raster di-inline `data:` URI; gambar remote diblokir default kecuali `images=1` atau `remote_images=always` |
| `GET /api/mail/accounts/{id}/messages/{uid}/attachments/{part}` | Yes (`panel_session`) | Query: `folder`, `inline=1` | Stream biner (`WriteDeadline` 10 menit); `404`/`413` | Dipaksa `application/octet-stream`, `Content-Disposition: attachment`, `nosniff`, `CSP: default-src 'none'; sandbox`; `inline=1` hanya untuk raster aman (`png`/`jpeg`/`gif`/`webp`) |
| `POST /api/mail/accounts/{id}/messages/flags` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `{folder, uids[], add[], remove[]}` (`seen`/`flagged`/`answered`) | `200 {"ok": true}`; `400` | Maksimal 500 UID per batch; `\Deleted` ditolak dari endpoint flag |
| `POST /api/mail/accounts/{id}/messages/move` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `{folder, uids[], target}` | `200 {"ok": true}`; `400`/`404` | Menggunakan IMAP `MOVE` (fallback `COPY` + `UID EXPUNGE`); maksimal 500 UID |
| `POST /api/mail/accounts/{id}/messages/delete` | Yes (`panel_session`) | `X-Panel-Request: 1`; Body JSON `{folder, uids[], permanent}` | `200 {"ok": true}`; `400`/`404` | Non-permanen memindahkan ke Trash; di Trash atau `permanent=true` mengeksekusi `UID EXPUNGE` |
| `POST /api/mail/accounts/{id}/send` | Yes (`panel_session`) | `X-Panel-Request: 1`; Multipart form: `payload` (JSON `composePayload`) + `files[]` | `200 {"ok": true, "message_id": "...", "warnings": []}`; `400`/`413`/`422`/`429` | Maks 25 MB / 20 file / 50 penerima; `From` dipaksa email akun; rate limit 10/menit/akun; `ReadDeadline` 5m / `WriteDeadline` 7m; best-effort APPEND `Sent` (+Bcc), `\Answered`, hapus draf lama, dan audit `mail.send` |
| `POST /api/mail/accounts/{id}/drafts` | Yes (`panel_session`) | `X-Panel-Request: 1`; Multipart form: `payload` + `files[]` | `200 {"ok": true, "uid": number}`; `400`/`413` | Menyimpan draf ke folder Drafts (`\Draft \Seen`) termasuk header `Bcc` & mengganti `draft_uid` sebelumnya |
| `GET /api/mail/accounts/{id}/events` | Yes (`panel_session`) | – | `text/event-stream` (`ready`, `mailbox`, `error`, `fatal`, komentar `: ping` 25s) | 1 koneksi IMAP `IDLE` bersama per akun di-fan-out ke semua tab (fallback `NOOP` 30s); `WriteDeadline` dilepas; event `fatal` menghentikan reconnect klien |
| `GET /api/mail/img` | No (HMAC-SHA256) | Query: `u` (base64url URL), `e` (unix expiry 1 jam), `s` (hex HMAC) | `200 image/*` (`CORP: cross-origin`, `nosniff`, `CSP: sandbox`); `403`/`404`/`413`/`415`/`429`/`502` | Klien anti-SSRF (`blockPrivate=true`, blokir `100.64.0.0/10`), hanya raster (`png`/`jpeg`/`gif`/`webp`/`avif`, tanpa SVG), maks 5 MB, rate limit 20 rps (burst 40) & semaphore 8 konkuren |

---

### 1.31 Mail Server & Deliverability (`/api/mailserver/*`) (v0.9.0)

> Seluruh endpoint `/api/mailserver/*` wajib melewati `AuthMiddleware` + `requireAdminRole` (`403` untuk role non-admin seperti `viewer`), serta `CSRFMiddleware` (`X-Panel-Request: 1`) pada metode mutasi `POST`/`PUT`/`DELETE`. Payload JSON dibatasi `64 KB` (`413` bila melebihi). Bila manajer Mail Server belum siap, seluruh rute mengembalikan `503`.

| Method + Endpoint | Auth Required | Headers | Query Params | Request Body | Response | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| `GET /api/mailserver/status` | Yes (Cookie `panel_session` + role `admin`) | – | `check_port25` (`1`/`true`, opsional) | – | `200 StackStatus {installed, ready, services[], server_ip, hostname, port25_open?, relay_configured, relay_host?, relay_port?, relay_username?, relay_has_password, available_site_domains[]}` | Memeriksa status Postfix/Dovecot/Rspamd/Fail2ban, konfigurasi relay ter-masking, serta daftar domain situs tersedia; `503` bila layanan belum siap |
| `POST /api/mailserver/install` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | – | – | `202 {"ok": true, "task_id": "..."}`; `409` bila instalasi lain sedang berjalan | Menjalankan instalasi asinkron stack mail server melalui goroutine `bgCtx`; audit `mailserver.install` |
| `GET /api/mailserver/install/latest` | Yes (Cookie `panel_session` + role `admin`) | – | `offset` (int >=0, opsional) | – | `200 {"task": InstallTask \| null}` | Mengambil snapshot tugas instalasi aktif atau terbaru beserta log inkremental sejak `offset` untuk auto-resume setelah refresh |
| `GET /api/mailserver/install/{id}` | Yes (Cookie `panel_session` + role `admin`) | – | Path: `{id}` (`task_id`); Query: `offset` (int >=0, opsional) | – | `200 {"task": InstallTask}`; `400`/`404` | Fallback polling JSON saat koneksi SSE terputus oleh reverse proxy atau Cloudflare |
| `GET /api/mailserver/install/{id}/stream` | Yes (Cookie `panel_session` + role `admin`) | `Last-Event-ID` (opsional) | Path: `{id}` (`task_id`); Query: `offset` (int >=0, opsional) | – | `200 text/event-stream` (`id: <seq>`, `data: "<line>"`, `: ping` tiap 15 detik, akhir `event: done` `{"status": "...", "error": "..."}`); `400`/`404`/`500` | Melepas `WriteTimeout` global, mendukung resume tanpa duplikasi via `offset`/`Last-Event-ID`, mengirim heartbeat anti-timeout 15 detik, dan header `X-Accel-Buffering: no` |
| `PUT /api/mailserver/relay` | Yes (Cookie `panel_session` + role `admin`) | `Content-Type: application/json`, `X-Panel-Request: 1` | – | `{host, port, username, password, clear_password, use_tls?}` | `200 {"ok": true, "relay": MailRelayConfig}` (`Cache-Control: no-store`); `400`/`413`/`500` | Password tidak pernah dikembalikan (hanya `has_password`); `host=""` menonaktifkan relay; `use_tls` default `true` atau mempertahankan nilai lama; audit `mailserver.relay.update` |
| `GET /api/mailserver/domains` | Yes (Cookie `panel_session` + role `admin`) | – | – | – | `200 {"domains": mailDomainDTO[]}` (menyertakan `webmail_url`, `mailbox_count`, `alias_count`) | `webmail_url` terisi `https://<webmail_hostname>/webmail/` bila `webmail_enabled=true` |
| `POST /api/mailserver/domains` | Yes (Cookie `panel_session` + role `admin`) | `Content-Type: application/json`, `X-Panel-Request: 1` | – | `{domain, mail_hostname?, webmail_hostname?, webmail_enabled?}` | `201 {"ok": true, "domain": mailDomainDTO, "records": DNSRecordSpec[], "warnings": string[], "cf_sync"?: CloudflareSyncResult}`; `400`/`409`/`413` | `webmail_enabled` default `true`; membangkitkan kunci RSA DKIM 2048-bit dan otomatis menyinkronkan DNS Cloudflare (best-effort, termasuk CNAME Cloudflare Tunnel jika terdeteksi); audit `mailserver.domain.create` |
| `DELETE /api/mailserver/domains/{id}` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0); Query: `purge_maildir` (`1`/`true`) | – | `200 {"ok": true}`; `400`/`404` | Menghapus domain (cascade mailbox, alias, laporan DMARC, sesi & token SSO); `purge_maildir=1` ikut menghapus direktori Maildir; audit `mailserver.domain.delete` |
| `GET /api/mailserver/domains/{id}/dns` | Yes (Cookie `panel_session` + role `admin`) | – | Path: `{id}` (>0); Query: `check_port25` (`1`/`true`) | – | `200 {"records": DNSRecordSpec[], "health": HealthReport}`; `400`/`404` | Menghasilkan record DNS rekomendasi (MX, A, SPF, DKIM, DMARC) dan audit skor kesehatan deliverability |
| `PUT /api/mailserver/domains/{id}/policy` | Yes (Cookie `panel_session` + role `admin`) | `Content-Type: application/json`, `X-Panel-Request: 1` | Path: `{id}` (>0) | Opsional per field: `{spf_policy, spf_includes[], dmarc_policy, dmarc_pct, dmarc_adkim, dmarc_aspf, dmarc_rua, dmarc_ruf, catch_all_target, webmail_enabled}` | `200 {"ok": true, "domain": mailDomainDTO, "records": DNSRecordSpec[]}`; `400`/`404`/`413` | Field yang tidak dikirim mempertahankan nilai lama; nilai eksplisit `""`/`[]` mengosongkan field; validasi ketat SPF (`~all`/`-all`/`?all`), DMARC (`none`/`quarantine`/`reject`, `pct` 1–100, `adkim`/`aspf` `r`/`s`); audit `mailserver.policy.update` |
| `POST /api/mailserver/domains/{id}/dkim/rotate` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0) | – | `200 {"ok": true, "domain": mailDomainDTO, "record": DNSRecordSpec}`; `400`/`404` | Merotasi selector dan pasangan kunci RSA DKIM 2048-bit (`0640`) tanpa pernah mengembalikan kunci privat; audit `mailserver.dkim.rotate` |
| `POST /api/mailserver/domains/{id}/dns/sync-cloudflare` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0) | – | `200 {"ok": true, "result": CloudflareSyncResult {zone_id, zone_name, tunnel_target?, created, updated, items[], warnings?}}`; `400`/`404`/`503` | Lookup zona cepat (`FindZoneByName`), memecah TXT > 255 byte (DKIM 2048-bit) dalam chunk ber-kutip ganda Cloudflare v4; bila zona memakai Cloudflare Tunnel (`*.cfargotunnel.com`), `webmail.<domain>` dibuat sebagai `CNAME` (`proxied=true`) + upayakan registrasi otomatis Public Hostname ingress via API Tunnel (`EnsureTunnelPublicHostname`), serta menolak penulisan IP LAN privat ke DNS publik; `503` bila API Cloudflare gagal dihubungi; audit `mailserver.dns.sync_cloudflare` |
| `POST /api/mailserver/domains/{id}/tls/issue` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0) | – | `200 {"ok": true, "expires_at": int64}`; `400`/`404`/`501`/`502` | Menerbitkan/memverifikasi sertifikat TLS `mail.<domain>` & `webmail.<domain>` via certbot; `501` pada host non-Linux; `502` bila certbot gagal; audit `mailserver.tls.issue` |
| `POST /api/mailserver/domains/{id}/webmail-vhost` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0) | – | `200 {"ok": true, "webmail_url": "..."}`; `400`/`404`/`502` | Menyinkronkan vhost Nginx terisolasi `webmail.<domain>` (memblokir `/api/*` dengan `404`); `502` bila validasi/reload Nginx gagal; audit `mailserver.vhost.sync` |
| `GET /api/mailserver/domains/{id}/mailboxes` | Yes (Cookie `panel_session` + role `admin`) | – | Path: `{id}` (`0` = lintas semua domain, atau `>0`) | – | `200 {"mailboxes": MailboxWithUsage[], "aliases": MailAlias[]}`; `400`/`404` | `password_hash` tidak pernah diserialisasi; menyertakan `used_bytes` aktual Maildir |
| `POST /api/mailserver/domains/{id}/mailboxes` | Yes (Cookie `panel_session` + role `admin`) | `Content-Type: application/json`, `X-Panel-Request: 1` | Path: `{id}` (>0) | `{local_part, password, display_name, quota_mb}` | `201 {"ok": true, "mailbox": MailboxWithUsage}`; `400`/`404`/`409`/`413` | Password 8–72 byte di-hash `{BLF-CRYPT}` bcrypt cost 12; `local_part` melarang `*`; `quota_mb` `0..1048576` (`0` = unlimited); `display_name` maks 120 karakter; audit `mailserver.mailbox.create` |
| `PUT /api/mailserver/mailboxes/{id}` | Yes (Cookie `panel_session` + role `admin`) | `Content-Type: application/json`, `X-Panel-Request: 1` | Path: `{id}` (>0) | Opsional per field: `{display_name, quota_mb, active, password}` | `200 {"ok": true, "mailbox": MailboxWithUsage}`; `400`/`404`/`413` | `active=false` atau perubahan `password` otomatis mencabut seluruh sesi & token SSO mailbox; password tidak pernah dikembalikan; audit `mailserver.mailbox.update` |
| `DELETE /api/mailserver/mailboxes/{id}` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0); Query: `purge_files` (`1`/`true`) | – | `200 {"ok": true}`; `400`/`404` | Menghapus mailbox serta sesi/token terkait; `purge_files=1` menghapus berkas Maildir; audit `mailserver.mailbox.delete` |
| `POST /api/mailserver/mailboxes/{id}/sso` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0) | – | `200 {"ok": true, "sso_url": "...", "fallback_url": "/webmail/api/sso?token=...", "expires_in": 30}` (`Cache-Control: no-store`); `400`/`401`/`404`/`409` | Token acak 256-bit sekali pakai TTL 30 detik; `409` bila mailbox/domain/webmail dinonaktifkan; token/URL SSO tidak pernah dicatat ke audit log; audit `mailserver.mailbox.sso` |
| `POST /api/mailserver/domains/{id}/aliases` | Yes (Cookie `panel_session` + role `admin`) | `Content-Type: application/json`, `X-Panel-Request: 1` | Path: `{id}` (>0) | `{source_local? \| source_email?, destination_email}` | `201 {"ok": true, "alias": MailAlias}`; `400`/`404`/`409`/`413` | `source_email` wajib berada pada domain `{id}`; jika kosong dibentuk dari `source_local@<domain>`; audit `mailserver.alias.create` |
| `DELETE /api/mailserver/aliases/{id}` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1` | Path: `{id}` (>0) | – | `200 {"ok": true}`; `400`/`404` | Menghapus pemetaan alias berdasarkan ID dan menyinkronkan ulang peta Postfix; audit `mailserver.alias.delete` |
| `GET /api/mailserver/domains/{id}/dmarc/reports` | Yes (Cookie `panel_session` + role `admin`) | – | Path: `{id}` (>0); Query: `days` (int >0, default `30`, clamp maks `365`) | – | `200 {"summary": DMARCAnalyticsSummary, "reports": DMARCReport[]}`; `400`/`404` | Mengembalikan ringkasan laju kelulusan, tren harian, sumber pengirim teratas (maks 50), dan riwayat laporan RUA |
| `POST /api/mailserver/domains/{id}/dmarc/import` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1`; `multipart/form-data` atau `application/json` | Path: `{id}` (>0) | Multipart field `file` (XML/GZIP/ZIP, maks `5 MB`) ATAU JSON `{"source": "mailbox"}` | `200 {"ok": true, "imported": int, "skipped": int}`; `400`/`404`/`409`/`413`/`422`/`503` | Anti zip-bomb (5 MB input, 25 MB dekompresi, 5000 record, maks 10 berkas ZIP, bebas XXE); deduplikasi `(domain_id, org_name, report_id)`; tarik mailbox memindai 50–100 pesan INBOX (`422` auth gagal, `503` IMAP belum terpasang/mati); audit `mailserver.dmarc.import` |
| `GET /api/mailserver/queue` | Yes (Cookie `panel_session` + role `admin`) | – | Query: `lines` (int >0, default `100`, internal clamp `20..500`) | – | `200 {"queue": QueueItem[], "logs": string[], "queue_error"?: string}`; `400` | Membaca antrean Postfix (`postqueue -j`, mengabaikan baris warning stderr) dan baris terbaru log email (`journalctl` / `/var/log/mail.log`); log tetap dikembalikan meski pembacaan antrean gagal |
| `POST /api/mailserver/queue/{action}` | Yes (Cookie `panel_session` + role `admin`) | `X-Panel-Request: 1`; `Content-Type: application/json` (untuk `delete`) | Path: `{action}` (`flush`, `delete`, `delete_all`) | Untuk `delete`: `{"queue_id": "..."}` (regex `^[A-Za-z0-9]{6,20}$`); aksi lain tanpa body | `200 {"ok": true}`; `400`/`501`/`503` | `501` pada host non-Linux; validasi `queue_id` ketat anti-injeksi CLI; audit `mailserver.queue.flush` / `mailserver.queue.delete` |

---

### 1.32 Portal Webmail Mandiri (`/webmail/api/*` & `/webmail/`) (v0.9.0)

> Portal webmail standalone terisolasi penuh dari admin panel: menggunakan cookie `fik_webmail_session` (`Path=/webmail`, `HttpOnly`, `SameSite=Lax`, `Secure` saat HTTPS) tanpa akses ke `panel_session` maupun `/api/*`. Seluruh endpoint mutasi (`POST`/`PUT`/`DELETE`) selain `/webmail/api/auth/login` wajib menyertakan header CSRF `X-Webmail-Request: 1` (atau `true`), jika tidak ditolak `403`. Koneksi IMAP lokal memakai ID negatif (`-mailbox.id`) agar pool tidak bentrok dengan akun webmail admin. Bila layanan IMAP lokal (Dovecot) belum terpasang/mati/tidak merespons, endpoint IMAP/SMTP mengembalikan `503 {"error": "...", "code": "imap_not_installed" | "imap_stopped" | "imap_unavailable"}` (bukan `502` agar body JSON tidak ditimpa proxy/Cloudflare), dan bila autentikasi Dovecot ditolak mengembalikan `422 {"error": "...", "code": "imap_auth_failed"}`.

| Method + Endpoint | Auth Required | Headers | Query Params | Request Body | Response | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| `POST /webmail/api/auth/login` | No (Publik) | `Content-Type: application/json` | – | `{email, password}` | `200 {"ok": true, "mailbox": mailboxDTO}` (`Cache-Control: no-store`, Set-Cookie `fik_webmail_session` TTL `12 jam`); `400`/`401`/`429`/`500`/`503` | Rate limit terikat memori per trusted IP (`X-Real-IP` loopback) & `mail:<email>` (maks 10 gagal); error internal tidak membakar kuota rate limit; audit `webmail.login` / `webmail.login_fail` |
| `GET /webmail/api/sso` | No (Token SSO 256-bit sekali pakai) | `Accept: application/json` (opsional) | `token` (wajib) | – | `302` ke `/webmail/` (Set-Cookie `fik_webmail_session` TTL `4 jam`, `Cache-Control: no-store`); gagal: `302` ke `/webmail/?error=sso_expired` atau `401` JSON bila `Accept: application/json` | Menggunakan Dovecot Master User khusus loopback (`<email>*fikpanel_master`); token langsung hangus atomik setelah dikonsumsi; audit `webmail.sso_login` / `webmail.sso_fail` |
| `GET /webmail/api/img` | HMAC-SHA256 | – | `u` (base64url URL), `e` (unix expiry), `s` (hex HMAC) | – | `200 image/*` (`CORP: cross-origin`, `nosniff`, `CSP: sandbox`); `403`/`404`/`413`/`415`/`429`/`502` | Menggunakan ulang `handleMailImageProxy`; anti-SSRF (`blockPrivate=true`, blokir `100.64.0.0/10`), raster-only ≤ 5 MB, 20 rps (burst 40), semaphore 8 |
| `POST /webmail/api/auth/logout` | Yes (Cookie `fik_webmail_session`) | `X-Webmail-Request: 1` | – | – | `200 {"ok": true}` (menghapus cookie) | Menghapus sesi dari `webmail_sessions` dan membuang pool/watcher IMAP (`Forget(-mailbox.id)`) |
| `GET /webmail/api/auth/me` | Yes (Cookie `fik_webmail_session`) | – | – | – | `200 {"ok": true, "mailbox": mailboxDTO}` (`Cache-Control: no-store`) | Mengembalikan profil mailbox aman tanpa `password_hash`/`secret_enc`, beserta `used_bytes` dan flag `is_sso` |
| `PUT /webmail/api/auth/profile` | Yes (Cookie `fik_webmail_session`) | `Content-Type: application/json`, `X-Webmail-Request: 1` | – | `{display_name, signature_html, external_images_policy, current_password, new_password}` | `200 {"ok": true, "mailbox": mailboxDTO, "warning"?: string}` (`Cache-Control: no-store`); `400`/`404`/`422`/`429`/`500` | Ganti sandi dibatasi rate limit `pw:<mailboxID>` & `pwip:<ip>` (maks 10 gagal); `422` bila `current_password` salah; saat sandi berubah seluruh sesi lama dicabut lalu cookie baru (TTL 12 jam, `is_sso=false`) langsung diterbitkan; `warning` diisi bila sinkronisasi peta gagal pasca-commit; audit `webmail.password_change` |
| `GET /webmail/api/folders` | Yes (Cookie `fik_webmail_session`) | – | – | – | `200 {"folders": MailFolder[]}`; `422`/`503` | Mengembalikan daftar folder IMAP beserta jumlah pesan dan belum dibaca (`503` dengan `code` diagnostik bila Dovecot belum siap) |
| `POST /webmail/api/folders` | Yes (Cookie `fik_webmail_session`) | `Content-Type: application/json`, `X-Webmail-Request: 1` | – | `{name}` | `201 {"ok": true, "name": "..."}`; `400`/`422`/`503` | Membuat folder IMAP baru pada mailbox aktif |
| `DELETE /webmail/api/folders` | Yes (Cookie `fik_webmail_session`) | `X-Webmail-Request: 1` | `name` (opsional jika dikirim lewat body) | `{name}` (opsional jika dikirim lewat query) | `200 {"ok": true}`; `400`/`404`/`422`/`503` | Menghapus folder IMAP selain `INBOX` |
| `GET /webmail/api/messages` | Yes (Cookie `fik_webmail_session`) | – | `folder`, `cursor`/`before`, `search`/`q`, `deep=1`, `unread=1`, `starred=1`, `limit` (≤100) | – | `200 MailListPage {items, total, next_cursor, uid_validity}`; `422`/`503` | Paginasi kursor UID stabil dengan dukungan pencarian dan filter belum dibaca / berbintang (`503` dengan `code` diagnostik bila Dovecot belum siap) |
| `GET /webmail/api/messages/{uid}` | Yes (Cookie `fik_webmail_session`) | – | Path: `{uid}`; Query: `folder`, `seen=1`, `images=1` | – | `200 MailMessage` (`Cache-Control: no-store`); `400`/`404`/`413` | Menghormati `external_images_policy` (`allow`/`always`, `block`/`never`, atau default `ask` + `images=1`); menulis ulang URL proxy gambar ke `/webmail/api/img?...` agar kompatibel dengan vhost `webmail.<domain>` |
| `GET /webmail/api/messages/{uid}/attachments/{part}` | Yes (Cookie `fik_webmail_session`) | – | Path: `{uid}`, `{part}`; Query: `folder`, `inline=1` | – | Stream biner (`WriteDeadline` 10 menit); `400`/`404`/`413` | Header sandbox aman (`nosniff`, `CSP: default-src 'none'; sandbox`, `attachment` kecuali `inline=1` untuk gambar raster aman) |
| `POST /webmail/api/messages/send` | Yes (Cookie `fik_webmail_session`) | `X-Webmail-Request: 1`, `multipart/form-data` | – | Form: `payload` (JSON `composePayload`) + `files[]` (maks 20 file, total ≤ 25 MB) | `200 {"ok": true, "message_id": "...", "warnings": []}`; `400`/`413`/`422`/`429` | Memaksa `SaveSent=true`; `ReadDeadline` 5 menit / `WriteDeadline` 7 menit; audit `webmail.send` |
| `POST /webmail/api/messages/draft` | Yes (Cookie `fik_webmail_session`) | `X-Webmail-Request: 1`, `multipart/form-data` | – | Form: `payload` (JSON `composePayload`) + `files[]` | `200 {"ok": true, "uid": number}`; `400`/`413` | Menyimpan draf pesan ke folder `Drafts` mailbox aktif |
| `POST /webmail/api/messages/flags` | Yes (Cookie `fik_webmail_session`) | `Content-Type: application/json`, `X-Webmail-Request: 1` | – | `{folder, uids[], add[], remove[]}` (`seen`/`flagged`/`answered`) | `200 {"ok": true}`; `400` | Mengubah flag sekumpulan pesan (maks 500 UID per batch; `\Deleted` ditolak) |
| `POST /webmail/api/messages/move` | Yes (Cookie `fik_webmail_session`) | `Content-Type: application/json`, `X-Webmail-Request: 1` | – | `{folder, uids[], target}` | `200 {"ok": true}`; `400`/`404` | Memindahkan sekumpulan pesan ke folder tujuan |
| `POST /webmail/api/messages/delete` | Yes (Cookie `fik_webmail_session`) | `Content-Type: application/json`, `X-Webmail-Request: 1` | – | `{folder, uids[], permanent}` | `200 {"ok": true}`; `400`/`404` | Memindahkan pesan ke Trash atau menghapus permanen (`UID EXPUNGE`) |
| `GET /webmail/api/events` | Yes (Cookie `fik_webmail_session`) | – | – | – | `200 text/event-stream` (`ready`, `mailbox`, `error`, `fatal`, `: ping` 25s) | Stream notifikasi INBOX real-time via IMAP `IDLE` bersama; `WriteDeadline` dilepas |
| `GET /webmail` | No (Publik) | – | Query diteruskan apa adanya | – | `302` ke `/webmail/` | Normalisasi trailing slash portal webmail |
| `GET`/`HEAD /webmail/` | No (Publik) | – | – | – | `200 text/html` / aset statis `web/dist/webmail/` dengan header `webmailCSP` (`script-src 'self'`); metode lain `405` | Bundle Vite multi-page terpisah tanpa chunk admin; `404` bila belum dibangun |
| `* /webmail/api/` | No (Catch-all) | – | – | – | `404 {"error": "endpoint webmail tidak ditemukan"}` | Catch-all lintas metode agar rute `/webmail/api/*` tak dikenal tidak pernah jatuh ke HTML panel admin |

---

## 2. Tugas Terjadwal (Cron Jobs & Background Tasks)

> Verifikasi v0.9.0: proyek ini berbasis Go (tidak memakai `routes/web.php` maupun `app/Console/Kernel.php`). Berdasarkan pengecekan `internal/server/server.go`, background ticker `s.startWebmailSessionPurger(s.bgCtx)` berjalan saat server start dan setiap 15 menit via `time.NewTicker` untuk membersihkan sesi webmail dan token SSO kedaluwarsa. Proses `mailSrv.StartInstall` hanya berjalan *on-demand* per permintaan instalasi sebagai goroutine asinkron.

| Perintah / Daemon                       | Frekuensi                                                   | Tujuan                                                                                                                                                                                                                                                                                     | Efek Samping                                                                                                                                                              |
| --------------------------------------- | ----------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `s.startWebmailSessionPurger`           | Saat server start & setiap 15 menit (background ticker)     | Menjalankan `s.store.PurgeExpiredWebmailSessions(s.bgCtx)` untuk membersihkan sesi webmail dan token SSO yang telah kedaluwarsa                                                                                                                                                            | Menghapus baris kedaluwarsa di `webmail_sessions` dan `webmail_sso_tokens`; mencatat error non-cancel via `log.Printf`; berhenti bersih saat `Server.Shutdown`            |
| `mail.Service.janitor` & `mail.Watcher` | Setiap 1 menit (janitor pool) & on-demand (IDLE per akun)   | Membersihkan koneksi IMAP idle (> 5 menit) di `Pool` dan menjaga maksimal 1 koneksi `IDLE` (renewal 25 menit / fallback `NOOP` 30 detik) per akun aktif selama ada tab SSE terhubung                                                                                                        | Menutup koneksi IMAP kedaluwarsa di luar lock mutex, mengirim notifikasi realtime SSE (`ready`/`mailbox`/`error`/`fatal`), dan ditutup bersih saat `Server.Shutdown`      |
| `srv.StartUptimeProber`                 | Setiap 15 detik (background ticker, maks 6 probe konkuren)  | Mengevaluasi monitor Uptime & SSL yang sudah jatuh tempo berdasarkan `interval_sec`, memeriksa status HTTP/keyword/TLS peer cert/TCP port, dan menyiarkan alert Webhook (`DOWN`/`RECOVERED`/`SSL EXPIRING`)                                                                                | Mencatat hasil ke `uptime_checks`, memperbarui ringkasan `uptime_monitors`, dan memangkas histori pemeriksaan > 7 hari                                                    |
| `waf.LogWatcher.Start`                  | Setiap 4 detik (background daemon) + worker GeoIP asinkron  | Memindai byte baru pada berkas reguler access log Nginx root-owned (`/var/log/nginx/*.access.log`, batas baca 64 KB/baris & gzip 32 MB), mengklasifikasikan serangan terhadap kebijakan WAF & Virtual Patch aktif, menjaga cache agregasi 15 detik, dan memicu Auto-Ban penyerang berulang | Mengisi `waf_events` (deduplikasi 60 detik), memperbarui cache GeoIP secara non-blocking, dan menambahkan `ip_blacklist` (+ UFW opsional) bila ambang Auto-Ban terlampaui |
| `fikpanel renew-ssl` (Default Cron Job) | Setiap hari pukul 02:00 (`0 2 * * *`)                       | Memindai seluruh domain dan memperpanjang sertifikat SSL Let's Encrypt / ACME (HTTP-01 maupun DNS-01) yang tersisa < 30 hari                                                                                                                                                               | Menulis sertifikat atomik, reload Nginx, mencatat output eksekusi ke `cron_logs` dan audit log `ssl.renew`                                                                |
| `sites.RunRenewLoop`                    | Setiap 12 jam (sejak panel start & saat boot)               | Memperpanjang sertifikat `issued` dengan sisa masa aktif < 30 hari via ACME HTTP-01 atau DNS-01 (mempertahankan `challenge_type` & `dns_provider` tersimpan)                                                                                                                               | Status sementara `pending`, file cert ditulis atomik, Nginx di-reload; audit `ssl.renew`; gagal = `failed` + `last_error`                                                 |
| `nginx.RunWatchdog`                     | Setiap 1 menit (sejak panel start)                          | Bila setting `daemon=true` dan Nginx mati, jalankan ulang setelah lolos `nginx -t`                                                                                                                                                                                                         | Nginx otomatis start; dihentikan saat panel shutdown (context dibatalkan)                                                                                                 |
| `srv.StartMonitoringRecorder`           | Setiap 60 detik (background ticker) & setiap 24 jam (purge) | Merekam metrik CPU, RAM, Disk, Jaringan jika fitur monitor aktif, serta membersihkan snapshot metrik melebihi masa retensi                                                                                                                                                                 | Menyimpan data historis ke tabel `monitor_snapshots`; menghapus snapshot lama secara berkala                                                                              |
| `srv.cronMgr.Start`                     | Setiap menit (sesuai spesifikasi cron)                      | Mengeksekusi antrean tugas cron kustom pengguna yang terdaftar di database                                                                                                                                                                                                                 | Menjalankan skrip shell/perintah cadangan atau pemeliharaan berkala; jika opsi `log_file` disetel, membuat direktori induk otomatis dan menulis output log ke berkas disk |
| `store.CleanupRoutine`                  | 1x sehari (pukul 03:00)                                     | Menghapus baris audit log berumur > 90 hari dan pesan obrolan AI berumur > 30 hari                                                                                                                                                                                                         | Menjaga ukuran database `/var/lib/panel/panel.db` tetap ringkas di bawah 10 MB                                                                                            |
| `store.BackupRoutine`                   | 1x sehari (pukul 04:00)                                     | Eksekusi `VACUUM INTO` untuk snapshot SQLite ke direktori `/var/lib/panel/backups/panel-<timestamp>.db`                                                                                                                                                                                    | Menahan penulisan DB selama hitungan milidetik; mempertahankan rotasi 7 file backup terbaru                                                                               |
