package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fikpanel/internal/mail"
	"fikpanel/internal/mailserver"
	"fikpanel/internal/store"
)

// mailDomainDTO melengkapi metadata domain email dengan tautan portal webmail terhitung.
type mailDomainDTO struct {
	store.MailDomain
	WebmailURL string `json:"webmail_url"`
}

// computeWebmailURL membentuk URL portal webmail standalone bila fitur aktif dan hostname tersedia.
func computeWebmailURL(dom *store.MailDomain) string {
	if dom == nil || !dom.WebmailEnabled || strings.TrimSpace(dom.WebmailHostname) == "" {
		return ""
	}
	return "https://" + dom.WebmailHostname + "/webmail/"
}

// toMailDomainDTO mengonversi struct MailDomain menjadi DTO respons HTTP yang aman.
func toMailDomainDTO(dom *store.MailDomain) mailDomainDTO {
	if dom == nil {
		return mailDomainDTO{}
	}
	return mailDomainDTO{
		MailDomain: *dom,
		WebmailURL: computeWebmailURL(dom),
	}
}

// requireAdminRole membatasi akses seluruh rute admin Mail Server hanya untuk pengguna berperanan admin.
func (s *Server) requireAdminRole(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := GetUserFromContext(r.Context())
		if user == nil || !strings.EqualFold(user.Role, "admin") {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "akses ditolak: hanya administrator yang dapat mengelola Mail Server",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// registerMailServerRoutes mendaftarkan seluruh endpoint REST API admin Mail Server (/api/mailserver/*).
func (s *Server) registerMailServerRoutes() {
	admin := func(h http.HandlerFunc) http.Handler {
		return s.AuthMiddleware(s.requireAdminRole(h))
	}

	s.mux.Handle("GET /api/mailserver/status", admin(s.handleMailServerStatus))
	s.mux.Handle("POST /api/mailserver/install", admin(s.handleMailServerInstall))
	s.mux.Handle("GET /api/mailserver/install/latest", admin(s.handleMailServerInstallLatest))
	s.mux.Handle("GET /api/mailserver/install/{id}", admin(s.handleMailServerInstallStatus))
	s.mux.Handle("GET /api/mailserver/install/{id}/stream", admin(s.handleMailServerInstallStream))
	s.mux.Handle("PUT /api/mailserver/relay", admin(s.handleMailServerRelayUpdate))

	s.mux.Handle("GET /api/mailserver/domains", admin(s.handleMailServerListDomains))
	s.mux.Handle("POST /api/mailserver/domains", admin(s.handleMailServerCreateDomain))
	s.mux.Handle("DELETE /api/mailserver/domains/{id}", admin(s.handleMailServerDeleteDomain))
	s.mux.Handle("GET /api/mailserver/domains/{id}/dns", admin(s.handleMailServerDomainDNS))
	s.mux.Handle("PUT /api/mailserver/domains/{id}/policy", admin(s.handleMailServerUpdatePolicy))
	s.mux.Handle("POST /api/mailserver/domains/{id}/dkim/rotate", admin(s.handleMailServerRotateDKIM))
	s.mux.Handle("POST /api/mailserver/domains/{id}/dns/sync-cloudflare", admin(s.handleMailServerSyncCloudflare))
	s.mux.Handle("POST /api/mailserver/domains/{id}/tls/issue", admin(s.handleMailServerIssueTLS))
	s.mux.Handle("POST /api/mailserver/domains/{id}/webmail-vhost", admin(s.handleMailServerSyncWebmailVhost))

	s.mux.Handle("GET /api/mailserver/domains/{id}/mailboxes", admin(s.handleMailServerListMailboxes))
	s.mux.Handle("POST /api/mailserver/domains/{id}/mailboxes", admin(s.handleMailServerCreateMailbox))
	s.mux.Handle("PUT /api/mailserver/mailboxes/{id}", admin(s.handleMailServerUpdateMailbox))
	s.mux.Handle("DELETE /api/mailserver/mailboxes/{id}", admin(s.handleMailServerDeleteMailbox))
	s.mux.Handle("POST /api/mailserver/mailboxes/{id}/sso", admin(s.handleMailServerMailboxSSO))

	s.mux.Handle("POST /api/mailserver/domains/{id}/aliases", admin(s.handleMailServerCreateAlias))
	s.mux.Handle("DELETE /api/mailserver/aliases/{id}", admin(s.handleMailServerDeleteAlias))

	s.mux.Handle("GET /api/mailserver/domains/{id}/dmarc/reports", admin(s.handleMailServerDMARCReports))
	s.mux.Handle("POST /api/mailserver/domains/{id}/dmarc/import", admin(s.handleMailServerDMARCImport))

	s.mux.Handle("GET /api/mailserver/queue", admin(s.handleMailServerQueueList))
	s.mux.Handle("POST /api/mailserver/queue/{action}", admin(s.handleMailServerQueueAction))
}

// requireMailServer memastikan manajer Mail Server telah diinisialisasi sebelum memproses permintaan.
func (s *Server) requireMailServer(w http.ResponseWriter) bool {
	if s.mailSrv == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "layanan Mail Server belum siap",
		})
		return false
	}
	return true
}

// readMailServerJSON membaca payload JSON dengan batas ukuran ketat dan pesan error Bahasa Indonesia.
func readMailServerJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, mailJSONLimit)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return err
		}
		return fmt.Errorf("%w: payload JSON tidak valid", mailserver.ErrValidation)
	}
	return nil
}

// parseMailServerID memvalidasi parameter path ID positif.
func parseMailServerID(raw string, allowZero bool) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id < 0 || (!allowZero && id == 0) {
		return 0, fmt.Errorf("%w: ID tidak valid", mailserver.ErrValidation)
	}
	return id, nil
}

// isTruthyQuery menafsirkan parameter query boolean seperti ?check_port25=1 atau true.
func isTruthyQuery(v string) bool {
	s := strings.TrimSpace(v)
	return s == "1" || strings.EqualFold(s, "true")
}

