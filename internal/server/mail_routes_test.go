package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
