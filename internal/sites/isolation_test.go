package sites

import (
	"regexp"
	"strings"
	"testing"

	"fikpanel/internal/store"
)

func TestSiteUnixUserDeterminismAndBounds(t *testing.T) {
	reValid := regexp.MustCompile(`^fik_[a-z0-9_]+_[0-9a-f]{6}$`)

	cases := []string{
		"example.com",
		"Example.COM",
		"*.sub.example.co.id",
		"super-long-enterprise-tenant-prefix-alpha.production.example.com",
		"super-long-enterprise-tenant-prefix-beta.production.example.com",
	}
	for _, dom := range cases {
		u := SiteUnixUser(dom)
		if !reValid.MatchString(u) {
			t.Errorf("SiteUnixUser(%q) = %q tidak cocok format POSIX aman", dom, u)
		}
		if len(u) > 31 {
			t.Errorf("SiteUnixUser(%q) = %q melebihi batas 31 karakter (%d)", dom, u, len(u))
		}
	}

	// Normalisasi huruf besar dan wildcard harus menghasilkan pengguna yang sama
	if SiteUnixUser("Example.COM") != SiteUnixUser("example.com") {
		t.Error("SiteUnixUser harus deterministik tanpa peka huruf besar/kecil")
	}

	// Dua domain panjang berawalan identik tidak boleh bentrok berkat akhiran hash SHA-256
	uAlpha := SiteUnixUser("super-long-enterprise-tenant-prefix-alpha.production.example.com")
	uBeta := SiteUnixUser("super-long-enterprise-tenant-prefix-beta.production.example.com")
	if uAlpha == uBeta {
		t.Errorf("terjadi bentrokan SiteUnixUser pada domain panjang: %q == %q", uAlpha, uBeta)
	}
}

func TestIsSharedSystemRoot(t *testing.T) {
	for _, shared := range []string{
		"/", "/var/www", "/var/www/html", "/home/fikpanel", "/home/fikpanel/web", "/www/wwwroot",
		"/opt/fikpanel", "/opt/fikpanel/data", "/var/lib/fikpanel", "/var/lib/fikpanel/site-homes",
		"/var/lib/panel/data", "/etc/fikpanel", "/etc/nginx/conf.d", "/root/.ssh", "/usr/local/bin", "/run/php",
	} {
		if !IsSharedSystemRoot(shared) {
			t.Errorf("IsSharedSystemRoot(%q) seharusnya true", shared)
		}
	}
	for _, protected := range []string{
		"/opt/fikpanel/data", "/var/lib/fikpanel/site-homes", "/var/lib/panel", "/etc/nginx", "/root/.ssh", "/usr/share",
	} {
		if _, err := ValidateRootPath(protected); err == nil {
			t.Errorf("ValidateRootPath(%q) seharusnya menolak direktori sistem/panel terproteksi", protected)
		}
	}
	for _, dedicated := range []string{"/home/fikpanel/web/app.example.com", "/var/www/toko.id", "/www/wwwroot/blog.my.id"} {
		if IsSharedSystemRoot(dedicated) {
			t.Errorf("IsSharedSystemRoot(%q) seharusnya false", dedicated)
		}
		if _, err := ValidateRootPath(dedicated); err != nil {
			t.Errorf("ValidateRootPath(%q) seharusnya menerima direktori situs sah: %v", dedicated, err)
		}
	}
}

func TestRenderPHPPoolConfig(t *testing.T) {
	conf, err := RenderPHPPoolConfig("toko.example.com", "/home/fikpanel/web/toko.example.com", "8.3")
	if err != nil {
		t.Fatalf("RenderPHPPoolConfig gagal: %v", err)
	}
	u := SiteUnixUser("toko.example.com")
	mustContain := []string{
		"[" + u + "]",
		"user = " + u,
		"group = " + u,
		"listen = /run/php/fikpanel-" + u + ".sock",
		"listen.owner = www-data",
		"listen.group = www-data",
		"listen.mode = 0660",
		"pm = ondemand",
		"php_admin_value[open_basedir] = /home/fikpanel/web/toko.example.com:",
		"php_admin_value[session.save_path] = /var/lib/fikpanel/site-homes/" + u + "/sessions",
		"php_admin_value[upload_tmp_dir] = /var/lib/fikpanel/site-homes/" + u + "/tmp",
		"php_admin_flag[expose_php] = off",
		"php_admin_flag[allow_url_include] = off",
	}
	for _, s := range mustContain {
		if !strings.Contains(conf, s) {
			t.Errorf("konfigurasi pool PHP-FPM tidak memuat %q", s)
		}
	}

	// Tolak injeksi karakter baris baru atau titik koma pada domain/direktori
	if _, err := RenderPHPPoolConfig("bad\n[evil]", "/home/fikpanel/web/a", "8.3"); err == nil {
		t.Error("seharusnya menolak karakter baris baru pada domain")
	}
	if _, err := RenderPHPPoolConfig("ok.com", "/home/fikpanel/web/a;evil", "8.3"); err == nil {
		t.Error("seharusnya menolak titik koma pada projectDir")
	}
}

func TestPHPSocketForSiteFallback(t *testing.T) {
	site := &store.Site{Domain: "fallback.example.com", Kind: "php", PHPVersion: "8.3"}
	got := phpSocketForSite(site, true)
	if got != "/run/php/php8.3-fpm.sock" {
		t.Errorf("phpSocketForSite mock = %q; ingin /run/php/php8.3-fpm.sock", got)
	}
}