// recordMailServerAudit mencatat jejak audit tanpa pernah menyertakan rahasia, password, kunci DKIM, atau token SSO.
func (s *Server) recordMailServerAudit(r *http.Request, action, target string, ok bool, detail string) {
	user := GetUserFromContext(r.Context())
	var uid *int64
	if user != nil {
		idCopy := user.ID
		uid = &idCopy
	}
	// Kolom actor pada tabel audit_log hanya menerima nilai 'user', 'system', atau 'ai'.
	if err := s.store.RecordAudit(r.Context(), "user", action, target, ok, detail, uid); err != nil {
		log.Printf("mailserver audit (%s): gagal mencatat log audit: %v", action, err)
	}
}

// writeMailServerError memetakan error domain ke status HTTP aman tanpa membocorkan error internal database atau sistem.
func writeMailServerError(w http.ResponseWriter, op string, err error) {
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr):
		limitMsg := fmt.Sprintf("%d MB", maxErr.Limit>>20)
		if maxErr.Limit < 1<<20 {
			limitMsg = fmt.Sprintf("%d KB", maxErr.Limit>>10)
		}
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
			"error": fmt.Sprintf("ukuran payload melebihi batas maksimum %s", limitMsg),
		})
	case errors.Is(err, store.ErrMailDomainNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": store.ErrMailDomainNotFound.Error()})
	case errors.Is(err, store.ErrMailMailboxNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": store.ErrMailMailboxNotFound.Error()})
	case errors.Is(err, store.ErrMailAliasNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": store.ErrMailAliasNotFound.Error()})
	case errors.Is(err, sql.ErrNoRows):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "data Mail Server tidak ditemukan"})
	case errors.Is(err, store.ErrMailDomainExists):
		writeJSON(w, http.StatusConflict, map[string]string{"error": store.ErrMailDomainExists.Error()})
	case errors.Is(err, store.ErrMailMailboxExists):
		writeJSON(w, http.StatusConflict, map[string]string{"error": store.ErrMailMailboxExists.Error()})
	case errors.Is(err, store.ErrMailAliasExists):
		writeJSON(w, http.StatusConflict, map[string]string{"error": store.ErrMailAliasExists.Error()})
	case errors.Is(err, mailserver.ErrValidation):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, mailserver.ErrMapSyncFailed):
		log.Printf("mailserver %s: %v", op, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "sinkronisasi peta Postfix/Dovecot gagal; pastikan stack Mail Server terpasang di tab Ringkasan & Stack atau periksa log server",
		})
	default:
		log.Printf("mailserver %s: %v", op, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "terjadi gangguan internal pada layanan Mail Server",
		})
	}
}

// handleMailServerStatus mengembalikan status stack Postfix/Dovecot/Rspamd, konfigurasi relay ter-masking, dan domain situs tersedia.
func (s *Server) handleMailServerStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	checkPort25 := isTruthyQuery(r.URL.Query().Get("check_port25"))
	status := s.mailSrv.GetStatus(r.Context(), checkPort25)
	writeJSON(w, http.StatusOK, status)
}

// handleMailServerInstall memulai instalasi asinkron stack mail server dengan balasan 202 atau 409 bila sedang berjalan.
func (s *Server) handleMailServerInstall(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	taskID, err := s.mailSrv.StartInstall(s.bgCtx)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "sedang berjalan") {
			s.recordMailServerAudit(r, "mailserver.install", "mail-stack", false, "Instalasi ditolak karena proses lain masih berjalan")
			writeJSON(w, http.StatusConflict, map[string]string{"error": "instalasi stack mail server sedang berjalan, tunggu hingga selesai"})
			return
		}
		s.recordMailServerAudit(r, "mailserver.install", "mail-stack", false, "Gagal memulai instalasi stack mail server")
		writeMailServerError(w, "install", err)
		return
	}
	s.recordMailServerAudit(r, "mailserver.install", taskID, true, "Instalasi stack mail server dimulai")
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "task_id": taskID})
}

// parseInstallOffset membaca offset baris log dari query ?offset= atau header Last-Event-ID.
func parseInstallOffset(r *http.Request) int {
	raw := strings.TrimSpace(r.URL.Query().Get("offset"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// handleMailServerInstallLatest mengembalikan status tugas instalasi aktif atau terbaru untuk resume setelah refresh.
func (s *Server) handleMailServerInstallLatest(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	task, ok := s.mailSrv.GetLatestInstallTask(parseInstallOffset(r))
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"task": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

// handleMailServerInstallStatus mengembalikan snapshot status dan log tambahan untuk fallback polling saat SSE terputus.
func (s *Server) handleMailServerInstallStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	taskID := strings.TrimSpace(r.PathValue("id"))
	if taskID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ID tugas instalasi wajib diisi"})
		return
	}
	task, ok := s.mailSrv.GetInstallTask(taskID, parseInstallOffset(r))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "tugas instalasi mail server tidak ditemukan"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

// handleMailServerInstallStream mengalirkan baris log instalasi dan event akhir done melalui SSE dengan heartbeat anti-timeout.
func (s *Server) handleMailServerInstallStream(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming SSE tidak didukung oleh server"})
		return
	}

	taskID := strings.TrimSpace(r.PathValue("id"))
	if taskID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ID tugas instalasi wajib diisi"})
		return
	}

	offset := parseInstallOffset(r)
	snap, ch, unsub, err := s.mailSrv.SubscribeInstallTaskFrom(taskID, offset)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "tugas instalasi mail server tidak ditemukan"})
		return
	}
	defer unsub()

	// Lepas WriteTimeout global (180 detik) agar proses apt-get panjang pada SBC/Armbian tidak diputus server Go.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")

	// Kirim riwayat log yang belum diterima klien beserta id urutan agar reconnect tidak menduplikasi baris.
	startSeq := snap.NextOffset - len(snap.Logs)
	if startSeq < 0 {
		startSeq = 0
	}
	for i, line := range snap.Logs {
		enc, _ := json.Marshal(line)
		if _, werr := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", startSeq+i+1, enc); werr != nil {
			return
		}
	}
	flusher.Flush()

	if snap.Status != "running" {
		donePayload, _ := json.Marshal(map[string]string{"status": snap.Status, "error": snap.Error})
		_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", donePayload)
		flusher.Flush()
		return
	}

	// Kirim komentar keepalive setiap 15 detik agar Cloudflare/Nginx tidak memutus stream saat apt-get menjalankan trigger diam.
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, werr := fmt.Fprint(w, ": ping\n\n"); werr != nil {
				return
			}
			flusher.Flush()
		case evt, open := <-ch:
			if !open {
				finalSnap, _, finalUnsub, subErr := s.mailSrv.SubscribeInstallTask(taskID)
				if subErr == nil {
					finalUnsub()
				}
				donePayload, _ := json.Marshal(map[string]string{"status": finalSnap.Status, "error": finalSnap.Error})
				_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", donePayload)
				flusher.Flush()
				return
			}
			if evt.Type == "done" {
				donePayload, _ := json.Marshal(map[string]string{"status": evt.Status, "error": evt.Error})
				_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", donePayload)
				flusher.Flush()
				return
			}
			enc, _ := json.Marshal(evt.Line)
			if evt.Seq > 0 {
				if _, werr := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", evt.Seq, enc); werr != nil {
					return
				}
			} else if _, werr := fmt.Fprintf(w, "data: %s\n\n", enc); werr != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// handleMailServerRelayUpdate menyimpan atau menonaktifkan konfigurasi smarthost SMTP relay tanpa mengekspos password.
