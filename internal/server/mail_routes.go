package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"fikpanel/internal/mail"
	"fikpanel/internal/store"
	"golang.org/x/time/rate"
)

const (
	mailJSONLimit          = 64 << 10
	mailUploadLimit        = mail.MaxOutgoingBytes + (2 << 20) // lampiran + payload + overhead multipart
	msgReenterMailPassword = "masukkan ulang password saat mengubah host, port, keamanan, atau username server email"
)

// panelHostname dipakai untuk EHLO SMTP & domain Message-ID (disanitasi lagi oleh mail.NewService)
func panelHostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "localhost"
	}
	return h
}

// mailAccountInput adalah payload form akun webmail dari UI
type mailAccountInput struct {
	ID           int64  `json:"id,omitempty"`
	Label        string `json:"label"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	IMAPHost     string `json:"imap_host"`
	IMAPPort     int    `json:"imap_port"`
	IMAPSecurity string `json:"imap_security"`
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPSecurity string `json:"smtp_security"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Signature    string `json:"signature"`
	RemoteImages string `json:"remote_images"`
	SaveSent     bool   `json:"save_sent"`
}

// toStore merapikan input; password kosong saat update berarti tidak diubah
func (in mailAccountInput) toStore(userID int64) *store.MailAccount {
	remote := in.RemoteImages
	if remote != "always" && remote != "never" {
		remote = "ask"
	}
	return &store.MailAccount{
		ID: in.ID, UserID: userID, Label: strings.TrimSpace(in.Label), Email: strings.TrimSpace(in.Email),
		DisplayName: strings.TrimSpace(in.DisplayName), IMAPHost: strings.TrimSpace(in.IMAPHost), IMAPPort: in.IMAPPort,
		IMAPSecurity: strings.TrimSpace(in.IMAPSecurity), SMTPHost: strings.TrimSpace(in.SMTPHost), SMTPPort: in.SMTPPort,
		SMTPSecurity: strings.TrimSpace(in.SMTPSecurity), Username: strings.TrimSpace(in.Username), Password: in.Password,
		Signature: in.Signature, RemoteImages: remote, SaveSent: in.SaveSent,
	}
}

func validateMailExtras(a *store.MailAccount) error {
	if len(a.Label) > 64 || len(a.Signature) > 10<<10 {
		return fmt.Errorf("%w: label maksimal 64 karakter dan tanda tangan maksimal 10 KB", mail.ErrInvalid)
	}
	return nil
}

func toMailAccount(a *store.MailAccount) mail.Account {
	return mail.Account{
		ID: a.ID, Email: a.Email, DisplayName: a.DisplayName, Username: a.Username, Password: a.Password,
		IMAP: mail.Endpoint{Host: a.IMAPHost, Port: a.IMAPPort, Security: mail.Security(a.IMAPSecurity)},
		SMTP: mail.Endpoint{Host: a.SMTPHost, Port: a.SMTPPort, Security: mail.Security(a.SMTPSecurity)},
	}
}

func readMailJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, mailJSONLimit)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return fmt.Errorf("%w: payload JSON tidak valid", mail.ErrInvalid)
	}
	return nil
}

// allowMailProbe membatasi probe/create/update akun webmail (10/menit burst 10 per user)
func (s *Server) allowMailProbe(userID int64) bool {
	s.mailLimMu.Lock()
	defer s.mailLimMu.Unlock()
	l, ok := s.mailProbeLim[userID]
	if !ok {
		l = rate.NewLimiter(rate.Every(6*time.Second), 10)
		s.mailProbeLim[userID] = l
	}
	return l.Allow()
}

// allowMailAutoconfig membatasi pencarian autoconfig DNS/probe lokal (20/menit burst 20 per user)
func (s *Server) allowMailAutoconfig(userID int64) bool {
	s.mailLimMu.Lock()
	defer s.mailLimMu.Unlock()
	l, ok := s.mailAutoconfigLim[userID]
	if !ok {
		l = rate.NewLimiter(rate.Every(3*time.Second), 20)
		s.mailAutoconfigLim[userID] = l
	}
	return l.Allow()
}

