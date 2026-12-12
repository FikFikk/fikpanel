package database

import (
	"strings"
	"testing"
)

func TestPmaSSOSessionSingleUseAndSafeJSEncoding(t *testing.T) {
	StorePmaSSOSession("tok-once-123", "appdb", "appuser", "SecPass</script><img src=x>")

	sess, ok := ConsumePmaSSOSession("tok-once-123")
	if !ok || sess.Database != "appdb" {
		t.Fatalf("konsumsi pertama sesi SSO seharusnya berhasil")
	}
	if _, ok2 := ConsumePmaSSOSession("tok-once-123"); ok2 {
		t.Fatalf("konsumsi kedua sesi SSO seharusnya ditolak (single-use)")
	}

	encoded := encodeSafeJSString("foo</script>\u2028bar")
	if strings.Contains(encoded, "</script>") {
		t.Fatalf("encodeSafeJSString masih mengandung </script>: %s", encoded)
	}
	if strings.Contains(encoded, "\u2028") {
		t.Fatalf("encodeSafeJSString masih mengandung U+2028 mentah")
	}

	stripped := stripPanelSessionCookie("panel_session=secret123; phpMyAdmin=abc; pma_lang=en")
	if strings.Contains(stripped, "panel_session") {
		t.Fatalf("stripPanelSessionCookie gagal menghapus panel_session: %s", stripped)
	}
	if !strings.Contains(stripped, "phpMyAdmin=abc") {
		t.Fatalf("stripPanelSessionCookie menghapus cookie phpMyAdmin yang sah: %s", stripped)
	}
}

func TestMySQLAndPostgresProvisionerEscaping(t *testing.T) {
	// MySQL backslash + single quote harus di-escape dengan urutan benar
	esc, err := escapeMySQLStringLiteral(`p\'OR 1=1--`)
	if err != nil {
		t.Fatalf("escapeMySQLStringLiteral gagal pada input valid: %v", err)
	}
	if esc != `p\\''OR 1=1--` {
		t.Fatalf("hasil escape MySQL tidak tepat: %q", esc)
	}
	if _, err := escapeMySQLStringLiteral("bad\npass"); err == nil {
		t.Fatalf("escapeMySQLStringLiteral seharusnya menolak newline")
	}

	// Host akses MySQL tidak valid wajib ditolak
	if isValidMySQLAccessHost("localhost' OR '1'='1") {
		t.Fatalf("isValidMySQLAccessHost seharusnya menolak kutip & spasi")
	}
	if !isValidMySQLAccessHost("%") || !isValidMySQLAccessHost("10.0.0.%") || !isValidMySQLAccessHost("192.168.1.5") {
		t.Fatalf("isValidMySQLAccessHost seharusnya menerima host/wildcard valid")
	}

	// PostgreSQL dollar-quoted password tidak dapat breakout dari $$ atau kutip tunggal
	pgLit, err := formatPostgresDollarQuoted("a$$; DROP DATABASE x; --'")
	if err != nil {
		t.Fatalf("formatPostgresDollarQuoted gagal: %v", err)
	}
	if !strings.HasPrefix(pgLit, "$fik_") || !strings.HasSuffix(pgLit, "$") {
		t.Fatalf("format dollar-quoting PostgreSQL tidak sesuai: %s", pgLit)
	}
	if _, err := formatPostgresDollarQuoted("bad\npass"); err == nil {
		t.Fatalf("formatPostgresDollarQuoted seharusnya menolak newline")
	}
}