func (s *Server) handleMailServerRelayUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	var in struct {
		Host          string `json:"host"`
		Port          int    `json:"port"`
		Username      string `json:"username"`
		Password      string `json:"password"`
		ClearPassword bool   `json:"clear_password"`
		UseTLS        *bool  `json:"use_tls"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "relay.decode", err)
		return
	}

	host := strings.TrimSpace(in.Host)
	username := strings.TrimSpace(in.Username)
	password := strings.TrimSpace(in.Password)

	if err := mailserver.ValidateRelayHost(host, in.Port); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if host != "" {
		if strings.ContainsAny(username, "\x00\r\n: \t") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username SMTP relay mengandung karakter tidak valid"})
			return
		}
		if password != "" && strings.ContainsAny(password, "\x00\r\n \t") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password SMTP relay mengandung karakter tidak valid"})
			return
		}
	}

	useTLS := true
	if in.UseTLS != nil {
		useTLS = *in.UseTLS
	} else if prev, err := s.store.GetMailRelayConfig(r.Context()); err == nil && prev != nil && prev.Host != "" {
		useTLS = prev.UseTLS
	}

	cfg := &store.MailRelayConfig{
		Host:          host,
		Port:          in.Port,
		Username:      username,
		ClearPassword: in.ClearPassword,
		UseTLS:        useTLS,
	}
	target := host
	if target == "" {
		target = "disabled"
	} else {
		target = fmt.Sprintf("%s:%d", host, in.Port)
	}

	if err := s.mailSrv.SaveRelayConfig(r.Context(), cfg, password); err != nil {
		s.recordMailServerAudit(r, "mailserver.relay.update", target, false, "Gagal memperbarui konfigurasi SMTP relay")
		writeMailServerError(w, "relay.update", err)
		return
	}

	masked, err := s.store.GetMailRelayConfig(r.Context())
	if err != nil {
		writeMailServerError(w, "relay.get", err)
		return
	}
	detail := "Konfigurasi SMTP relay diperbarui"
	switch {
	case host == "":
		detail = "SMTP relay dinonaktifkan"
	case in.ClearPassword:
		detail = "SMTP relay diperbarui dan password dihapus"
	case password != "":
		detail = "SMTP relay diperbarui dengan kredensial baru"
	}
	s.recordMailServerAudit(r, "mailserver.relay.update", target, true, detail)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relay": masked})
}

// handleMailServerListDomains mengembalikan daftar seluruh domain email beserta jumlah mailbox, alias, dan webmail_url.
func (s *Server) handleMailServerListDomains(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	domains, err := s.mailSrv.ListDomains(r.Context())
	if err != nil {
		writeMailServerError(w, "domains.list", err)
		return
	}
	out := make([]mailDomainDTO, 0, len(domains))
	for i := range domains {
		out = append(out, toMailDomainDTO(&domains[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"domains": out})
}

// handleMailServerCreateDomain mendaftarkan domain email baru, membuat kunci DKIM, dan mengembalikan record DNS awal.
func (s *Server) handleMailServerCreateDomain(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	var in struct {
		Domain          string `json:"domain"`
		MailHostname    string `json:"mail_hostname"`
		WebmailHostname string `json:"webmail_hostname"`
		WebmailEnabled  *bool  `json:"webmail_enabled"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "domains.create.decode", err)
		return
	}

	normDomain, err := mailserver.NormalizeDomain(strings.TrimSpace(in.Domain))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	mailHost := strings.TrimSpace(in.MailHostname)
	if mailHost != "" {
		if mailHost, err = mailserver.NormalizeDomain(mailHost); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mail hostname tidak valid: " + err.Error()})
			return
		}
	}
	webmailHost := strings.TrimSpace(in.WebmailHostname)
	if webmailHost != "" {
		if webmailHost, err = mailserver.NormalizeDomain(webmailHost); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "webmail hostname tidak valid: " + err.Error()})
			return
		}
	}

	webmailEnabled := true
	if in.WebmailEnabled != nil {
		webmailEnabled = *in.WebmailEnabled
	}

	dom, recs, err := s.mailSrv.CreateDomain(r.Context(), normDomain, mailHost, webmailHost, webmailEnabled)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.domain.create", normDomain, false, "Gagal menambahkan domain email")
		writeMailServerError(w, "domains.create", err)
		return
	}

	warnings := []string{}
	// Upayakan sinkronisasi DNS Cloudflare otomatis secara best-effort agar subdomain webmail.<domain> langsung terbit.
	var cfSyncPtr *mailserver.CloudflareSyncResult
	syncCtx, syncCancel := context.WithTimeout(r.Context(), 10*time.Second)
	cfRes, cfErr := s.mailSrv.SyncDomainToCloudflare(syncCtx, dom.ID)
	syncCancel()
	if cfErr == nil {
		cfSyncPtr = &cfRes
		warnings = append(warnings, cfRes.Warnings...)
		s.recordMailServerAudit(r, "mailserver.dns.sync_cloudflare", dom.Domain, true,
			fmt.Sprintf("Sinkronisasi DNS Cloudflare otomatis saat aktivasi domain (created=%d, updated=%d)", cfRes.Created, cfRes.Updated))
	} else {
		warnings = append(warnings, fmt.Sprintf(
			"DNS %s belum disinkronkan otomatis ke Cloudflare (%s). Buka tab Domain & DNS untuk sinkronisasi DNS, atau akses webmail langsung lewat /webmail/.",
			dom.WebmailHostname, cfErr.Error(),
		))
	}

	if !s.mailSrv.GetStatus(r.Context(), false).Ready {
		warnings = append(warnings, "Stack mail server belum terpasang atau belum aktif; jalankan instalasi agar email dapat dikirim dan diterima.")
	}
	if !dom.TLSEnabled && (cfSyncPtr == nil || cfSyncPtr.TunnelTarget == "") {
		warnings = append(warnings, "Sertifikat TLS belum diterbitkan; arahkan record DNS terlebih dahulu lalu jalankan penerbitan TLS.")
	}

	s.recordMailServerAudit(r, "mailserver.domain.create", dom.Domain, true, "Domain email ditambahkan (selector "+dom.DKIMSelector+")")
	resp := map[string]any{
		"ok":       true,
		"domain":   toMailDomainDTO(dom),
		"records":  recs,
		"warnings": warnings,
	}
	if cfSyncPtr != nil {
		resp["cf_sync"] = cfSyncPtr
	}
	writeJSON(w, http.StatusCreated, resp)
}