// writeMailError memetakan sentinel error ke status HTTP; login IMAP gagal = 422 agar sesi panel tidak dianggap habis
func writeMailError(w http.ResponseWriter, err error) {
	status, msg := http.StatusInternalServerError, "operasi webmail gagal"
	switch {
	case errors.Is(err, store.ErrMailAccountNotFound):
		status, msg = http.StatusNotFound, store.ErrMailAccountNotFound.Error()
	case errors.Is(err, mail.ErrNotFound):
		status, msg = http.StatusNotFound, "pesan atau folder tidak ditemukan"
	case errors.Is(err, store.ErrMailAccountExists):
		status, msg = http.StatusConflict, err.Error()
	case errors.Is(err, mail.ErrBlockedHost):
		status, msg = http.StatusBadRequest, mail.ErrBlockedHost.Error()
	case errors.Is(err, mail.ErrInvalid):
		status, msg = http.StatusBadRequest, err.Error()
	case errors.Is(err, mail.ErrAuthFailed):
		status, msg = http.StatusUnprocessableEntity, "login server email ditolak — periksa username dan password"
	case errors.Is(err, mail.ErrTooLarge):
		status, msg = http.StatusRequestEntityTooLarge, err.Error()
	case errors.Is(err, mail.ErrRateLimited):
		status, msg = http.StatusTooManyRequests, err.Error()
	case errors.Is(err, mail.ErrUnavailable):
		status, msg = http.StatusServiceUnavailable, "server email tidak dapat dihubungi"
	}
	if status >= 500 {
		log.Printf("webmail: %v", err)
	}
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) mailCurrentUser(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	user := GetUserFromContext(r.Context())
	if user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return nil, false
	}
	return user, true
}

// mailAccountFromPath memuat akun milik user login dari {id}; 404 seragam mencegah enumerasi
func (s *Server) mailAccountFromPath(w http.ResponseWriter, r *http.Request) (*store.User, *store.MailAccount, bool) {
	user, ok := s.mailCurrentUser(w, r)
	if !ok {
		return nil, nil, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeMailError(w, store.ErrMailAccountNotFound)
		return nil, nil, false
	}
	acc, err := s.store.GetMailAccount(r.Context(), user.ID, id)
	if err != nil {
		writeMailError(w, err)
		return nil, nil, false
	}
	return user, acc, true
}

func parseMailUID(raw string) (uint32, error) {
	uid, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || uid == 0 {
		return 0, fmt.Errorf("%w: UID pesan tidak valid", mail.ErrInvalid)
	}
	return uint32(uid), nil
}

func (s *Server) handleMailListAccounts(w http.ResponseWriter, r *http.Request) {
	user, ok := s.mailCurrentUser(w, r)
	if !ok {
		return
	}
	list, err := s.store.ListMailAccounts(r.Context(), user.ID)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": list})
}

func (s *Server) handleMailCreateAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := s.mailCurrentUser(w, r)
	if !ok {
		return
	}
	if !s.allowMailProbe(user.ID) {
		writeMailError(w, mail.ErrRateLimited)
		return
	}
	var in mailAccountInput
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	acc := in.toStore(user.ID)
	if err := validateMailExtras(acc); err != nil {
		writeMailError(w, err)
		return
	}
	// Hanya akun yang benar-benar bisa login IMAP & SMTP yang disimpan
	if err := s.mail.Test(r.Context(), toMailAccount(acc)); err != nil {
		writeMailError(w, err)
		return
	}
	if _, err := s.store.CreateMailAccount(r.Context(), acc); err != nil {
		writeMailError(w, err)
		return
	}
	_ = s.store.RecordAudit(r.Context(), "user", "mail.account_create", acc.Email, true, "Akun webmail ditambahkan", &user.ID)
	acc.Password = ""
	writeJSON(w, http.StatusCreated, map[string]any{"account": acc})
}

// sameMailCredentialsTarget memastikan host/port/keamanan IMAP & SMTP serta username sama sebelum password lama dipakai ulang
func sameMailCredentialsTarget(cur, next *store.MailAccount) bool {
	return strings.EqualFold(strings.TrimSpace(cur.IMAPHost), strings.TrimSpace(next.IMAPHost)) &&
		cur.IMAPPort == next.IMAPPort &&
		strings.TrimSpace(cur.IMAPSecurity) == strings.TrimSpace(next.IMAPSecurity) &&
		strings.EqualFold(strings.TrimSpace(cur.SMTPHost), strings.TrimSpace(next.SMTPHost)) &&
		cur.SMTPPort == next.SMTPPort &&
		strings.TrimSpace(cur.SMTPSecurity) == strings.TrimSpace(next.SMTPSecurity) &&
		strings.TrimSpace(cur.Username) == strings.TrimSpace(next.Username)
}

