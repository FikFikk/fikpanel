package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fikpanel/internal/mail"
	"fikpanel/internal/store"
)

func mailRequest(method, path, body string, cookie *http.Cookie) *http.Request {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Panel-Request", "1")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func TestMailRoutesRequireAuth(t *testing.T) {
	srv, _, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodGet, "/api/mail/accounts", "", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tanpa sesi harus 401, dapat %d", rec.Code)
	}
}

func TestMailListAccountsEmpty(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodGet, "/api/mail/accounts", "", cookie))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accounts":[]`) {
		t.Fatalf("daftar kosong salah: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMailCreateAccountBlocksMetadataHost(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	body := `{"email":"a@example.test","imap_host":"169.254.169.254","imap_port":993,"imap_security":"tls",
		"smtp_host":"169.254.169.254","smtp_port":465,"smtp_security":"tls","username":"a","password":"x"}`
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/accounts", body, cookie))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "diblokir") {
		t.Fatalf("host metadata harus diblokir: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMailCreateAccountRejectsPlaintextRemote(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	body := `{"email":"a@example.test","imap_host":"mail.example.test","imap_port":143,"imap_security":"none",
		"smtp_host":"mail.example.test","smtp_port":25,"smtp_security":"none","username":"a","password":"x"}`
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/accounts", body, cookie))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("plaintext ke host publik harus 400, dapat %d %s", rec.Code, rec.Body.String())
	}
}

func TestMailForeignAccountIsNotFound(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodGet, "/api/mail/accounts/999/folders", "", cookie))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("akun bukan milik user harus 404, dapat %d", rec.Code)
	}
}

func TestMailImageProxyRejectsBadSignature(t *testing.T) {
	srv, _, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/mail/img?u=aHR0cHM6Ly9ldmlsLnRlc3Q&e=9999999999&s=00", nil)
	srv.server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tanda tangan palsu harus 403, dapat %d", rec.Code)
	}
	if rec.Header().Get("Cross-Origin-Resource-Policy") == "same-origin" {
		t.Fatal("endpoint proxy gambar tidak boleh memakai CORP same-origin")
	}
}

func seedTestMailAccount(t *testing.T, srv *Server, cookie *http.Cookie) int64 {
	t.Helper()
	ctx := context.Background()
	user, err := srv.store.GetSessionUser(ctx, cookie.Value)
	if err != nil {
		t.Fatalf("gagal membaca user sesi: %v", err)
	}
	id, err := srv.store.CreateMailAccount(ctx, &store.MailAccount{
		UserID: user.ID, Label: "Utama", Email: "user@example.test", DisplayName: "User",
		IMAPHost: "imap.example.test", IMAPPort: 993, IMAPSecurity: "tls",
		SMTPHost: "smtp.example.test", SMTPPort: 465, SMTPSecurity: "tls",
		Username: "user@example.test", Password: "secret-password", RemoteImages: "ask", SaveSent: true,
	})
	if err != nil {
		t.Fatalf("gagal membuat akun uji: %v", err)
	}
	return id
}

func TestMailTestAccountRejectsEndpointChangeWithoutPassword(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	id := seedTestMailAccount(t, srv, cookie)
	body := fmt.Sprintf(`{"id":%d,"email":"user@example.test","imap_host":"evil.example.test","imap_port":993,"imap_security":"tls",
		"smtp_host":"smtp.example.test","smtp_port":465,"smtp_security":"tls","username":"user@example.test","password":""}`, id)
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/accounts/test", body, cookie))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "masukkan ulang password") {
		t.Fatalf("perubahan imap_host tanpa password harus 400, dapat %d %s", rec.Code, rec.Body.String())
	}
}

func TestMailUpdateAccountRejectsEndpointChangeWithoutPassword(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()
	id := seedTestMailAccount(t, srv, cookie)
	body := `{"email":"user@example.test","imap_host":"imap.example.test","imap_port":993,"imap_security":"tls",
		"smtp_host":"evil.example.test","smtp_port":465,"smtp_security":"tls","username":"user@example.test","password":""}`
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPut, fmt.Sprintf("/api/mail/accounts/%d", id), body, cookie))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "masukkan ulang password") {
		t.Fatalf("perubahan smtp_host tanpa password harus 400, dapat %d %s", rec.Code, rec.Body.String())
	}
}

func TestWriteMailErrorMapsAuthFailedTo422(t *testing.T) {
	for _, err := range []error{mail.ErrAuthFailed, fmt.Errorf("IMAP: %w", mail.ErrAuthFailed)} {
		rec := httptest.NewRecorder()
		writeMailError(rec, err)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("ErrAuthFailed harus dipetakan ke 422 (bukan 401), dapat %d %s", rec.Code, rec.Body.String())
		}
	}
}

func TestParseComposeRequestRejectsOver20Files(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("payload", `{"to":"b@example.test","subject":"Uji","text":"Halo"}`)
	for i := range 21 {
		fw, err := mw.CreateFormFile("files", fmt.Sprintf("f-%d.txt", i))
		if err != nil {
			t.Fatalf("gagal membuat part file: %v", err)
		}
		_, _ = fw.Write([]byte("x"))
	}
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/mail/accounts/1/send", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	_, err := parseComposeRequest(rec, req)
	if !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("lebih dari 20 lampiran harus gagal dengan ErrInvalid, dapat %v", err)
	}
}

func TestWriteMailErrorMasksNotFoundDetail(t *testing.T) {
	rec := httptest.NewRecorder()
	writeMailError(rec, fmt.Errorf("%w: detail internal IMAP rahasia", mail.ErrNotFound))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ErrNotFound harus 404, dapat %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "rahasia") || !strings.Contains(rec.Body.String(), "pesan atau folder tidak ditemukan") {
		t.Fatalf("respons 404 tidak boleh membocorkan detail IMAP: %s", rec.Body.String())
	}
}

func TestMailRateLimitProbeAndAutoconfig(t *testing.T) {
	srv, cookie, cleanup := setupTestServerWithCookie(t)
	defer cleanup()

	badProbe := `{"email":"a@example.test","imap_host":"169.254.169.254","imap_port":993,"imap_security":"tls",
		"smtp_host":"169.254.169.254","smtp_port":465,"smtp_security":"tls","username":"a","password":"x"}`
	for i := range 10 {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/accounts/test", badProbe, cookie))
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("probe ke-%d tidak boleh terkena rate limit lebih awal", i+1)
		}
	}
	rec := httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/accounts/test", badProbe, cookie))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("probe ke-11 harus 429, dapat %d %s", rec.Code, rec.Body.String())
	}

	// Gunakan email invalid agar tidak memicu lookup DNS eksternal selama pengujian rate limit
	badAuto := `{"email":"bukan-email"}`
	for i := range 20 {
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/autoconfig", badAuto, cookie))
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("autoconfig ke-%d tidak boleh terkena rate limit lebih awal", i+1)
		}
	}
	rec = httptest.NewRecorder()
	srv.server.Handler.ServeHTTP(rec, mailRequest(http.MethodPost, "/api/mail/autoconfig", badAuto, cookie))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("autoconfig ke-21 harus 429, dapat %d %s", rec.Code, rec.Body.String())
	}
}