// handleMailServerDeleteDomain menghapus domain email beserta opsi pembersihan direktori Maildir.
func (s *Server) handleMailServerDeleteDomain(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "domains.delete.id", err)
		return
	}
	purgeMaildir := isTruthyQuery(r.URL.Query().Get("purge_maildir"))

	dom, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "domains.delete.get", err)
		return
	}
	if err := s.mailSrv.DeleteDomain(r.Context(), id, purgeMaildir); err != nil {
		s.recordMailServerAudit(r, "mailserver.domain.delete", dom.Domain, false, "Gagal menghapus domain email")
		writeMailServerError(w, "domains.delete", err)
		return
	}
	detail := "Domain email dihapus"
	if purgeMaildir {
		detail = "Domain email beserta Maildir dihapus"
	}
	s.recordMailServerAudit(r, "mailserver.domain.delete", dom.Domain, true, detail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMailServerDomainDNS menampilkan record DNS rekomendasi dan hasil pemeriksaan kesehatan deliverability domain.
func (s *Server) handleMailServerDomainDNS(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "domains.dns.id", err)
		return
	}
	checkPort25 := isTruthyQuery(r.URL.Query().Get("check_port25"))

	recs, health, err := s.mailSrv.GetDomainDNSAndHealth(r.Context(), id, checkPort25)
	if err != nil {
		writeMailServerError(w, "domains.dns", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"records": recs,
		"health":  health,
	})
}