func (s *Server) handleMailUpdateAccount(w http.ResponseWriter, r *http.Request) {
	user, cur, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	if !s.allowMailProbe(user.ID) {
		writeMailError(w, mail.ErrRateLimited)
		return
	}
	var in mailAccountInput
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	next := in.toStore(user.ID)
	next.ID, next.CreatedAt = cur.ID, cur.CreatedAt
	if err := validateMailExtras(next); err != nil {
		writeMailError(w, err)
		return
	}
	probe := *next
	if probe.Password == "" {
		// Tolak penggunaan ulang password tersimpan bila tujuan server atau username berubah (cegah eksfiltrasi kredensial)
		if !sameMailCredentialsTarget(cur, next) {
			writeMailError(w, fmt.Errorf("%w: %s", mail.ErrInvalid, msgReenterMailPassword))
			return
		}
		probe.Password = cur.Password
	}
	if err := s.mail.Test(r.Context(), toMailAccount(&probe)); err != nil {
		writeMailError(w, err)
		return
	}
	if err := s.store.UpdateMailAccount(r.Context(), next); err != nil {
		writeMailError(w, err)
		return
	}
	s.mail.Forget(cur.ID)
	_ = s.store.RecordAudit(r.Context(), "user", "mail.account_update", next.Email, true, "Akun webmail diperbarui", &user.ID)
	next.Password = ""
	writeJSON(w, http.StatusOK, map[string]any{"account": next})
}