// handleMailServerUpdatePolicy memperbarui kebijakan SPF, DMARC, catch-all, dan status portal webmail domain.
func (s *Server) handleMailServerUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "policy.update.id", err)
		return
	}
	var in struct {
		SPFPolicy      *string   `json:"spf_policy"`
		SPFIncludes    *[]string `json:"spf_includes"`
		DMARCPolicy    *string   `json:"dmarc_policy"`
		DMARCPct       *int      `json:"dmarc_pct"`
		DMARCAdkim     *string   `json:"dmarc_adkim"`
		DMARCAspf      *string   `json:"dmarc_aspf"`
		DMARCRua       *string   `json:"dmarc_rua"`
		DMARCRuf       *string   `json:"dmarc_ruf"`
		CatchAllTarget *string   `json:"catch_all_target"`
		WebmailEnabled *bool     `json:"webmail_enabled"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "policy.update.decode", err)
		return
	}

	cur, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "policy.update.get", err)
		return
	}

	// Pertahankan nilai lama untuk field yang tidak dikirim; field eksplisit "" atau [] tetap mengosongkan nilai.
	merged := mailserver.DMARCPolicyInput{
		SPFPolicy:      cur.SPFPolicy,
		DMARCPolicy:    cur.DMARCPolicy,
		DMARCPct:       cur.DMARCPct,
		DMARCAdkim:     cur.DMARCADKIM,
		DMARCAspf:      cur.DMARCASPF,
		DMARCRua:       cur.DMARCRUA,
		DMARCRuf:       cur.DMARCRUF,
		CatchAllTarget: cur.CatchAllTarget,
		WebmailEnabled: in.WebmailEnabled,
	}
	if cur.SPFIncludes != "" {
		for _, part := range strings.Split(cur.SPFIncludes, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				merged.SPFIncludes = append(merged.SPFIncludes, trimmed)
			}
		}
	}
	if in.SPFPolicy != nil {
		merged.SPFPolicy = strings.TrimSpace(*in.SPFPolicy)
	}
	if in.SPFIncludes != nil {
		merged.SPFIncludes = *in.SPFIncludes
	}
	if in.DMARCPolicy != nil {
		merged.DMARCPolicy = strings.TrimSpace(*in.DMARCPolicy)
	}
	if in.DMARCPct != nil {
		merged.DMARCPct = *in.DMARCPct
	}
	if in.DMARCAdkim != nil {
		merged.DMARCAdkim = strings.TrimSpace(*in.DMARCAdkim)
	}
	if in.DMARCAspf != nil {
		merged.DMARCAspf = strings.TrimSpace(*in.DMARCAspf)
	}
	if in.DMARCRua != nil {
		merged.DMARCRua = strings.TrimSpace(*in.DMARCRua)
	}
	if in.DMARCRuf != nil {
		merged.DMARCRuf = strings.TrimSpace(*in.DMARCRuf)
	}
	if in.CatchAllTarget != nil {
		merged.CatchAllTarget = strings.TrimSpace(*in.CatchAllTarget)
	}

	cleanIncludes := make([]string, 0, len(merged.SPFIncludes))
	for _, inc := range merged.SPFIncludes {
		trimmed := strings.TrimSpace(inc)
		if trimmed == "" {
			continue
		}
		normInc, ierr := mailserver.ValidateSPFInclude(trimmed)
		if ierr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "include SPF tidak valid: " + ierr.Error()})
			return
		}
		cleanIncludes = append(cleanIncludes, normInc)
	}
	merged.SPFIncludes = cleanIncludes

	if err := mailserver.ValidateSPFPolicy(merged.SPFPolicy); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := mailserver.ValidateDMARCPolicy(merged); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	dom, recs, err := s.mailSrv.UpdateDomainPolicy(r.Context(), id, merged)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.policy.update", cur.Domain, false, "Gagal memperbarui kebijakan SPF/DMARC domain")
		writeMailServerError(w, "policy.update", err)
		return
	}
	s.recordMailServerAudit(r, "mailserver.policy.update", dom.Domain, true,
		fmt.Sprintf("Kebijakan diperbarui (SPF %s, DMARC p=%s pct=%d, webmail=%t)", dom.SPFPolicy, dom.DMARCPolicy, dom.DMARCPct, dom.WebmailEnabled))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"domain":  toMailDomainDTO(dom),
		"records": recs,
	})
}

// handleMailServerRotateDKIM merotasi selector dan pasangan kunci RSA DKIM domain tanpa mengembalikan kunci privat.
func (s *Server) handleMailServerRotateDKIM(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "dkim.rotate.id", err)
		return
	}
	cur, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "dkim.rotate.get", err)
		return
	}
	dom, rec, err := s.mailSrv.RotateDKIM(r.Context(), id)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.dkim.rotate", cur.Domain, false, "Gagal merotasi kunci DKIM domain")
		writeMailServerError(w, "dkim.rotate", err)
		return
	}
	s.recordMailServerAudit(r, "mailserver.dkim.rotate", dom.Domain, true, "Selector DKIM dirotasi ke "+dom.DKIMSelector)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"domain": toMailDomainDTO(dom),
		"record": rec,
	})
}

// handleMailServerSyncCloudflare menyinkronkan seluruh record DNS email domain ke Cloudflare (DNS Only).
func (s *Server) handleMailServerSyncCloudflare(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "dns.sync_cloudflare.id", err)
		return
	}
	dom, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "dns.sync_cloudflare.get", err)
		return
	}
	res, err := s.mailSrv.SyncDomainToCloudflare(r.Context(), id)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.dns.sync_cloudflare", dom.Domain, false, "Gagal menyinkronkan DNS email ke Cloudflare")
		msg := err.Error()
		switch {
		case strings.Contains(msg, "tidak ditemukan"):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": msg})
		case strings.Contains(msg, "belum dikonfigurasi"),
			strings.Contains(msg, "belum diketahui"),
			strings.Contains(msg, "belum terdeteksi"),
			strings.Contains(msg, "API Token Cloudflare"),
			strings.Contains(msg, "Cloudflare API error:"),
			strings.Contains(msg, "gagal menyimpan record"):
			log.Printf("mailserver dns.sync_cloudflare: %v", err)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		case strings.Contains(msg, "gagal mencari zona"),
			strings.Contains(msg, "gagal membaca daftar zona"),
			strings.Contains(msg, "gagal membaca record DNS"),
			strings.Contains(msg, "gagal menginisialisasi klien Cloudflare"):
			log.Printf("mailserver dns.sync_cloudflare: %v", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "komunikasi ke API Cloudflare gagal: " + msg})
		default:
			writeMailServerError(w, "dns.sync_cloudflare", err)
		}
		return
	}
	s.recordMailServerAudit(r, "mailserver.dns.sync_cloudflare", dom.Domain, true,
		fmt.Sprintf("Sinkronisasi DNS Cloudflare selesai (created=%d, updated=%d)", res.Created, res.Updated))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

// handleMailServerIssueTLS menerbitkan atau memverifikasi sertifikat TLS untuk mail.<domain> dan webmail.<domain>.
func (s *Server) handleMailServerIssueTLS(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "tls.issue.id", err)
		return
	}
	dom, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "tls.issue.get", err)
		return
	}
	expiresAt, err := s.mailSrv.IssueDomainTLS(r.Context(), id)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.tls.issue", dom.Domain, false, "Gagal menerbitkan sertifikat TLS mail server")
		msg := err.Error()
		switch {
		case strings.Contains(msg, "hanya tersedia pada server Linux"):
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": msg})
		case strings.Contains(msg, "tidak valid"):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		case strings.Contains(msg, "certbot"):
			log.Printf("mailserver tls.issue: %v", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "penerbitan sertifikat TLS melalui certbot gagal; pastikan DNS telah mengarah ke server ini"})
		default:
			writeMailServerError(w, "tls.issue", err)
		}
		return
	}
	s.recordMailServerAudit(r, "mailserver.tls.issue", dom.Domain, true,
		fmt.Sprintf("Sertifikat TLS mail server aktif hingga %s", expiresAt.UTC().Format("2006-01-02")))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"expires_at": expiresAt.UTC().Unix(),
	})
}

// handleMailServerSyncWebmailVhost menyinkronkan virtual host Nginx terisolasi untuk portal webmail domain.
func (s *Server) handleMailServerSyncWebmailVhost(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "vhost.sync.id", err)
		return
	}
	dom, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "vhost.sync.get", err)
		return
	}
	if _, err := s.mailSrv.SyncWebmailVhost(r.Context(), id); err != nil {
		s.recordMailServerAudit(r, "mailserver.vhost.sync", dom.Domain, false, "Gagal menyinkronkan vhost Nginx webmail")
		if strings.Contains(err.Error(), "nginx") {
			log.Printf("mailserver vhost.sync: %v", err)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "validasi atau reload Nginx gagal saat menyinkronkan vhost webmail"})
			return
		}
		writeMailServerError(w, "vhost.sync", err)
		return
	}
	webmailURL := computeWebmailURL(dom)
	s.recordMailServerAudit(r, "mailserver.vhost.sync", dom.Domain, true, "Vhost Nginx webmail disinkronkan")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"webmail_url": webmailURL,
	})
}

// handleMailServerListMailboxes menampilkan daftar mailbox dan alias untuk satu domain, atau lintas semua domain bila id=0.
func (s *Server) handleMailServerListMailboxes(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), true)
	if err != nil {
		writeMailServerError(w, "mailboxes.list.id", err)
		return
	}

	if id == 0 {
		domains, err := s.store.ListMailDomains(r.Context())
		if err != nil {
			writeMailServerError(w, "mailboxes.list_all.domains", err)
			return
		}
		domainByID := make(map[int64]string, len(domains))
		for _, d := range domains {
			domainByID[d.ID] = d.Domain
		}
		rawMailboxes, err := s.store.ListMailMailboxes(r.Context(), 0)
		if err != nil {
			writeMailServerError(w, "mailboxes.list_all.mailboxes", err)
			return
		}
		aliases, err := s.store.ListMailAliases(r.Context(), 0)
		if err != nil {
			writeMailServerError(w, "mailboxes.list_all.aliases", err)
			return
		}
		list := make([]mailserver.MailboxWithUsage, 0, len(rawMailboxes))
		for _, mb := range rawMailboxes {
			var used int64
			if domName, ok := domainByID[mb.DomainID]; ok {
				used = s.mailSrv.MeasureMailboxUsage(domName, mb.LocalPart)
			}
			list = append(list, mailserver.MailboxWithUsage{
				MailMailbox: mb,
				UsedBytes:   used,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"mailboxes": list,
			"aliases":   aliases,
		})
		return
	}

	list, aliases, err := s.mailSrv.ListMailboxes(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "mailboxes.list", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mailboxes": list,
		"aliases":   aliases,
	})
}

// handleMailServerCreateMailbox membuat mailbox baru dengan hash bcrypt {BLF-CRYPT} tanpa pernah mengembalikan password atau hash.
func (s *Server) handleMailServerCreateMailbox(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	domainID, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "mailboxes.create.id", err)
		return
	}
	var in struct {
		LocalPart   string `json:"local_part"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
		QuotaMB     int    `json:"quota_mb"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "mailboxes.create.decode", err)
		return
	}

	normLocal, err := mailserver.NormalizeLocalPart(strings.TrimSpace(in.LocalPart))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := mailserver.ValidatePassword(in.Password); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := mailserver.ValidateQuotaMB(in.QuotaMB); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if strings.ContainsAny(in.DisplayName, "\x00\r\n") || len(strings.TrimSpace(in.DisplayName)) > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nama tampilan tidak valid atau melebihi 120 karakter"})
		return
	}

	mb, err := s.mailSrv.CreateMailbox(r.Context(), domainID, normLocal, in.Password, in.DisplayName, in.QuotaMB)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.mailbox.create", normLocal, false, "Gagal membuat mailbox baru")
		writeMailServerError(w, "mailboxes.create", err)
		return
	}
	s.recordMailServerAudit(r, "mailserver.mailbox.create", mb.Email, true, fmt.Sprintf("Mailbox dibuat (kuota %d MB)", mb.QuotaMB))
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok": true,
		"mailbox": mailserver.MailboxWithUsage{
			MailMailbox: *mb,
			UsedBytes:   0,
		},
	})
}

// handleMailServerUpdateMailbox memperbarui metadata, status aktif, atau password mailbox tanpa mengekspos hash.
func (s *Server) handleMailServerUpdateMailbox(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "mailboxes.update.id", err)
		return
	}
	var in struct {
		DisplayName *string `json:"display_name"`
		QuotaMB     *int    `json:"quota_mb"`
		Active      *bool   `json:"active"`
		Password    string  `json:"password"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "mailboxes.update.decode", err)
		return
	}

	cur, err := s.store.GetMailMailbox(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "mailboxes.update.get", err)
		return
	}

	displayName := cur.DisplayName
	if in.DisplayName != nil {
		displayName = *in.DisplayName
	}
	if strings.ContainsAny(displayName, "\x00\r\n") || len(strings.TrimSpace(displayName)) > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nama tampilan tidak valid atau melebihi 120 karakter"})
		return
	}

	quotaMB := cur.QuotaMB
	if in.QuotaMB != nil {
		quotaMB = *in.QuotaMB
	}
	if err := mailserver.ValidateQuotaMB(quotaMB); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	active := cur.Active
	if in.Active != nil {
		active = *in.Active
	}

	if in.Password != "" {
		if err := mailserver.ValidatePassword(in.Password); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}

	updated, err := s.mailSrv.UpdateMailbox(r.Context(), id, displayName, quotaMB, active, in.Password)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.mailbox.update", cur.Email, false, "Gagal memperbarui mailbox")
		writeMailServerError(w, "mailboxes.update", err)
		return
	}

	detail := fmt.Sprintf("Mailbox diperbarui (kuota %d MB, aktif=%t)", updated.QuotaMB, updated.Active)
	if in.Password != "" {
		detail += ", password diubah"
	}
	s.recordMailServerAudit(r, "mailserver.mailbox.update", updated.Email, true, detail)

	var used int64
	if dom, derr := s.mailSrv.GetDomain(r.Context(), updated.DomainID); derr == nil {
		used = s.mailSrv.MeasureMailboxUsage(dom.Domain, updated.LocalPart)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"mailbox": mailserver.MailboxWithUsage{
			MailMailbox: *updated,
			UsedBytes:   used,
		},
	})
}

// handleMailServerDeleteMailbox menghapus mailbox serta opsi penghapusan direktori Maildir.
func (s *Server) handleMailServerDeleteMailbox(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "mailboxes.delete.id", err)
		return
	}
	purgeFiles := isTruthyQuery(r.URL.Query().Get("purge_files"))

	mb, err := s.store.GetMailMailbox(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "mailboxes.delete.get", err)
		return
	}
	if err := s.mailSrv.DeleteMailbox(r.Context(), id, purgeFiles); err != nil {
		s.recordMailServerAudit(r, "mailserver.mailbox.delete", mb.Email, false, "Gagal menghapus mailbox")
		writeMailServerError(w, "mailboxes.delete", err)
		return
	}
	detail := "Mailbox dihapus"
	if purgeFiles {
		detail = "Mailbox beserta berkas Maildir dihapus"
	}
	s.recordMailServerAudit(r, "mailserver.mailbox.delete", mb.Email, true, detail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMailServerMailboxSSO menerbitkan token SSO sekali pakai 30 detik untuk login portal webmail dari admin panel.
func (s *Server) handleMailServerMailboxSSO(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "mailboxes.sso.id", err)
		return
	}
	user := GetUserFromContext(r.Context())
	if user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	mb, err := s.store.GetMailMailbox(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "mailboxes.sso.get", err)
		return
	}

	rawToken, webmailHost, webmailEnabled, err := s.mailSrv.CreateMailboxSSOToken(r.Context(), id, user.ID)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.mailbox.sso", mb.Email, false, "Gagal menerbitkan token SSO webmail")
		if strings.Contains(err.Error(), "dinonaktifkan") {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeMailServerError(w, "mailboxes.sso", err)
		return
	}

	fallbackURL := "/webmail/api/sso?token=" + rawToken
	ssoURL := fallbackURL
	if webmailEnabled && strings.TrimSpace(webmailHost) != "" {
		ssoURL = "https://" + webmailHost + "/webmail/api/sso?token=" + rawToken
	}

	// Jangan pernah menulis token atau URL SSO ke audit log atau cache browser.
	s.recordMailServerAudit(r, "mailserver.mailbox.sso", mb.Email, true, "Token SSO sekali pakai diterbitkan (TTL 30 detik)")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"sso_url":      ssoURL,
		"fallback_url": fallbackURL,
		"expires_in":   30,
	})
}