func (s *Server) handleMailDeleteAccount(w http.ResponseWriter, r *http.Request) {
	user, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteMailAccount(r.Context(), user.ID, acc.ID); err != nil {
		writeMailError(w, err)
		return
	}
	s.mail.Forget(acc.ID)
	_ = s.store.RecordAudit(r.Context(), "user", "mail.account_delete", acc.Email, true, "Akun webmail dihapus", &user.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMailTestAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := s.mailCurrentUser(w, r)
	if !ok {
		return
	}
	if !s.allowMailProbe(user.ID) {
		writeMailError(w, mail.ErrRateLimited)
		return
	}
	var in mailAccountInput
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	acc := in.toStore(user.ID)
	if in.ID > 0 && in.Password == "" {
		cur, err := s.store.GetMailAccount(r.Context(), user.ID, in.ID)
		if err != nil {
			writeMailError(w, err)
			return
		}
		// Tolak pengiriman password tersimpan ke endpoint atau username baru
		if !sameMailCredentialsTarget(cur, acc) {
			writeMailError(w, fmt.Errorf("%w: %s", mail.ErrInvalid, msgReenterMailPassword))
			return
		}
		acc.Password = cur.Password
	}
	if err := s.mail.Test(r.Context(), toMailAccount(acc)); err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMailAutoconfig(w http.ResponseWriter, r *http.Request) {
	user, ok := s.mailCurrentUser(w, r)
	if !ok {
		return
	}
	if !s.allowMailAutoconfig(user.ID) {
		writeMailError(w, mail.ErrRateLimited)
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	list, err := mail.Autoconfig(r.Context(), in.Email)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"suggestions": list})
}

func (s *Server) handleMailFolders(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	folders, err := s.mail.Folders(r.Context(), toMailAccount(acc))
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (s *Server) handleMailListMessages(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	before, _ := strconv.ParseUint(q.Get("before"), 10, 32)
	limit, _ := strconv.Atoi(q.Get("limit"))
	page, err := s.mail.ListMessages(r.Context(), toMailAccount(acc), mail.ListQuery{
		Folder: q.Get("folder"), Search: q.Get("q"), Deep: q.Get("deep") == "1",
		UnreadOnly: q.Get("unread") == "1", Before: uint32(before), Limit: limit,
	})
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleMailGetMessage(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	uid, err := parseMailUID(r.PathValue("uid"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	q := r.URL.Query()
	mode := mail.ImagesBlock
	if acc.RemoteImages == "always" || (acc.RemoteImages != "never" && q.Get("images") == "1") {
		mode = mail.ImagesProxy
	}
	msg, err := s.mail.GetMessage(r.Context(), toMailAccount(acc), mail.GetOptions{
		Folder: q.Get("folder"), UID: uid, MarkSeen: q.Get("seen") == "1", Images: mode,
	})
	if err != nil {
		writeMailError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, msg)
}

func (s *Server) handleMailAttachment(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	s.streamMailAttachment(w, r, toMailAccount(acc))
}

// streamMailAttachment mengalirkan lampiran email dengan header sandbox aman (dipakai admin & portal webmail)
func (s *Server) streamMailAttachment(w http.ResponseWriter, r *http.Request, acct mail.Account) {
	uid, err := parseMailUID(r.PathValue("uid"))
	if err != nil {
		writeMailError(w, err)
		return
	}
	// Unduhan besar boleh melebihi WriteTimeout global 180 detik
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	inline := r.URL.Query().Get("inline") == "1"
	started := false
	err = s.mail.StreamAttachment(r.Context(), acct, r.URL.Query().Get("folder"), uid, r.PathValue("part"),
		func(name, ct string, body io.Reader) error {
			started = true
			h := w.Header()
			disposition := "attachment"
			if inline && mail.IsInlineSafeImage(ct) {
				h.Set("Content-Type", ct)
				disposition = "inline"
			} else {
				// Jangan pernah render HTML/SVG/PDF dari email di origin panel/webmail
				h.Set("Content-Type", "application/octet-stream")
			}
			cd := mime.FormatMediaType(disposition, map[string]string{"filename": name})
			if cd == "" {
				cd = disposition
			}
			h.Set("Content-Disposition", cd)
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
			h.Set("Cache-Control", "private, no-store")
			w.WriteHeader(http.StatusOK)
			_, cerr := io.Copy(w, body)
			return cerr
		})
	if err != nil {
		if !started {
			writeMailError(w, err)
			return
		}
		log.Printf("webmail: unduhan lampiran terputus: %v", err)
	}
}

type mailBatchInput struct {
	Folder    string   `json:"folder"`
	UIDs      []uint32 `json:"uids"`
	Add       []string `json:"add"`
	Remove    []string `json:"remove"`
	Target    string   `json:"target"`
	Permanent bool     `json:"permanent"`
}

func (s *Server) handleMailFlags(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	var in mailBatchInput
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	add, err := mail.ParseFlags(in.Add)
	if err != nil {
		writeMailError(w, err)
		return
	}
	remove, err := mail.ParseFlags(in.Remove)
	if err != nil {
		writeMailError(w, err)
		return
	}
	if err := s.mail.SetFlags(r.Context(), toMailAccount(acc), in.Folder, in.UIDs, add, remove); err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMailMove(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	var in mailBatchInput
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	if err := s.mail.Move(r.Context(), toMailAccount(acc), in.Folder, in.UIDs, in.Target); err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMailDelete(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	var in mailBatchInput
	if err := readMailJSON(w, r, &in); err != nil {
		writeMailError(w, err)
		return
	}
	if err := s.mail.Delete(r.Context(), toMailAccount(acc), in.Folder, in.UIDs, in.Permanent); err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// composePayload adalah field JSON "payload" pada form multipart kirim/draf
type composePayload struct {
	To            string   `json:"to"`
	Cc            string   `json:"cc"`
	Bcc           string   `json:"bcc"`
	Subject       string   `json:"subject"`
	Text          string   `json:"text"`
	InReplyTo     string   `json:"in_reply_to"`
	References    []string `json:"references"`
	ReplyFolder   string   `json:"reply_folder"`
	ReplyUID      uint32   `json:"reply_uid"`
	ForwardFolder string   `json:"forward_folder"`
	ForwardUID    uint32   `json:"forward_uid"`
	DraftUID      uint32   `json:"draft_uid"`
}

// parseComposeRequest membaca form multipart (payload JSON + files[]) dengan batas ukuran ketat
func parseComposeRequest(w http.ResponseWriter, r *http.Request) (mail.SendRequest, error) {
	var req mail.SendRequest
	// Unggahan 25 MB dan pemrosesan kirim di koneksi lambat dapat melebihi timeout global (read 30s, write 180s)
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(7 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, mailUploadLimit)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return req, fmt.Errorf("%w: total lampiran melebihi 25 MB", mail.ErrTooLarge)
		}
		return req, fmt.Errorf("%w: form multipart tidak valid", mail.ErrInvalid)
	}
	var p composePayload
	if err := json.Unmarshal([]byte(r.FormValue("payload")), &p); err != nil {
		return req, fmt.Errorf("%w: payload email tidak valid", mail.ErrInvalid)
	}
	to, err := mail.ParseAddressList(p.To)
	if err != nil {
		return req, err
	}
	cc, err := mail.ParseAddressList(p.Cc)
	if err != nil {
		return req, err
	}
	bcc, err := mail.ParseAddressList(p.Bcc)
	if err != nil {
		return req, err
	}
	req.Out = mail.Outgoing{
		To: to, Cc: cc, Bcc: bcc, Subject: strings.TrimSpace(p.Subject), Text: p.Text,
		InReplyTo: strings.Trim(p.InReplyTo, "<> "), References: p.References,
	}
	files := r.MultipartForm.File["files"]
	// Tolak lebih dari 20 lampiran sebelum membaca seluruh isi berkas ke memori
	if len(files) > 20 {
		return req, fmt.Errorf("%w: jumlah lampiran maksimal 20 file", mail.ErrInvalid)
	}
	for _, fh := range files {
		f, err := fh.Open()
		if err != nil {
			return req, fmt.Errorf("gagal membuka lampiran %s: %w", fh.Filename, err)
		}
		data, err := io.ReadAll(io.LimitReader(f, mail.MaxOutgoingBytes+1))
		_ = f.Close()
		if err != nil {
			return req, fmt.Errorf("gagal membaca lampiran %s: %w", fh.Filename, err)
		}
		req.Out.Attachments = append(req.Out.Attachments, mail.OutgoingAttachment{
			Filename: fh.Filename, ContentType: fh.Header.Get("Content-Type"), Data: data,
		})
	}
	if p.ReplyUID > 0 {
		req.Reply = &mail.MessageRef{Folder: p.ReplyFolder, UID: p.ReplyUID}
	}
	if p.ForwardUID > 0 {
		req.Forward = &mail.MessageRef{Folder: p.ForwardFolder, UID: p.ForwardUID}
	}
	req.DraftUID = p.DraftUID
	return req, nil
}

func (s *Server) handleMailSend(w http.ResponseWriter, r *http.Request) {
	user, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	req, err := parseComposeRequest(w, r)
	if err != nil {
		writeMailError(w, err)
		return
	}
	req.SaveSent = acc.SaveSent
	res, err := s.mail.Send(r.Context(), toMailAccount(acc), req)
	if err != nil {
		_ = s.store.RecordAudit(r.Context(), "user", "mail.send", acc.Email, false, "Pengiriman email gagal", &user.ID)
		writeMailError(w, err)
		return
	}
	n := len(req.Out.To) + len(req.Out.Cc) + len(req.Out.Bcc)
	// Jalankan audit dengan konteks terpisah agar tetap tercatat walau klien memutus koneksi setelah SMTP sukses
	auditCtx, cancelAudit := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	_ = s.store.RecordAudit(auditCtx, "user", "mail.send", acc.Email, true,
		fmt.Sprintf("Email terkirim ke %d penerima (Message-ID %s)", n, res.MessageID), &user.ID)
	cancelAudit()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message_id": res.MessageID, "warnings": res.Warnings})
}

func (s *Server) handleMailSaveDraft(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	req, err := parseComposeRequest(w, r)
	if err != nil {
		writeMailError(w, err)
		return
	}
	uid, err := s.mail.SaveDraft(r.Context(), toMailAccount(acc), req)
	if err != nil {
		writeMailError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "uid": uid})
}

// handleMailEvents mengalirkan event INBOX via SSE dari satu koneksi IDLE bersama
func (s *Server) handleMailEvents(w http.ResponseWriter, r *http.Request) {
	_, acc, ok := s.mailAccountFromPath(w, r)
	if !ok {
		return
	}
	s.streamMailEvents(w, r, toMailAccount(acc))
}

// streamMailEvents mengalirkan event SSE INBOX dengan heartbeat 25 detik dan penghentian saat event fatal
func (s *Server) streamMailEvents(w http.ResponseWriter, r *http.Request, acct mail.Account) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming SSE tidak didukung"})
		return
	}
	// Lepas WriteTimeout global agar stream jangka panjang tidak diputus setelah 180 detik
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ch, cancel := s.mail.Watch(acct)
	defer cancel()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			data, _ := json.Marshal(ev)
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
				return
			}
			flusher.Flush()
			if ev.Type == "fatal" {
				return
			}
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// handleMailImageProxy melayani gambar remote email; otorisasi via HMAC karena iframe opaque tanpa cookie
func (s *Server) handleMailImageProxy(w http.ResponseWriter, r *http.Request) {
	target, err := s.mail.Proxy().Verify(r.URL.Query(), time.Now())
	if err != nil {
		http.Error(w, "tautan gambar tidak valid", http.StatusForbidden)
		return
	}
	if err := s.mail.Proxy().Serve(r.Context(), w, target); err != nil {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, mail.ErrTooLarge):
			status = http.StatusRequestEntityTooLarge
		case errors.Is(err, mail.ErrInvalid):
			status = http.StatusUnsupportedMediaType
		case errors.Is(err, mail.ErrRateLimited):
			status = http.StatusTooManyRequests
		case errors.Is(err, mail.ErrNotFound):
			status = http.StatusNotFound
		}
		http.Error(w, http.StatusText(status), status)
	}
}