// handleMailServerCreateAlias menambahkan pemetaan alias email baru pada domain terkait.
func (s *Server) handleMailServerCreateAlias(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	domainID, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "aliases.create.id", err)
		return
	}
	var in struct {
		SourceLocal      string `json:"source_local"`
		SourceEmail      string `json:"source_email"`
		DestinationEmail string `json:"destination_email"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "aliases.create.decode", err)
		return
	}

	dom, err := s.mailSrv.GetDomain(r.Context(), domainID)
	if err != nil {
		writeMailServerError(w, "aliases.create.domain", err)
		return
	}

	sourceEmail := strings.TrimSpace(in.SourceEmail)
	if sourceEmail == "" {
		normLocal, lerr := mailserver.NormalizeLocalPart(strings.TrimSpace(in.SourceLocal))
		if lerr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "alamat sumber alias tidak valid: " + lerr.Error()})
			return
		}
		sourceEmail = normLocal + "@" + dom.Domain
	}

	_, srcDomain, normSrc, err := mailserver.NormalizeEmail(sourceEmail)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "alamat sumber alias tidak valid: " + err.Error()})
		return
	}
	if srcDomain != dom.Domain {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "alamat sumber alias harus berada pada domain " + dom.Domain})
		return
	}
	_, _, normDst, err := mailserver.NormalizeEmail(strings.TrimSpace(in.DestinationEmail))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "alamat tujuan alias tidak valid: " + err.Error()})
		return
	}

	alias, err := s.mailSrv.CreateAlias(r.Context(), domainID, normSrc, normDst)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.alias.create", normSrc, false, "Gagal membuat alias email")
		writeMailServerError(w, "aliases.create", err)
		return
	}
	s.recordMailServerAudit(r, "mailserver.alias.create", alias.SourceEmail, true, "Alias diteruskan ke "+alias.DestinationEmail)
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "alias": alias})
}

// handleMailServerDeleteAlias menghapus satu pemetaan alias email berdasarkan ID.
func (s *Server) handleMailServerDeleteAlias(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "aliases.delete.id", err)
		return
	}
	target := strconv.FormatInt(id, 10)
	if err := s.mailSrv.DeleteAlias(r.Context(), id); err != nil {
		s.recordMailServerAudit(r, "mailserver.alias.delete", target, false, "Gagal menghapus alias email")
		writeMailServerError(w, "aliases.delete", err)
		return
	}
	s.recordMailServerAudit(r, "mailserver.alias.delete", target, true, "Alias email dihapus")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMailServerDMARCReports mengembalikan ringkasan analitik dan riwayat laporan DMARC untuk domain tertentu.
func (s *Server) handleMailServerDMARCReports(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "dmarc.reports.id", err)
		return
	}
	days := 30
	if rawDays := strings.TrimSpace(r.URL.Query().Get("days")); rawDays != "" {
		parsed, perr := strconv.Atoi(rawDays)
		if perr != nil || parsed <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "parameter days harus berupa angka positif"})
			return
		}
		days = parsed
	}

	sum, reports, err := s.mailSrv.GetDMARCAnalytics(r.Context(), id, days)
	if err != nil {
		writeMailServerError(w, "dmarc.reports", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"summary": sum,
		"reports": reports,
	})
}

// handleMailServerDMARCImport mengimpor laporan agregat DMARC baik via unggahan multipart (maks 5 MB) maupun tarik mailbox.
func (s *Server) handleMailServerDMARCImport(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	id, err := parseMailServerID(r.PathValue("id"), false)
	if err != nil {
		writeMailServerError(w, "dmarc.import.id", err)
		return
	}
	dom, err := s.mailSrv.GetDomain(r.Context(), id)
	if err != nil {
		writeMailServerError(w, "dmarc.import.domain", err)
		return
	}

	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if strings.HasPrefix(strings.ToLower(mediaType), "multipart/") {
		// Batasi total body unggahan secara ketat pada 5 MB (mailserver.MaxDMARCCompressedBytes).
		r.Body = http.MaxBytesReader(w, r.Body, mailserver.MaxDMARCCompressedBytes)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
					"error": "ukuran berkas laporan DMARC melebihi batas maksimum 5 MB",
				})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload multipart laporan DMARC tidak valid"})
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()

		file, header, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "berkas laporan DMARC pada field 'file' wajib disertakan"})
			return
		}
		defer file.Close()

		raw, err := io.ReadAll(io.LimitReader(file, mailserver.MaxDMARCCompressedBytes+1))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
					"error": "ukuran berkas laporan DMARC melebihi batas maksimum 5 MB",
				})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "gagal membaca berkas laporan DMARC"})
			return
		}
		if len(raw) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "isi laporan DMARC kosong"})
			return
		}
		if len(raw) > mailserver.MaxDMARCCompressedBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
				"error": "ukuran berkas laporan DMARC melebihi batas maksimum 5 MB",
			})
			return
		}

		imported, skipped, err := s.mailSrv.ImportDMARCBytes(r.Context(), id, header.Filename, raw)
		if err != nil {
			s.recordMailServerAudit(r, "mailserver.dmarc.import", dom.Domain, false, "Gagal mengimpor berkas laporan DMARC")
			msg := err.Error()
			switch {
			case strings.Contains(msg, "melebihi batas maksimum"):
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": msg})
			case strings.Contains(msg, "DMARC"), strings.Contains(msg, "XML"), strings.Contains(msg, "GZIP"), strings.Contains(msg, "ZIP"):
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
			default:
				writeMailServerError(w, "dmarc.import.file", err)
			}
			return
		}

		s.recordMailServerAudit(r, "mailserver.dmarc.import", dom.Domain, true,
			fmt.Sprintf("Impor berkas DMARC selesai (imported=%d, skipped=%d)", imported, skipped))
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"imported": imported,
			"skipped":  skipped,
		})
		return
	}

	var in struct {
		Source string `json:"source"`
	}
	if err := readMailServerJSON(w, r, &in); err != nil {
		writeMailServerError(w, "dmarc.import.decode", err)
		return
	}
	if !strings.EqualFold(strings.TrimSpace(in.Source), "mailbox") {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "sumber impor harus berupa unggahan multipart 'file' atau JSON {\"source\": \"mailbox\"}",
		})
		return
	}

	imported, skipped, err := s.mailSrv.ImportDMARCFromMailbox(r.Context(), id)
	if err != nil {
		s.recordMailServerAudit(r, "mailserver.dmarc.import", dom.Domain, false, "Gagal mengimpor laporan DMARC dari mailbox")
		msg := err.Error()
		switch {
		case strings.Contains(msg, "tidak ditemukan"):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": msg})
		case strings.Contains(msg, "dinonaktifkan"):
			writeJSON(w, http.StatusConflict, map[string]string{"error": msg})
		case errors.Is(err, mail.ErrAuthFailed):
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "autentikasi ke mailbox laporan DMARC ditolak"})
		case errors.Is(err, mail.ErrUnavailable):
			_, diagMsg := s.mailSrv.DiagnoseLocalIMAP(r.Context())
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": diagMsg})
		default:
			writeMailServerError(w, "dmarc.import.mailbox", err)
		}
		return
	}

	s.recordMailServerAudit(r, "mailserver.dmarc.import", dom.Domain, true,
		fmt.Sprintf("Impor mailbox DMARC selesai (imported=%d, skipped=%d)", imported, skipped))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"imported": imported,
		"skipped":  skipped,
	})
}

// handleMailServerQueueList menampilkan daftar antrean Postfix beserta baris log mail server terbaru.
func (s *Server) handleMailServerQueueList(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	lines := 100
	if rawLines := strings.TrimSpace(r.URL.Query().Get("lines")); rawLines != "" {
		parsed, err := strconv.Atoi(rawLines)
		if err != nil || parsed <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "parameter lines harus berupa angka positif"})
			return
		}
		lines = parsed
	}

	var queueErrMsg string
	items, err := s.mailSrv.ListQueue(r.Context())
	if err != nil {
		log.Printf("mailserver queue.list: %v", err)
		queueErrMsg = "Gagal membaca antrean Postfix — pastikan layanan postfix berjalan."
		items = []mailserver.QueueItem{}
	}
	if items == nil {
		items = []mailserver.QueueItem{}
	}

	// Tetap muat log mail server meski pembacaan antrean Postfix gagal agar admin tetap bisa mendiagnosis Dovecot/Postfix.
	logLines, err := s.mailSrv.ReadMailLogs(r.Context(), lines)
	if err != nil {
		log.Printf("mailserver queue.logs: %v", err)
		logLines = []string{}
	}
	if logLines == nil {
		logLines = []string{}
	}

	resp := map[string]any{
		"queue": items,
		"logs":  logLines,
	}
	if queueErrMsg != "" {
		resp["queue_error"] = queueErrMsg
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleMailServerQueueAction menjalankan aksi flush, delete (satu queue_id tervalidasi), atau delete_all pada antrean Postfix.
func (s *Server) handleMailServerQueueAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireMailServer(w) {
		return
	}
	action := strings.ToLower(strings.TrimSpace(r.PathValue("action")))
	switch action {
	case "flush":
		if err := s.mailSrv.FlushQueue(r.Context()); err != nil {
			s.recordMailServerAudit(r, "mailserver.queue.flush", "postfix-queue", false, "Gagal melakukan flush antrean Postfix")
			if strings.Contains(err.Error(), "hanya tersedia pada server Linux") {
				writeJSON(w, http.StatusNotImplemented, map[string]string{"error": err.Error()})
				return
			}
			log.Printf("mailserver queue.flush: %v", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gagal menjalankan flush antrean Postfix"})
			return
		}
		s.recordMailServerAudit(r, "mailserver.queue.flush", "postfix-queue", true, "Seluruh antrean Postfix dikirim ulang")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	case "delete":
		var in struct {
			QueueID string `json:"queue_id"`
		}
		if err := readMailServerJSON(w, r, &in); err != nil {
			writeMailServerError(w, "queue.delete.decode", err)
			return
		}
		queueID := strings.TrimSpace(in.QueueID)
		if err := mailserver.ValidateQueueID(queueID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.mailSrv.DeleteQueueItem(r.Context(), queueID); err != nil {
			s.recordMailServerAudit(r, "mailserver.queue.delete", queueID, false, "Gagal menghapus pesan dari antrean Postfix")
			if strings.Contains(err.Error(), "hanya tersedia pada server Linux") {
				writeJSON(w, http.StatusNotImplemented, map[string]string{"error": err.Error()})
				return
			}
			log.Printf("mailserver queue.delete: %v", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gagal menghapus pesan dari antrean Postfix"})
			return
		}
		s.recordMailServerAudit(r, "mailserver.queue.delete", queueID, true, "Pesan dihapus dari antrean Postfix")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	case "delete_all":
		if err := s.mailSrv.DeleteAllQueue(r.Context()); err != nil {
			s.recordMailServerAudit(r, "mailserver.queue.delete", "ALL", false, "Gagal mengosongkan antrean Postfix")
			if strings.Contains(err.Error(), "hanya tersedia pada server Linux") {
				writeJSON(w, http.StatusNotImplemented, map[string]string{"error": err.Error()})
				return
			}
			log.Printf("mailserver queue.delete_all: %v", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gagal mengosongkan antrean Postfix"})
			return
		}
		s.recordMailServerAudit(r, "mailserver.queue.delete", "ALL", true, "Seluruh antrean Postfix dikosongkan")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "aksi antrean tidak dikenal; gunakan flush, delete, atau delete_all"})
	}
}
