package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"fikpanel/internal/ai"
	"fikpanel/internal/appstore"
	"fikpanel/internal/cloudflare"
	"fikpanel/internal/cron"
	"fikpanel/internal/database"
	"fikpanel/internal/discovery"
	"fikpanel/internal/k8s"
	"fikpanel/internal/mail"
	"fikpanel/internal/mailserver"
	"fikpanel/internal/metrics"
	"fikpanel/internal/nginx"
	"fikpanel/internal/node"
	"fikpanel/internal/php"
	"fikpanel/internal/security"
	"fikpanel/internal/services"
	"fikpanel/internal/sites"
	"fikpanel/internal/store"
	"fikpanel/internal/system"
	"fikpanel/internal/terminal"
	"fikpanel/internal/waf"
	"fikpanel/web"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"
)

// Server mengelola siklus hidup HTTP router dan middleware unprivileged
type Server struct {
	mux              *http.ServeMux
	server           *http.Server
	store            *store.Store
	metrics          *metrics.Hub
	services         *services.Manager
	nginx            *nginx.Manager
	sites            *sites.Manager
	ai               *ai.Client
	tasks            *database.TaskManager
	cronMgr          *cron.Manager
	firewall         *security.Manager
	pm2              *node.Manager
	phpMgr           *php.Manager
	systemMgr        *system.Manager
	appStore         *appstore.Manager
	discoveryScanner *discovery.Scanner
	k8sClient        *k8s.Client
	waf              *waf.Manager
	cloudflare       *cloudflare.Client
	termSecrets      *terminal.SecretBox
	sshPool          *terminal.SSHPool
	mail             *mail.Service
	mailSrv          *mailserver.Manager
	// Rate limiter per user untuk probe akun dan autoconfig webmail
	mailLimMu         sync.Mutex
	mailProbeLim      map[int64]*rate.Limiter
	mailAutoconfigLim map[int64]*rate.Limiter
	limiter           *RateLimiter
	mcpLimiter        *RateLimiter
	webmailLimiter    *RateLimiter
	version          string

	// Cache preferensi panel di memori untuk pemeriksaan IP allowlist & durasi sesi cepat
	prefsMu     sync.RWMutex
	prefsCache  PanelPreferences
	prefsLoaded bool

	// devMode mengaktifkan proxy Vite HMR & aset dari disk lokal (hanya untuk pengembangan).
	devMode bool
	// credentialsFile adalah berkas kredensial awal yang dihapus setelah admin mengganti kata sandi.
	credentialsFile string
	// certs & redirectSrv aktif bila TLS panel dinyalakan (EnableTLS).
	certs       *certManager
	redirectSrv *http.Server

	// Server MCP (Model Context Protocol) Streamable HTTP untuk integrasi Google Antigravity
	mcpReadOnlySrv *mcp.Server
	mcpOperatorSrv *mcp.Server
	mcpHandler     http.Handler

	// bgCtx/bgCancel mengatur umur goroutine background (watchdog) hingga shutdown
	bgCtx    context.Context
	bgCancel context.CancelFunc
}

// SetVersion menetapkan nomor versi biner server yang sedang berjalan
func (s *Server) SetVersion(v string) {
	s.version = v
}

// SetDevMode mengaktifkan fitur khusus pengembangan. Di produksi proxy ke 127.0.0.1:5173 harus
// mati, karena pengguna lokal mana pun (mis. proses PHP www-data) dapat membuka port tersebut
// dan menyuntikkan JavaScript ke sesi administrator.
func (s *Server) SetDevMode(dev bool) {
	s.devMode = dev
}

// SetCredentialsFile menetapkan lokasi berkas kredensial awal (lihat paket credentials).
func (s *Server) SetCredentialsFile(path string) {
	s.credentialsFile = path
}

// EnableTLS menyalakan HTTPS pada port panel dengan sertifikat dari dir (self-signed otomatis bila
// belum ada). HTTP biasa dari luar host di-redirect ke HTTPS; HTTP dari loopback tetap dilayani untuk
// reverse proxy lokal dan health check updater. Mengembalikan deskripsi sertifikat untuk log.
func (s *Server) EnableTLS(dir string) (string, error) {
	cm, err := newCertManager(dir, func(format string, args ...any) {
		fmt.Printf("[fikpanel tls] "+format+"\n", args...)
	})
	if err != nil {
		return "", err
	}
	s.certs = cm
	s.redirectSrv = &http.Server{
		Handler:           http.HandlerFunc(redirectToHTTPS),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       15 * time.Second,
		ErrorLog:          quietServerLog(),
	}
	s.server.ErrorLog = quietServerLog()
	return fmt.Sprintf("%s; SHA-256 %s", cm.Describe(), cm.Fingerprint()), nil
}

// TLSEnabled melaporkan apakah panel melayani HTTPS.
func (s *Server) TLSEnabled() bool { return s.certs != nil }

// Version mengembalikan versi biner server aktif
func (s *Server) Version() string {
	if s.version == "" {
		return "0.9.4"
	}
	return s.version
}

// NewServer membuat instansiasi Server baru dengan routing terdaftar
func NewServer(s *store.Store, m *metrics.Hub, svc *services.Manager, port int) (*Server, error) {
	mux := http.NewServeMux()

	srv := &Server{
		mux:              mux,
		store:            s,
		metrics:          m,
		services:         svc,
		nginx:            nginx.NewManager(nginx.DefaultPaths(), s, s),
		tasks:            database.NewTaskManager(s),
		cronMgr:          cron.NewManager(s),
		firewall:         security.NewManager(s, port),
		pm2:              node.NewManager(),
		phpMgr:           php.NewManager(),
		systemMgr:        system.NewManager(),
		appStore:         appstore.NewManager(),
		discoveryScanner: discovery.NewScanner(),
		k8sClient:        k8s.NewClient(),
		waf:              waf.NewManager(s),
		cloudflare:       cloudflare.NewClient(s),
		termSecrets:      terminal.NewSecretBox(s),
		sshPool:          terminal.NewSSHPool(s, 5*time.Minute),
		limiter:           NewRateLimiter(),
		mcpLimiter:        NewRateLimiter(),
		webmailLimiter:    NewRateLimiterWithLimit(10),
		mailProbeLim:     make(map[int64]*rate.Limiter),
		mailAutoconfigLim: make(map[int64]*rate.Limiter),
	}
	srv.bgCtx, srv.bgCancel = context.WithCancel(context.Background())
	// Gateway webmail: dial IMAP/SMTP lewat guard IP anti-SSRF, proxy gambar lewat klien yang memblokir IP privat
	mailSvc, err := mail.NewService(mail.Options{
		Guard: func(ip net.IP) error {
			if isMetadataOrLinkLocalIP(ip) {
				return errors.New("alamat metadata/link-local diblokir")
			}
			return nil
		},
		HTTPClient: newSSRFSafeClient(10*time.Second, true, true),
		Hostname:   panelHostname(),
	})
	if err != nil {
		srv.bgCancel()
		return nil, fmt.Errorf("gagal inisialisasi webmail: %w", err)
	}
	srv.mail = mailSvc
	srv.sites = sites.NewManager(sites.DefaultPaths(), srv.nginx, s)
	srv.mailSrv = mailserver.NewManager(mailserver.Config{
		Store:     s,
		MailSvc:   srv.mail,
		PanelPort: port,
		PublicIPFunc: func(ctx context.Context) string {
			if srv.sites == nil {
				return ""
			}
			ips := srv.sites.ServerIPs(ctx)
			if len(ips) > 0 {
				return ips[0]
			}
			return ""
		},
		CFClientFactory: func(_ context.Context) (mailserver.CloudflareDNSClient, error) {
			if srv.cloudflare == nil {
				return nil, errors.New("klien Cloudflare belum diinisialisasi")
			}
			return srv.cloudflare, nil
		},
	})
	srv.cronMgr.SetFailureCallback(srv.notifyCronFailure)
	srv.cronMgr.Start(srv.bgCtx)
	srv.sshPool.StartJanitor(srv.bgCtx)
	srv.initDockerPersistence()
	// Migrasikan kredensial SSH plaintext lawas ke AES-256-GCM secara transparan di awal
	_ = srv.termSecrets.MigratePlaintextServers(srv.bgCtx)
	srv.ai = ai.NewClient(s, m, srv.nginx)
	srv.initMCPServers()

	srv.registerRoutes()

	// Mulai pencatat monitoring persisten dan prober Uptime & SSL di background
	srv.StartMonitoringRecorder(srv.bgCtx)
	srv.StartUptimeProber(srv.bgCtx)

	// Terapkan rantai middleware keamanan (termasuk isolasi subdomain webmail.<domain> & IP Allowlist)
	handler := srv.SecurityHeadersMiddleware(srv.IPAllowlistMiddleware(srv.WebmailHostIsolationMiddleware(srv.CSRFMiddleware(srv.mux))))

	srv.server = &http.Server{
		Addr:         fmt.Sprintf(":%d", port),
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 180 * time.Second,
		IdleTimeout:  60 * time.Second,
		// Gunakan bgCtx sebagai BaseContext agar koneksi streaming SSE langsung ditutup saat Shutdown
		BaseContext: func(_ net.Listener) context.Context {
			return srv.bgCtx
		},
	}

	return srv, nil
}

// registerRoutes mendaftarkan seluruh endpoint REST API dan handler aset statis Svelte
func (s *Server) registerRoutes() {
	// Endpoint pemeriksaan kesehatan (health check) publik
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})

	// Endpoint autentikasi publik & preferensi tampilan publik (untuk menyelaraskan tema/bahasa halaman Login)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("POST /api/auth/passkey/login/begin", s.handlePasskeyLoginBegin)
	s.mux.HandleFunc("POST /api/auth/passkey/login/finish", s.handlePasskeyLoginFinish)
	s.mux.HandleFunc("GET /api/settings/public", s.handleGetPublicSettings)
	// Halaman status publik mandiri & feed JSON (tanpa autentikasi)
	s.mux.HandleFunc("GET /api/status/public", s.handlePublicStatusJSON)
	s.mux.HandleFunc("GET /status", s.handlePublicStatusHTML)
	// Endpoint Webhook Push-to-Deploy publik (autentikasi secret 256-bit + verifikasi HMAC GitHub/GitLab)
	s.mux.HandleFunc("POST /api/webhooks/git/{id}/{secret}", s.handleGitWebhookDeploy)

	// Endpoint MCP Streamable HTTP (autentikasi Bearer Token 256-bit untuk Google Antigravity)
	s.mux.Handle("/mcp", http.HandlerFunc(s.handleMCP))

	// Endpoint terproteksi autentikasi sesi
	s.mux.Handle("GET /api/auth/me", s.AuthMiddleware(http.HandlerFunc(s.handleMe)))
	s.mux.Handle("GET /api/auth/users", s.AuthMiddleware(http.HandlerFunc(s.handleListPanelUsers)))
	s.mux.Handle("POST /api/auth/password", s.AuthMiddleware(http.HandlerFunc(s.handleUpdatePassword)))
	s.mux.Handle("GET /api/auth/2fa/status", s.AuthMiddleware(http.HandlerFunc(s.handleGet2FAStatus)))
	s.mux.Handle("POST /api/auth/2fa/setup", s.AuthMiddleware(http.HandlerFunc(s.handleSetup2FA)))
	s.mux.Handle("POST /api/auth/2fa/enable", s.AuthMiddleware(http.HandlerFunc(s.handleEnable2FA)))
	s.mux.Handle("POST /api/auth/2fa/disable", s.AuthMiddleware(http.HandlerFunc(s.handleDisable2FA)))
	s.mux.Handle("POST /api/auth/2fa/recovery-regenerate", s.AuthMiddleware(http.HandlerFunc(s.handleRegenerate2FARecovery)))
	s.mux.Handle("GET /api/auth/passkeys", s.AuthMiddleware(http.HandlerFunc(s.handleListPasskeys)))
	s.mux.Handle("POST /api/auth/passkey/register/begin", s.AuthMiddleware(http.HandlerFunc(s.handlePasskeyRegisterBegin)))
	s.mux.Handle("POST /api/auth/passkey/register/finish", s.AuthMiddleware(http.HandlerFunc(s.handlePasskeyRegisterFinish)))
	s.mux.Handle("DELETE /api/auth/passkeys/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeletePasskey)))
	s.mux.Handle("GET /api/auth/sessions", s.AuthMiddleware(http.HandlerFunc(s.handleListActiveSessions)))
	s.mux.Handle("DELETE /api/auth/sessions/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleRevokeSession)))
	s.mux.Handle("POST /api/auth/sessions/revoke-others", s.AuthMiddleware(http.HandlerFunc(s.handleRevokeOtherSessions)))
	s.mux.Handle("GET /api/settings/preferences", s.AuthMiddleware(http.HandlerFunc(s.handleGetPanelPreferences)))
	s.mux.Handle("PUT /api/settings/preferences", s.AuthMiddleware(http.HandlerFunc(s.handleUpdatePanelPreferences)))
	s.mux.Handle("GET /api/settings/tls", s.AuthMiddleware(http.HandlerFunc(s.handleGetPanelTLS)))
	s.mux.Handle("POST /api/settings/tls/custom", s.AuthMiddleware(http.HandlerFunc(s.handleInstallCustomPanelTLS)))
	s.mux.Handle("POST /api/settings/tls/self-signed", s.AuthMiddleware(http.HandlerFunc(s.handleResetSelfSignedTLS)))
	s.mux.Handle("POST /api/settings/tls/acme", s.AuthMiddleware(http.HandlerFunc(s.handleIssuePanelACMETLS)))
	s.mux.Handle("GET /api/ssl/dns-providers", s.AuthMiddleware(http.HandlerFunc(s.handleListACMEDNSProviders)))
	s.mux.Handle("POST /api/ssl/dns-providers/{provider}", s.AuthMiddleware(http.HandlerFunc(s.handleSaveACMEDNSProvider)))
	s.mux.Handle("GET /api/settings/system", s.AuthMiddleware(http.HandlerFunc(s.handleGetSettingsSystem)))
	s.mux.Handle("POST /api/settings/system/hostname", s.AuthMiddleware(http.HandlerFunc(s.handleSetHostname)))
	s.mux.Handle("POST /api/settings/system/timezone", s.AuthMiddleware(http.HandlerFunc(s.handleSetTimezone)))
	s.mux.Handle("POST /api/settings/system/restart", s.AuthMiddleware(http.HandlerFunc(s.handleRestartPanel)))
	s.mux.Handle("GET /api/settings/updater/status", s.AuthMiddleware(http.HandlerFunc(s.handleGetUpdaterStatus)))
	s.mux.Handle("GET /api/settings/updater/check", s.AuthMiddleware(http.HandlerFunc(s.handleCheckUpdaterRelease)))
	s.mux.Handle("POST /api/settings/updater/run", s.AuthMiddleware(http.HandlerFunc(s.handleRunUpdater)))
	s.mux.Handle("POST /api/settings/updater/autoupdate", s.AuthMiddleware(http.HandlerFunc(s.handleToggleAutoUpdate)))
	s.mux.Handle("GET /api/settings/backup/db", s.AuthMiddleware(http.HandlerFunc(s.handleDownloadDBBackup)))
	s.mux.Handle("GET /api/settings/config/export", s.AuthMiddleware(http.HandlerFunc(s.handleExportPanelConfig)))
	s.mux.Handle("POST /api/settings/config/import", s.AuthMiddleware(http.HandlerFunc(s.handleImportPanelConfig)))
	s.mux.Handle("PUT /api/webhooks/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateWebhook)))
	s.mux.Handle("POST /api/webhooks/{id}/test", s.AuthMiddleware(http.HandlerFunc(s.handleTestWebhook)))
	// Manajemen Token Akses MCP Server (Google Antigravity)
	s.mux.Handle("GET /api/mcp/tokens", s.AuthMiddleware(http.HandlerFunc(s.handleListMCPTokens)))
	s.mux.Handle("POST /api/mcp/tokens", s.AuthMiddleware(http.HandlerFunc(s.handleCreateMCPToken)))
	s.mux.Handle("PUT /api/mcp/tokens/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateMCPToken)))
	s.mux.Handle("DELETE /api/mcp/tokens/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteMCPToken)))
	s.mux.Handle("GET /api/metrics/live", s.AuthMiddleware(http.HandlerFunc(s.metrics.ServeHTTP)))
	s.mux.Handle("GET /api/overview", s.AuthMiddleware(http.HandlerFunc(s.handleOverview)))

	// Manajemen Layanan (Services)
	s.mux.Handle("GET /api/services", s.AuthMiddleware(http.HandlerFunc(s.handleListServices)))
	s.mux.Handle("POST /api/services/{unit}/action", s.AuthMiddleware(http.HandlerFunc(s.handleServiceAction)))
	s.mux.Handle("GET /api/services/{unit}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleGetServiceLogs)))
	s.mux.Handle("GET /api/services/{unit}/inspect", s.AuthMiddleware(http.HandlerFunc(s.handleInspectService)))

	// Manajemen Situs Web (Sites)
	s.mux.Handle("GET /api/sites", s.AuthMiddleware(http.HandlerFunc(s.handleListSites)))
	s.mux.Handle("POST /api/sites", s.AuthMiddleware(http.HandlerFunc(s.handleCreateSite)))
	s.mux.Handle("POST /api/sites/batch", s.AuthMiddleware(http.HandlerFunc(s.handleBatchCreateSites)))
	s.mux.Handle("GET /api/sites/meta", s.AuthMiddleware(http.HandlerFunc(s.handleSiteMeta)))
	s.mux.Handle("GET /api/sites/next-port", s.AuthMiddleware(http.HandlerFunc(s.handleNextFreeAppPort)))
	s.mux.Handle("POST /api/sites/check-domains", s.AuthMiddleware(http.HandlerFunc(s.handleCheckDomains)))
	s.mux.Handle("GET /api/sites/git/status", s.AuthMiddleware(http.HandlerFunc(s.handleGitStatus)))
	s.mux.Handle("GET /api/sites/git/avatar", s.AuthMiddleware(http.HandlerFunc(s.handleGitAvatar)))
	s.mux.Handle("POST /api/sites/git/connect", s.AuthMiddleware(http.HandlerFunc(s.handleGitConnect)))
	s.mux.Handle("POST /api/sites/git/device/start", s.AuthMiddleware(http.HandlerFunc(s.handleGitDeviceStart)))
	s.mux.Handle("POST /api/sites/git/device/poll", s.AuthMiddleware(http.HandlerFunc(s.handleGitDevicePoll)))
	s.mux.Handle("POST /api/sites/git/disconnect", s.AuthMiddleware(http.HandlerFunc(s.handleGitDisconnect)))
	s.mux.Handle("GET /api/sites/git/repos", s.AuthMiddleware(http.HandlerFunc(s.handleGitListRepos)))
	s.mux.Handle("GET /api/sites/git/branches", s.AuthMiddleware(http.HandlerFunc(s.handleGitListBranches)))
	s.mux.Handle("POST /api/sites/git/ssh-key", s.AuthMiddleware(http.HandlerFunc(s.handleGitSSHKey)))
	s.mux.Handle("GET /api/sites/backups/archives", s.AuthMiddleware(http.HandlerFunc(s.handleListSiteBackupArchives)))
	s.mux.Handle("POST /api/sites/backups/upload", s.AuthMiddleware(http.HandlerFunc(s.handleUploadSiteBackupArchive)))
	s.mux.HandleFunc("GET /api/sites/error-pages/preview", s.handlePreviewErrorPage)
	s.mux.Handle("GET /api/sites/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleGetSite)))
	s.mux.Handle("PUT /api/sites/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateSite)))
	s.mux.Handle("GET /api/sites/{id}/vhost", s.AuthMiddleware(http.HandlerFunc(s.handleSiteVhost)))
	s.mux.Handle("POST /api/sites/{id}/vhost", s.AuthMiddleware(http.HandlerFunc(s.handleSaveSiteVhost)))
	s.mux.Handle("GET /api/sites/{id}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleSiteLogs)))
	s.mux.Handle("POST /api/sites/{id}/logs/clear", s.AuthMiddleware(http.HandlerFunc(s.handleClearSingleSiteLogs)))
	s.mux.Handle("POST /api/sites/{id}/ssl", s.AuthMiddleware(http.HandlerFunc(s.handleSiteSSL)))
	s.mux.Handle("POST /api/sites/{id}/ssl/custom", s.AuthMiddleware(http.HandlerFunc(s.handleSiteCustomSSL)))
	s.mux.Handle("GET /api/sites/{id}/ssl/certs", s.AuthMiddleware(http.HandlerFunc(s.handleSiteGetCerts)))
	s.mux.Handle("GET /api/sites/{id}/laravel-admin", s.AuthMiddleware(http.HandlerFunc(s.handleGetSiteLaravelAdmin)))
	s.mux.Handle("GET /api/sites/deploy-progress", s.AuthMiddleware(http.HandlerFunc(s.handleGetSiteDeployProgress)))
	s.mux.Handle("POST /api/sites/{id}/laravel-admin", s.AuthMiddleware(http.HandlerFunc(s.handleSaveSiteLaravelAdmin)))
	s.mux.Handle("POST /api/sites/{id}/laravel/scheduler", s.AuthMiddleware(http.HandlerFunc(s.handleToggleLaravelScheduler)))
	s.mux.Handle("POST /api/sites/{id}/laravel/optimize", s.AuthMiddleware(http.HandlerFunc(s.handleOptimizeLaravelSite)))
	s.mux.Handle("GET /api/sites/{id}/laravel/readiness", s.AuthMiddleware(http.HandlerFunc(s.handleGetLaravelReadiness)))
	s.mux.Handle("POST /api/sites/{id}/laravel/install-extensions", s.AuthMiddleware(http.HandlerFunc(s.handleInstallLaravelExtensions)))
	s.mux.Handle("POST /api/sites/{id}/laravel/queue", s.AuthMiddleware(http.HandlerFunc(s.handleToggleLaravelQueueWorker)))
	s.mux.Handle("GET /api/sites/{id}/env", s.AuthMiddleware(http.HandlerFunc(s.handleGetSiteEnv)))
	s.mux.Handle("PUT /api/sites/{id}/env", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateSiteEnv)))
	s.mux.Handle("POST /api/sites/{id}/process/action", s.AuthMiddleware(http.HandlerFunc(s.handleSiteProcessAction)))
	s.mux.Handle("GET /api/sites/{id}/process/logs", s.AuthMiddleware(http.HandlerFunc(s.handleSiteProcessLogs)))
	s.mux.Handle("GET /api/sites/{id}/deploy", s.AuthMiddleware(http.HandlerFunc(s.handleGetSiteDeployInfo)))
	s.mux.Handle("PUT /api/sites/{id}/deploy/config", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateSiteDeployConfig)))
	s.mux.Handle("POST /api/sites/{id}/deploy/rollback", s.AuthMiddleware(http.HandlerFunc(s.handleSiteDeployRollback)))
	s.mux.Handle("POST /api/sites/{id}/git-pull", s.AuthMiddleware(http.HandlerFunc(s.handleSiteGitPull)))
	s.mux.Handle("POST /api/sites/{id}/backup", s.AuthMiddleware(http.HandlerFunc(s.handleBackupSite)))
	s.mux.Handle("POST /api/sites/{id}/isolate", s.AuthMiddleware(http.HandlerFunc(s.handleIsolateSite)))
	s.mux.Handle("POST /api/sites/{id}/toggle", s.AuthMiddleware(http.HandlerFunc(s.handleToggleSite)))
	s.mux.Handle("DELETE /api/sites/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteSite)))

	// Deteksi & Manajemen Software Sistem
	s.mux.Handle("GET /api/system/software", s.AuthMiddleware(http.HandlerFunc(s.handleListSoftware)))
	s.mux.Handle("POST /api/system/software/install", s.AuthMiddleware(http.HandlerFunc(s.handleInstallSoftware)))

	// Audit Log Keamanan
	s.mux.Handle("GET /api/audit", s.AuthMiddleware(http.HandlerFunc(s.handleListAudit)))

	// Terminal Web Aman (PTY WebSocket, SSE Streaming, Auto-complete) & Remote SSH Manager
	s.mux.Handle("GET /api/terminal/ws", s.AuthMiddleware(http.HandlerFunc(s.handleTerminalWS)))
	s.mux.Handle("POST /api/terminal/exec", s.AuthMiddleware(http.HandlerFunc(s.handleTerminalExec)))
	s.mux.Handle("POST /api/terminal/exec/stream", s.AuthMiddleware(http.HandlerFunc(s.handleTerminalExecStream)))
	s.mux.Handle("POST /api/terminal/complete", s.AuthMiddleware(http.HandlerFunc(s.handleTerminalComplete)))
	s.mux.Handle("GET /api/terminal/servers", s.AuthMiddleware(http.HandlerFunc(s.handleListTerminalServers)))
	s.mux.Handle("POST /api/terminal/servers", s.AuthMiddleware(http.HandlerFunc(s.handleCreateTerminalServer)))
	s.mux.Handle("PUT /api/terminal/servers/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateTerminalServer)))
	s.mux.Handle("DELETE /api/terminal/servers/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteTerminalServer)))
	s.mux.Handle("DELETE /api/terminal/servers/{id}/host-key", s.AuthMiddleware(http.HandlerFunc(s.handleResetTerminalHostKey)))
	s.mux.Handle("POST /api/terminal/servers/test", s.AuthMiddleware(http.HandlerFunc(s.handleTestTerminalServer)))
	s.mux.Handle("GET /api/terminal/commands", s.AuthMiddleware(http.HandlerFunc(s.handleListTerminalCommands)))
	s.mux.Handle("POST /api/terminal/commands", s.AuthMiddleware(http.HandlerFunc(s.handleCreateTerminalCommand)))
	s.mux.Handle("PUT /api/terminal/commands/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateTerminalCommand)))
	s.mux.Handle("DELETE /api/terminal/commands/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteTerminalCommand)))

	// Penjadwal Tugas (Cron Jobs)
	s.mux.Handle("GET /api/cron/jobs", s.AuthMiddleware(http.HandlerFunc(s.handleListCronJobs)))
	s.mux.Handle("GET /api/cron/system", s.AuthMiddleware(http.HandlerFunc(s.handleListSystemCrons)))
	s.mux.Handle("POST /api/cron/jobs", s.AuthMiddleware(http.HandlerFunc(s.handleCreateCronJob)))
	s.mux.Handle("PUT /api/cron/jobs/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateCronJob)))
	s.mux.Handle("POST /api/cron/jobs/{id}/toggle", s.AuthMiddleware(http.HandlerFunc(s.handleToggleCronJob)))
	s.mux.Handle("DELETE /api/cron/jobs/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteCronJob)))
	s.mux.Handle("POST /api/cron/jobs/{id}/run", s.AuthMiddleware(http.HandlerFunc(s.handleRunCronJobNow)))
	s.mux.Handle("POST /api/cron/jobs/{id}/stop", s.AuthMiddleware(http.HandlerFunc(s.handleStopCronJob)))
	s.mux.Handle("GET /api/cron/jobs/{id}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleListCronLogs)))
	s.mux.Handle("DELETE /api/cron/jobs/{id}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleClearCronDBLogs)))
	s.mux.Handle("GET /api/cron/jobs/{id}/file-log", s.AuthMiddleware(http.HandlerFunc(s.handleGetCronJobFileLog)))
	s.mux.Handle("POST /api/cron/jobs/{id}/file-log/clear", s.AuthMiddleware(http.HandlerFunc(s.handleClearCronJobFileLog)))

	// Backup & Arsip (S3 & Lokal)
	s.mux.Handle("GET /api/backups", s.AuthMiddleware(http.HandlerFunc(s.handleListBackups)))
	s.mux.Handle("POST /api/backups", s.AuthMiddleware(http.HandlerFunc(s.handleCreateBackupConfig)))
	s.mux.Handle("DELETE /api/backups/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteBackupConfig)))
	s.mux.Handle("POST /api/backups/{id}/run", s.AuthMiddleware(http.HandlerFunc(s.handleRunBackupNow)))
	s.mux.Handle("GET /api/backups/{id}/records", s.AuthMiddleware(http.HandlerFunc(s.handleListBackupRecords)))
	s.mux.Handle("GET /api/backups/records/{record_id}/download", s.AuthMiddleware(http.HandlerFunc(s.handleDownloadBackupRecord)))
	s.mux.Handle("DELETE /api/backups/records/{record_id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteBackupRecord)))

	// Firewall UFW Guard & Extended Port Rules
	s.mux.Handle("GET /api/firewall/status", s.AuthMiddleware(http.HandlerFunc(s.handleGetFirewallStatus)))
	s.mux.Handle("GET /api/firewall/extended", s.AuthMiddleware(http.HandlerFunc(s.handleGetExtendedFirewallStatus)))
	s.mux.Handle("POST /api/firewall/toggle", s.AuthMiddleware(http.HandlerFunc(s.handleToggleFirewall)))
	s.mux.Handle("POST /api/firewall/default-policy", s.AuthMiddleware(http.HandlerFunc(s.handleSetFirewallDefaultPolicy)))
	s.mux.Handle("POST /api/firewall/rules", s.AuthMiddleware(http.HandlerFunc(s.handleAddFirewallRule)))
	s.mux.Handle("POST /api/firewall/rules/extended", s.AuthMiddleware(http.HandlerFunc(s.handleAddExtendedPortRule)))
	s.mux.Handle("POST /api/firewall/rules/batch-delete", s.AuthMiddleware(http.HandlerFunc(s.handleBatchDeleteFirewallRules)))
	s.mux.Handle("DELETE /api/firewall/rules/{number}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteFirewallRule)))
	s.mux.Handle("POST /api/firewall/icmp", s.AuthMiddleware(http.HandlerFunc(s.handleToggleICMP)))
	s.mux.Handle("POST /api/firewall/logs/clear", s.AuthMiddleware(http.HandlerFunc(s.handleClearSiteLogs)))

	// Security Center: Overview, SSH & Keys, Brute Force Persisten, Hardening, Fail2Ban, FIM & Audit Scanner
	s.mux.Handle("GET /api/security/overview", s.AuthMiddleware(http.HandlerFunc(s.handleGetSecurityOverview)))
	s.mux.Handle("GET /api/security/ssh", s.AuthMiddleware(http.HandlerFunc(s.handleGetSSHConfig)))
	s.mux.Handle("POST /api/security/ssh", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateSSHConfig)))
	s.mux.Handle("GET /api/security/ssh/stats", s.AuthMiddleware(http.HandlerFunc(s.handleGetSSHStats)))
	s.mux.Handle("POST /api/security/ssh/restart", s.AuthMiddleware(http.HandlerFunc(s.handleRestartSSHService)))
	s.mux.Handle("GET /api/security/ssh/keys", s.AuthMiddleware(http.HandlerFunc(s.handleListSSHKeys)))
	s.mux.Handle("POST /api/security/ssh/keys", s.AuthMiddleware(http.HandlerFunc(s.handleAddSSHKey)))
	s.mux.Handle("DELETE /api/security/ssh/keys/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleRemoveSSHKey)))
	s.mux.Handle("GET /api/security/ssh/accounts", s.AuthMiddleware(http.HandlerFunc(s.handleGetSystemAccounts)))
	s.mux.Handle("POST /api/security/ssh/accounts/{user}/toggle", s.AuthMiddleware(http.HandlerFunc(s.handleToggleAccountLock)))
	s.mux.Handle("POST /api/security/fix", s.AuthMiddleware(http.HandlerFunc(s.handleApplySecurityFix)))
	s.mux.Handle("GET /api/security/bruteforce", s.AuthMiddleware(http.HandlerFunc(s.handleGetBruteForce)))
	s.mux.Handle("POST /api/security/bruteforce/config", s.AuthMiddleware(http.HandlerFunc(s.handleSaveBruteForceConfig)))
	s.mux.Handle("POST /api/security/bruteforce/whitelist", s.AuthMiddleware(http.HandlerFunc(s.handleAddWhitelistIP)))
	s.mux.Handle("POST /api/security/bruteforce/whitelist/remove", s.AuthMiddleware(http.HandlerFunc(s.handleRemoveWhitelistIPBody)))
	s.mux.Handle("DELETE /api/security/bruteforce/whitelist/{ip}", s.AuthMiddleware(http.HandlerFunc(s.handleRemoveWhitelistIP)))
	s.mux.Handle("POST /api/security/bruteforce/blacklist", s.AuthMiddleware(http.HandlerFunc(s.handleAddBlacklistIP)))
	s.mux.Handle("POST /api/security/bruteforce/blacklist/remove", s.AuthMiddleware(http.HandlerFunc(s.handleRemoveBlacklistIPBody)))
	s.mux.Handle("DELETE /api/security/bruteforce/blacklist/{ip}", s.AuthMiddleware(http.HandlerFunc(s.handleRemoveBlacklistIP)))
	s.mux.Handle("GET /api/security/hardening", s.AuthMiddleware(http.HandlerFunc(s.handleGetHardeningStatus)))
	s.mux.Handle("POST /api/security/hardening/sysctl", s.AuthMiddleware(http.HandlerFunc(s.handleToggleSysctlParam)))
	s.mux.Handle("POST /api/security/hardening/compiler", s.AuthMiddleware(http.HandlerFunc(s.handleToggleCompilerAccess)))
	s.mux.Handle("GET /api/security/hardening/fim", s.AuthMiddleware(http.HandlerFunc(s.handleCheckFIMIntegrity)))
	s.mux.Handle("POST /api/security/hardening/fim/baseline", s.AuthMiddleware(http.HandlerFunc(s.handleCreateFIMBaseline)))
	s.mux.Handle("DELETE /api/security/hardening/fim", s.AuthMiddleware(http.HandlerFunc(s.handleDisableFIM)))
	s.mux.Handle("GET /api/security/fail2ban", s.AuthMiddleware(http.HandlerFunc(s.handleGetFail2BanStatus)))
	s.mux.Handle("POST /api/security/fail2ban/service", s.AuthMiddleware(http.HandlerFunc(s.handleControlFail2BanService)))
	s.mux.Handle("POST /api/security/fail2ban/ban", s.AuthMiddleware(http.HandlerFunc(s.handleBanFail2BanIP)))
	s.mux.Handle("POST /api/security/fail2ban/unban", s.AuthMiddleware(http.HandlerFunc(s.handleUnbanFail2BanIP)))
	s.mux.Handle("POST /api/security/scan", s.AuthMiddleware(http.HandlerFunc(s.handleRunSecurityScan)))
	s.mux.Handle("GET /api/security/scan/latest", s.AuthMiddleware(http.HandlerFunc(s.handleGetLatestSecurityScan)))

	// Node.js & PM2 Management
	s.mux.Handle("GET /api/node/status", s.AuthMiddleware(http.HandlerFunc(s.handleGetNodeStatus)))
	s.mux.Handle("GET /api/node/processes", s.AuthMiddleware(http.HandlerFunc(s.handleListNodeProcesses)))
	s.mux.Handle("POST /api/node/processes/start", s.AuthMiddleware(http.HandlerFunc(s.handleStartNodeProcess)))
	s.mux.Handle("POST /api/node/processes/{id}/{action}", s.AuthMiddleware(http.HandlerFunc(s.handleControlNodeProcess)))
	s.mux.Handle("GET /api/node/processes/{id}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleGetNodeProcessLogs)))

	// DNS Management
	s.mux.Handle("GET /api/dns/zones", s.AuthMiddleware(http.HandlerFunc(s.handleListDNSZones)))
	s.mux.Handle("POST /api/dns/zones", s.AuthMiddleware(http.HandlerFunc(s.handleCreateDNSZone)))
	s.mux.Handle("DELETE /api/dns/zones/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteDNSZone)))
	s.mux.Handle("GET /api/dns/zones/{id}/records", s.AuthMiddleware(http.HandlerFunc(s.handleListDNSRecords)))
	s.mux.Handle("POST /api/dns/records", s.AuthMiddleware(http.HandlerFunc(s.handleCreateDNSRecord)))
	s.mux.Handle("DELETE /api/dns/records/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteDNSRecord)))

	// PHP Multi-version & FPM
	s.mux.Handle("GET /api/php/versions", s.AuthMiddleware(http.HandlerFunc(s.handleListPHPVersions)))
	s.mux.Handle("GET /api/php/versions/{version}/detail", s.AuthMiddleware(http.HandlerFunc(s.handleGetPHPVersionDetail)))
	s.mux.Handle("POST /api/php/versions/{version}/service", s.AuthMiddleware(http.HandlerFunc(s.handleControlPHPService)))
	s.mux.Handle("POST /api/php/versions/{version}/set-default", s.AuthMiddleware(http.HandlerFunc(s.handleSetDefaultPHPCLI)))
	s.mux.Handle("POST /api/php/versions/{version}/restart", s.AuthMiddleware(http.HandlerFunc(s.handleRestartPHPFPM)))
	s.mux.Handle("POST /api/php/versions/{version}/settings", s.AuthMiddleware(http.HandlerFunc(s.handleUpdatePHPSetting)))
	s.mux.Handle("POST /api/php/versions/{version}/save-config", s.AuthMiddleware(http.HandlerFunc(s.handleSavePHPConfigBatch)))
	s.mux.Handle("POST /api/php/versions/{version}/save-fpm", s.AuthMiddleware(http.HandlerFunc(s.handleSavePHPFpmBatch)))
	s.mux.Handle("POST /api/php/versions/{version}/disabled-functions", s.AuthMiddleware(http.HandlerFunc(s.handleUpdatePHPDisabledFunctions)))
	s.mux.Handle("GET /api/php/versions/{version}/raw-ini", s.AuthMiddleware(http.HandlerFunc(s.handleGetPHPRawIni)))
	s.mux.Handle("POST /api/php/versions/{version}/raw-ini", s.AuthMiddleware(http.HandlerFunc(s.handleSavePHPRawIni)))
	s.mux.Handle("GET /api/php/versions/{version}/raw-fpm", s.AuthMiddleware(http.HandlerFunc(s.handleGetPHPRawFpm)))
	s.mux.Handle("POST /api/php/versions/{version}/raw-fpm", s.AuthMiddleware(http.HandlerFunc(s.handleSavePHPRawFpm)))
	s.mux.Handle("GET /api/php/versions/{version}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleGetPHPLogs)))
	s.mux.Handle("POST /api/php/versions/{version}/logs/clear", s.AuthMiddleware(http.HandlerFunc(s.handleClearPHPLogs)))
	s.mux.Handle("GET /api/php/versions/{version}/phpinfo", s.AuthMiddleware(http.HandlerFunc(s.handleGetPHPInfo)))
	s.mux.Handle("POST /api/php/versions/{version}/extensions/install", s.AuthMiddleware(http.HandlerFunc(s.handleInstallPHPExtension)))
	s.mux.Handle("POST /api/php/versions/{version}/extensions/uninstall", s.AuthMiddleware(http.HandlerFunc(s.handleUninstallPHPExtension)))
	s.mux.Handle("POST /api/php/sites/{site_id}/switch", s.AuthMiddleware(http.HandlerFunc(s.handleSwitchSitePHPVersion)))

	// Webhooks & Alerts
	s.mux.Handle("GET /api/webhooks", s.AuthMiddleware(http.HandlerFunc(s.handleListWebhooks)))
	s.mux.Handle("POST /api/webhooks", s.AuthMiddleware(http.HandlerFunc(s.handleCreateWebhook)))
	s.mux.Handle("DELETE /api/webhooks/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteWebhook)))

	// System Operations Console: Host Overview, Processes, Network, Swap/Memory, Cleaner, Updates & Diagnostics
	s.mux.Handle("GET /api/system/overview", s.AuthMiddleware(http.HandlerFunc(s.handleGetSystemOverview)))
	s.mux.Handle("POST /api/system/disk-hogs", s.AuthMiddleware(http.HandlerFunc(s.handleAnalyzeDiskHogs)))
	s.mux.Handle("POST /api/system/reboot", s.AuthMiddleware(http.HandlerFunc(s.handleRebootHost)))
	s.mux.Handle("GET /api/system/processes", s.AuthMiddleware(http.HandlerFunc(s.handleListSystemProcesses)))
	s.mux.Handle("GET /api/system/processes/{pid}", s.AuthMiddleware(http.HandlerFunc(s.handleInspectSystemProcess)))
	s.mux.Handle("POST /api/system/processes/{pid}/kill", s.AuthMiddleware(http.HandlerFunc(s.handleKillSystemProcess)))
	s.mux.Handle("POST /api/system/processes/{pid}/renice", s.AuthMiddleware(http.HandlerFunc(s.handleReniceSystemProcess)))
	s.mux.Handle("GET /api/system/ports", s.AuthMiddleware(http.HandlerFunc(s.handleListListeningPorts)))
	s.mux.Handle("GET /api/system/memory", s.AuthMiddleware(http.HandlerFunc(s.handleGetMemoryStatus)))
	s.mux.Handle("POST /api/system/memory/swap", s.AuthMiddleware(http.HandlerFunc(s.handleCreateSwapfile)))
	s.mux.Handle("DELETE /api/system/memory/swap", s.AuthMiddleware(http.HandlerFunc(s.handleRemoveSwapfile)))
	s.mux.Handle("POST /api/system/memory/tuning", s.AuthMiddleware(http.HandlerFunc(s.handleSetMemoryTuning)))
	s.mux.Handle("POST /api/system/memory/drop-cache", s.AuthMiddleware(http.HandlerFunc(s.handleDropRAMCaches)))
	s.mux.Handle("GET /api/system/cleaner/scan", s.AuthMiddleware(http.HandlerFunc(s.handleScanSystemJunk)))
	s.mux.Handle("POST /api/system/cleaner/clean", s.AuthMiddleware(http.HandlerFunc(s.handleCleanSystemJunk)))
	s.mux.Handle("GET /api/system/updates", s.AuthMiddleware(http.HandlerFunc(s.handleGetSystemUpdates)))
	s.mux.Handle("POST /api/system/updates/apply-security", s.AuthMiddleware(http.HandlerFunc(s.handleApplySecurityUpdates)))
	s.mux.Handle("GET /api/system/diagnostics", s.AuthMiddleware(http.HandlerFunc(s.handleGetSystemDiagnostics)))

	// Software App Store, Stack Bundles, Service Control & APT Toolkit
	s.mux.Handle("GET /api/appstore/catalog", s.AuthMiddleware(http.HandlerFunc(s.handleListAppStore)))
	s.mux.Handle("GET /api/appstore/bundles", s.AuthMiddleware(http.HandlerFunc(s.handleListAppBundles)))
	s.mux.Handle("POST /api/appstore/bundles/{id}/install", s.AuthMiddleware(http.HandlerFunc(s.handleInstallAppBundle)))
	s.mux.Handle("GET /api/appstore/search", s.AuthMiddleware(http.HandlerFunc(s.handleSearchAppStore)))
	s.mux.Handle("GET /api/appstore/upgradable", s.AuthMiddleware(http.HandlerFunc(s.handleListAppUpgradable)))
	s.mux.Handle("GET /api/appstore/inspect/{name}", s.AuthMiddleware(http.HandlerFunc(s.handleInspectAppPackage)))
	s.mux.Handle("POST /api/appstore/apt-update", s.AuthMiddleware(http.HandlerFunc(s.handleAptUpdate)))
	s.mux.Handle("POST /api/appstore/install/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleInstallApp)))
	s.mux.Handle("POST /api/appstore/upgrade/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpgradeApp)))
	s.mux.Handle("POST /api/appstore/uninstall/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUninstallApp)))
	s.mux.Handle("POST /api/appstore/service/{id}/{action}", s.AuthMiddleware(http.HandlerFunc(s.handleControlAppService)))
	s.mux.Handle("GET /api/appstore/tasks", s.AuthMiddleware(http.HandlerFunc(s.handleListAppTasks)))
	s.mux.Handle("GET /api/appstore/tasks/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleGetAppTask)))

	// Persistent System Monitor History, Analytics, Export & Threshold Alerts
	s.mux.Handle("GET /api/monitor/config", s.AuthMiddleware(http.HandlerFunc(s.handleGetMonitorConfig)))
	s.mux.Handle("POST /api/monitor/config", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateMonitorConfig)))
	s.mux.Handle("GET /api/monitor/history", s.AuthMiddleware(http.HandlerFunc(s.handleGetMonitorHistory)))
	s.mux.Handle("GET /api/monitor/history/export", s.AuthMiddleware(http.HandlerFunc(s.handleExportMonitorHistoryCSV)))
	s.mux.Handle("DELETE /api/monitor/history", s.AuthMiddleware(http.HandlerFunc(s.handleClearMonitorHistory)))
	s.mux.Handle("GET /api/monitor/alerts", s.AuthMiddleware(http.HandlerFunc(s.handleListMonitorAlerts)))
	s.mux.Handle("POST /api/monitor/alerts/thresholds", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateAlertThresholds)))
	s.mux.Handle("POST /api/monitor/alerts/ack-all", s.AuthMiddleware(http.HandlerFunc(s.handleAckAllMonitorAlerts)))
	s.mux.Handle("POST /api/monitor/alerts/{id}/ack", s.AuthMiddleware(http.HandlerFunc(s.handleAckMonitorAlert)))
	s.mux.Handle("DELETE /api/monitor/alerts", s.AuthMiddleware(http.HandlerFunc(s.handleClearMonitorAlerts)))

	// Uptime & SSL Monitor Terintegrasi
	s.mux.Handle("GET /api/uptime/monitors", s.AuthMiddleware(http.HandlerFunc(s.handleListUptimeMonitors)))
	s.mux.Handle("POST /api/uptime/monitors", s.AuthMiddleware(http.HandlerFunc(s.handleCreateUptimeMonitor)))
	s.mux.Handle("PUT /api/uptime/monitors/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateUptimeMonitor)))
	s.mux.Handle("DELETE /api/uptime/monitors/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteUptimeMonitor)))
	s.mux.Handle("POST /api/uptime/monitors/{id}/check", s.AuthMiddleware(http.HandlerFunc(s.handleCheckUptimeMonitorNow)))
	s.mux.Handle("GET /api/uptime/monitors/{id}/history", s.AuthMiddleware(http.HandlerFunc(s.handleGetUptimeMonitorHistory)))
	s.mux.Handle("POST /api/uptime/check-all", s.AuthMiddleware(http.HandlerFunc(s.handleCheckAllUptimeMonitors)))
	s.mux.Handle("POST /api/uptime/import-sites", s.AuthMiddleware(http.HandlerFunc(s.handleImportSitesToUptime)))

	// AI Copilot & Manajemen Provider LLM
	s.mux.Handle("GET /api/ai/providers", s.AuthMiddleware(http.HandlerFunc(s.handleListAIProviders)))
	s.mux.Handle("POST /api/ai/providers", s.AuthMiddleware(http.HandlerFunc(s.handleCreateAIProvider)))
	s.mux.Handle("PUT /api/ai/providers/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateAIProvider)))
	s.mux.Handle("DELETE /api/ai/providers/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteAIProvider)))
	s.mux.Handle("POST /api/ai/providers/{id}/default", s.AuthMiddleware(http.HandlerFunc(s.handleSetDefaultAIProvider)))
	s.mux.Handle("POST /api/ai/providers/test", s.AuthMiddleware(http.HandlerFunc(s.handleTestAIProvider)))

	// AI Riwayat Percakapan (Conversations & Messages)
	s.mux.Handle("GET /api/ai/conversations", s.AuthMiddleware(http.HandlerFunc(s.handleListAIConversations)))
	s.mux.Handle("POST /api/ai/conversations", s.AuthMiddleware(http.HandlerFunc(s.handleCreateAIConversation)))
	s.mux.Handle("DELETE /api/ai/conversations/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteAIConversation)))
	s.mux.Handle("DELETE /api/ai/conversations", s.AuthMiddleware(http.HandlerFunc(s.handleClearAIConversations)))
	s.mux.Handle("GET /api/ai/conversations/{id}/messages", s.AuthMiddleware(http.HandlerFunc(s.handleGetAIMessages)))
	s.mux.Handle("POST /api/ai/chat", s.AuthMiddleware(http.HandlerFunc(s.handleAIChat)))

	// Manajemen Berkas (File Manager)
	s.mux.Handle("GET /api/files/list", s.AuthMiddleware(http.HandlerFunc(s.handleListFiles)))
	s.mux.Handle("GET /api/files/read", s.AuthMiddleware(http.HandlerFunc(s.handleReadFile)))
	s.mux.Handle("POST /api/files/save", s.AuthMiddleware(http.HandlerFunc(s.handleSaveFile)))
	s.mux.Handle("POST /api/files/new", s.AuthMiddleware(http.HandlerFunc(s.handleNewFile)))
	s.mux.Handle("POST /api/files/rename", s.AuthMiddleware(http.HandlerFunc(s.handleRenameFile)))
	s.mux.Handle("POST /api/files/delete", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteFiles)))
	s.mux.Handle("POST /api/files/chmod", s.AuthMiddleware(http.HandlerFunc(s.handleChmodFile)))
	s.mux.Handle("POST /api/files/upload", s.AuthMiddleware(http.HandlerFunc(s.handleUploadFile)))
	s.mux.Handle("POST /api/files/paste", s.AuthMiddleware(http.HandlerFunc(s.handlePasteFiles)))
	s.mux.Handle("POST /api/files/compress", s.AuthMiddleware(http.HandlerFunc(s.handleCompressFiles)))
	s.mux.Handle("POST /api/files/remote-download", s.AuthMiddleware(http.HandlerFunc(s.handleRemoteDownload)))
	s.mux.Handle("POST /api/files/symlink", s.AuthMiddleware(http.HandlerFunc(s.handleCreateSymlink)))
	s.mux.Handle("POST /api/files/search-content", s.AuthMiddleware(http.HandlerFunc(s.handleSearchContent)))

	// Vault Step-Up Authentication (Biometrik/Passkey & Password Admin untuk membuka rahasia sensitif)
	s.mux.Handle("GET /api/auth/vault/status", s.AuthMiddleware(http.HandlerFunc(s.handleVaultStatus)))
	s.mux.Handle("POST /api/auth/vault/unlock/password", s.AuthMiddleware(http.HandlerFunc(s.handleVaultUnlockPassword)))
	s.mux.Handle("POST /api/auth/vault/unlock/passkey/begin", s.AuthMiddleware(http.HandlerFunc(s.handleVaultUnlockPasskeyBegin)))
	s.mux.Handle("POST /api/auth/vault/unlock/passkey/finish", s.AuthMiddleware(http.HandlerFunc(s.handleVaultUnlockPasskeyFinish)))
	s.mux.Handle("POST /api/auth/vault/lock", s.AuthMiddleware(http.HandlerFunc(s.handleVaultLock)))

	// Webmail (IMAP/SMTP) — semua rute wajib sesi, kecuali proxy gambar bertanda tangan HMAC
	auth := func(h http.HandlerFunc) http.Handler { return s.AuthMiddleware(h) }
	s.mux.Handle("GET /api/mail/accounts", auth(s.handleMailListAccounts))
	s.mux.Handle("POST /api/mail/accounts", auth(s.handleMailCreateAccount))
	s.mux.Handle("POST /api/mail/accounts/test", auth(s.handleMailTestAccount))
	s.mux.Handle("PUT /api/mail/accounts/{id}", auth(s.handleMailUpdateAccount))
	s.mux.Handle("DELETE /api/mail/accounts/{id}", auth(s.handleMailDeleteAccount))
	s.mux.Handle("POST /api/mail/autoconfig", auth(s.handleMailAutoconfig))
	s.mux.Handle("GET /api/mail/accounts/{id}/folders", auth(s.handleMailFolders))
	s.mux.Handle("GET /api/mail/accounts/{id}/messages", auth(s.handleMailListMessages))
	s.mux.Handle("GET /api/mail/accounts/{id}/messages/{uid}", auth(s.handleMailGetMessage))
	s.mux.Handle("GET /api/mail/accounts/{id}/messages/{uid}/attachments/{part}", auth(s.handleMailAttachment))
	s.mux.Handle("POST /api/mail/accounts/{id}/messages/flags", auth(s.handleMailFlags))
	s.mux.Handle("POST /api/mail/accounts/{id}/messages/move", auth(s.handleMailMove))
	s.mux.Handle("POST /api/mail/accounts/{id}/messages/delete", auth(s.handleMailDelete))
	s.mux.Handle("POST /api/mail/accounts/{id}/send", auth(s.handleMailSend))
	s.mux.Handle("POST /api/mail/accounts/{id}/drafts", auth(s.handleMailSaveDraft))
	s.mux.Handle("GET /api/mail/accounts/{id}/events", auth(s.handleMailEvents))
	s.mux.HandleFunc("GET /api/mail/img", s.handleMailImageProxy)

	// Admin Mail Server Stack (/api/mailserver/*) — wajib autentikasi admin dan header CSRF untuk mutasi
	s.registerMailServerRoutes()

	// Manajemen Database & Engine Terkelola (Database Command Center)
	s.mux.Handle("GET /api/databases/engines", s.AuthMiddleware(http.HandlerFunc(s.handleListEngines)))
	s.mux.Handle("POST /api/databases/install", s.AuthMiddleware(http.HandlerFunc(s.handleInstallDatabase)))
	s.mux.Handle("GET /api/databases/backups/download", s.AuthMiddleware(http.HandlerFunc(s.handleDownloadDbBackup)))
	s.mux.Handle("DELETE /api/databases/backups/file", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteDbBackup)))
	s.mux.Handle("GET /api/databases/redis/keys", s.AuthMiddleware(http.HandlerFunc(s.handleRedisKeys)))
	s.mux.Handle("GET /api/databases/redis/key", s.AuthMiddleware(http.HandlerFunc(s.handleRedisInspectKey)))
	s.mux.Handle("DELETE /api/databases/redis/key", s.AuthMiddleware(http.HandlerFunc(s.handleRedisDeleteKey)))
	s.mux.Handle("POST /api/databases/redis/flush", s.AuthMiddleware(http.HandlerFunc(s.handleRedisFlushDB)))
	s.mux.Handle("GET /api/databases/{engine}/list", s.AuthMiddleware(http.HandlerFunc(s.handleListDatabases)))
	s.mux.Handle("POST /api/databases/{engine}/create", s.AuthMiddleware(http.HandlerFunc(s.handleCreateDatabase)))
	s.mux.Handle("POST /api/databases/{engine}/sync", s.AuthMiddleware(http.HandlerFunc(s.handleSyncDatabases)))
	s.mux.Handle("POST /api/databases/{engine}/root-password", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateRootPassword)))
	s.mux.Handle("GET /api/databases/{engine}/telemetry", s.AuthMiddleware(http.HandlerFunc(s.handleDatabaseTelemetry)))
	s.mux.Handle("GET /api/databases/{engine}/processlist", s.AuthMiddleware(http.HandlerFunc(s.handleDatabaseProcesslist)))
	s.mux.Handle("POST /api/databases/{engine}/processlist/{pid}/kill", s.AuthMiddleware(http.HandlerFunc(s.handleKillDatabaseProcess)))
	s.mux.Handle("POST /api/databases/{engine}/tune", s.AuthMiddleware(http.HandlerFunc(s.handleTuneDatabaseEngine)))
	s.mux.Handle("GET /api/databases/{engine}/auto-backup", s.AuthMiddleware(http.HandlerFunc(s.handleGetAutoBackup)))
	s.mux.Handle("POST /api/databases/{engine}/auto-backup", s.AuthMiddleware(http.HandlerFunc(s.handleSetAutoBackup)))
	s.mux.Handle("DELETE /api/databases/{engine}/{name}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteDatabase)))
	s.mux.Handle("GET /api/databases/{engine}/{name}/secret", s.AuthMiddleware(http.HandlerFunc(s.handleRevealDatabaseSecret)))
	s.mux.Handle("PUT /api/databases/{engine}/{name}/password", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateDatabasePassword)))
	s.mux.Handle("POST /api/databases/{engine}/{name}/password", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateDatabasePassword)))
	s.mux.Handle("PUT /api/databases/{engine}/{name}/quota", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateDatabaseQuota)))
	s.mux.Handle("POST /api/databases/{engine}/{name}/dump", s.AuthMiddleware(http.HandlerFunc(s.handleDumpDatabase)))
	s.mux.Handle("GET /api/databases/{engine}/{name}/backups", s.AuthMiddleware(http.HandlerFunc(s.handleListDbBackups)))
	s.mux.Handle("POST /api/databases/{engine}/{name}/restore", s.AuthMiddleware(http.HandlerFunc(s.handleRestoreDatabase)))
	s.mux.Handle("GET /api/databases/{engine}/{name}/tables", s.AuthMiddleware(http.HandlerFunc(s.handleListDatabaseTables)))
	s.mux.Handle("POST /api/databases/{engine}/{name}/tables/optimize", s.AuthMiddleware(http.HandlerFunc(s.handleOptimizeDatabaseTables)))
	s.mux.Handle("POST /api/databases/{engine}/{name}/query", s.AuthMiddleware(http.HandlerFunc(s.handleExecuteDatabaseQuery)))
	s.mux.Handle("POST /api/databases/{engine}/service", s.AuthMiddleware(http.HandlerFunc(s.handleEngineService)))
	s.mux.Handle("POST /api/databases/{engine}/switch-version", s.AuthMiddleware(http.HandlerFunc(s.handleEngineSwitchVersion)))
	s.mux.Handle("GET /api/databases/{engine}/config", s.AuthMiddleware(http.HandlerFunc(s.handleEngineGetConfig)))
	s.mux.Handle("POST /api/databases/{engine}/config", s.AuthMiddleware(http.HandlerFunc(s.handleEngineSaveConfig)))
	s.mux.Handle("GET /api/databases/{engine}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleEngineLogs)))
	s.mux.Handle("GET /api/databases/webgui/status", s.AuthMiddleware(http.HandlerFunc(s.handleWebGuiStatus)))
	s.mux.Handle("POST /api/databases/webgui/sso", s.AuthMiddleware(http.HandlerFunc(s.handleWebGuiSSO)))
	s.mux.Handle("POST /api/databases/webgui/toggle-public", s.AuthMiddleware(http.HandlerFunc(s.handleWebGuiTogglePublic)))

	// Web Client Database Terintegrasi (wajib sesi login panel via AuthMiddleware)
	s.mux.Handle("/pma/", s.AuthMiddleware(http.HandlerFunc(s.handleBuiltinWebGuiClient)))
	s.mux.Handle("/phpmyadmin/", s.AuthMiddleware(http.HandlerFunc(s.handleBuiltinWebGuiClient)))
	s.mux.Handle("/phpMyAdmin/", s.AuthMiddleware(http.HandlerFunc(s.handleBuiltinWebGuiClient)))
	s.mux.HandleFunc("GET /pma/api/tables", s.handleBuiltinWebGuiTables)
	s.mux.HandleFunc("POST /pma/api/query", s.handleBuiltinWebGuiQuery)

	// Manajemen Docker Studio (Dedicated Workspace — Docker Desktop Grade)
	s.mux.Handle("GET /api/docker/status", s.AuthMiddleware(http.HandlerFunc(s.handleDockerStatus)))
	s.mux.Handle("GET /api/docker/disk-usage", s.AuthMiddleware(http.HandlerFunc(s.handleDockerDiskUsage)))
	s.mux.Handle("POST /api/docker/system/prune", s.AuthMiddleware(http.HandlerFunc(s.handleDockerSystemPrune)))
	s.mux.Handle("GET /api/docker/system-info", s.AuthMiddleware(http.HandlerFunc(s.handleDockerSystemInfo)))
	s.mux.Handle("GET /api/docker/config", s.AuthMiddleware(http.HandlerFunc(s.handleDockerGetConfig)))
	s.mux.Handle("POST /api/docker/config", s.AuthMiddleware(http.HandlerFunc(s.handleDockerSaveConfig)))
	s.mux.Handle("POST /api/docker/service/{action}", s.AuthMiddleware(http.HandlerFunc(s.handleDockerServiceControl)))
	s.mux.Handle("POST /api/docker/install", s.AuthMiddleware(http.HandlerFunc(s.handleDockerInstall)))
	s.mux.Handle("GET /api/docker/tasks/{id}/stream", s.AuthMiddleware(http.HandlerFunc(s.handleDockerStreamTask)))

	// Kontainer (CRUD, Bulk, Inspect, Recreate, Live Logs SSE, Shell WebSocket PTY)
	s.mux.Handle("GET /api/docker/containers", s.AuthMiddleware(http.HandlerFunc(s.handleDockerListContainers)))
	s.mux.Handle("POST /api/docker/containers", s.AuthMiddleware(http.HandlerFunc(s.handleDockerCreateContainer)))
	s.mux.Handle("POST /api/docker/containers/bulk", s.AuthMiddleware(http.HandlerFunc(s.handleDockerBulkContainers)))
	s.mux.Handle("GET /api/docker/containers/{id}/inspect", s.AuthMiddleware(http.HandlerFunc(s.handleDockerInspectContainer)))
	s.mux.Handle("POST /api/docker/containers/{id}/recreate", s.AuthMiddleware(http.HandlerFunc(s.handleDockerRecreateContainer)))
	s.mux.Handle("GET /api/docker/containers/{id}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleDockerContainerLogs)))
	s.mux.Handle("GET /api/docker/containers/{id}/logs/stream", s.AuthMiddleware(http.HandlerFunc(s.handleDockerContainerLogsStream)))
	s.mux.Handle("GET /api/docker/containers/{id}/exec/ws", s.AuthMiddleware(http.HandlerFunc(s.handleDockerContainerExecWS)))
	s.mux.Handle("POST /api/docker/containers/{id}/{action}", s.AuthMiddleware(http.HandlerFunc(s.handleDockerControlContainer)))

	// Citra (Images), Docker Hub API v2, Tag Explorer, Dockerfile Builder & Tar Import/Export
	s.mux.Handle("GET /api/docker/images", s.AuthMiddleware(http.HandlerFunc(s.handleDockerListImages)))
	s.mux.Handle("POST /api/docker/images/pull", s.AuthMiddleware(http.HandlerFunc(s.handleDockerPullImage)))
	s.mux.Handle("POST /api/docker/images/pull/stream", s.AuthMiddleware(http.HandlerFunc(s.handleDockerPullImageStream)))
	s.mux.Handle("POST /api/docker/images/build", s.AuthMiddleware(http.HandlerFunc(s.handleDockerBuildImage)))
	s.mux.Handle("POST /api/docker/images/tag", s.AuthMiddleware(http.HandlerFunc(s.handleDockerTagImage)))
	s.mux.Handle("POST /api/docker/images/prune", s.AuthMiddleware(http.HandlerFunc(s.handleDockerPruneImages)))
	s.mux.Handle("GET /api/docker/images/export", s.AuthMiddleware(http.HandlerFunc(s.handleDockerExportImage)))
	s.mux.Handle("POST /api/docker/images/load", s.AuthMiddleware(http.HandlerFunc(s.handleDockerLoadImage)))
	s.mux.Handle("GET /api/docker/images/search", s.AuthMiddleware(http.HandlerFunc(s.handleDockerSearchImages)))
	s.mux.Handle("GET /api/docker/hub/tags", s.AuthMiddleware(http.HandlerFunc(s.handleDockerHubTags)))
	s.mux.Handle("GET /api/docker/images/{id}/history", s.AuthMiddleware(http.HandlerFunc(s.handleDockerImageHistory)))
	s.mux.Handle("DELETE /api/docker/images/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDockerRemoveImage)))

	// Volume
	s.mux.Handle("GET /api/docker/volumes", s.AuthMiddleware(http.HandlerFunc(s.handleDockerListVolumes)))
	s.mux.Handle("POST /api/docker/volumes", s.AuthMiddleware(http.HandlerFunc(s.handleDockerCreateVolume)))
	s.mux.Handle("DELETE /api/docker/volumes/{name}", s.AuthMiddleware(http.HandlerFunc(s.handleDockerRemoveVolume)))
	s.mux.Handle("POST /api/docker/volumes/prune", s.AuthMiddleware(http.HandlerFunc(s.handleDockerPruneVolumes)))

	// Jaringan (Networks)
	s.mux.Handle("GET /api/docker/networks", s.AuthMiddleware(http.HandlerFunc(s.handleDockerListNetworks)))
	s.mux.Handle("POST /api/docker/networks", s.AuthMiddleware(http.HandlerFunc(s.handleDockerCreateNetwork)))
	s.mux.Handle("POST /api/docker/networks/prune", s.AuthMiddleware(http.HandlerFunc(s.handleDockerPruneNetworks)))
	s.mux.Handle("DELETE /api/docker/networks/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDockerRemoveNetwork)))

	// Docker Compose (Auto-Discovery Host + Full Lifecycle + Stack Logs)
	s.mux.Handle("GET /api/docker/compose", s.AuthMiddleware(http.HandlerFunc(s.handleDockerListCompose)))
	s.mux.Handle("POST /api/docker/compose/up", s.AuthMiddleware(http.HandlerFunc(s.handleDockerComposeUp)))
	s.mux.Handle("POST /api/docker/compose/down", s.AuthMiddleware(http.HandlerFunc(s.handleDockerComposeDown)))
	s.mux.Handle("POST /api/docker/compose/action", s.AuthMiddleware(http.HandlerFunc(s.handleDockerComposeAction)))
	s.mux.Handle("GET /api/docker/compose/logs", s.AuthMiddleware(http.HandlerFunc(s.handleDockerComposeLogs)))

	// One-Click Template
	s.mux.Handle("GET /api/docker/templates", s.AuthMiddleware(http.HandlerFunc(s.handleDockerGetTemplates)))
	s.mux.Handle("POST /api/docker/templates/deploy", s.AuthMiddleware(http.HandlerFunc(s.handleDockerDeployTemplate)))

	// Registri Privat
	s.mux.Handle("GET /api/docker/registries", s.AuthMiddleware(http.HandlerFunc(s.handleDockerListRegistries)))
	s.mux.Handle("POST /api/docker/registries", s.AuthMiddleware(http.HandlerFunc(s.handleDockerAddRegistry)))
	s.mux.Handle("DELETE /api/docker/registries/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDockerRemoveRegistry)))

	// Antrean Tugas Sistem & Streaming Log Real-time
	s.mux.Handle("GET /api/system/tasks", s.AuthMiddleware(http.HandlerFunc(s.handleListTasks)))
	s.mux.Handle("GET /api/system/tasks/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleGetTask)))
	s.mux.Handle("GET /api/system/tasks/{id}/stream", s.AuthMiddleware(http.HandlerFunc(s.handleStreamTask)))

	// Nginx Manager (layanan, config, versi, beban, optimasi, log error)
	nginxRoutes := map[string]http.HandlerFunc{
		"GET /api/software/nginx/status":           s.handleNginxStatus,
		"POST /api/software/nginx/service":         s.handleNginxService,
		"GET /api/software/nginx/settings":         s.handleNginxGetSettings,
		"POST /api/software/nginx/settings":        s.handleNginxSaveSettings,
		"GET /api/software/nginx/config":           s.handleNginxGetConfig,
		"POST /api/software/nginx/config":          s.handleNginxSaveConfig,
		"GET /api/software/nginx/versions":         s.handleNginxVersions,
		"POST /api/software/nginx/versions/switch": s.handleNginxSwitchVersion,
		"GET /api/software/nginx/load":             s.handleNginxLoad,
		"GET /api/software/nginx/optimize":         s.handleNginxGetOptimize,
		"POST /api/software/nginx/optimize":        s.handleNginxSaveOptimize,
		"GET /api/software/nginx/error-log":        s.handleNginxErrorLog,
		"POST /api/software/nginx/error-log/clear": s.handleNginxClearErrorLog,
	}
	for pattern, h := range nginxRoutes {
		s.mux.Handle(pattern, s.AuthMiddleware(h))
	}

	// Deteksi Otomatis Sumber Daya Host (Discovery) & Adopsi Konfigurasi
	s.mux.Handle("GET /api/discovery/config", s.AuthMiddleware(http.HandlerFunc(s.handleGetDiscoveryConfig)))
	s.mux.Handle("POST /api/discovery/config", s.AuthMiddleware(http.HandlerFunc(s.handleSaveDiscoveryConfig)))
	s.mux.Handle("POST /api/discovery/scan", s.AuthMiddleware(http.HandlerFunc(s.handleDiscoveryScan)))
	s.mux.Handle("POST /api/discovery/adopt", s.AuthMiddleware(http.HandlerFunc(s.handleDiscoveryAdopt)))

	// Orkestrasi Lengkap Kubernetes & K3s Host
	s.mux.Handle("GET /api/k8s/status", s.AuthMiddleware(http.HandlerFunc(s.handleK8sStatus)))
	s.mux.Handle("GET /api/k8s/nodes", s.AuthMiddleware(http.HandlerFunc(s.handleK8sNodes)))
	s.mux.Handle("GET /api/k8s/namespaces", s.AuthMiddleware(http.HandlerFunc(s.handleK8sNamespaces)))
	s.mux.Handle("GET /api/k8s/pods", s.AuthMiddleware(http.HandlerFunc(s.handleK8sPods)))
	s.mux.Handle("GET /api/k8s/deployments", s.AuthMiddleware(http.HandlerFunc(s.handleK8sDeployments)))
	s.mux.Handle("GET /api/k8s/services", s.AuthMiddleware(http.HandlerFunc(s.handleK8sServices)))
	s.mux.Handle("POST /api/k8s/deployments/{name}/scale", s.AuthMiddleware(http.HandlerFunc(s.handleK8sScaleDeployment)))
	s.mux.Handle("POST /api/k8s/apply", s.AuthMiddleware(http.HandlerFunc(s.handleK8sApplyManifest)))
	s.mux.Handle("GET /api/k8s/pods/{name}/logs", s.AuthMiddleware(http.HandlerFunc(s.handleK8sPodLogs)))
	s.mux.Handle("DELETE /api/k8s/resources", s.AuthMiddleware(http.HandlerFunc(s.handleK8sDeleteResource)))
	s.mux.Handle("POST /api/k8s/install-k3s", s.AuthMiddleware(http.HandlerFunc(s.handleK8sInstallK3s)))

	// Web Application Firewall (WAF) Terpadu, CVE Threat Intel, Virtual Patch & Attack Map
	s.mux.Handle("GET /api/waf/overview", s.AuthMiddleware(http.HandlerFunc(s.handleGetWAFOverview)))
	s.mux.Handle("POST /api/waf/global", s.AuthMiddleware(http.HandlerFunc(s.handleToggleWAFGlobal)))
	s.mux.Handle("GET /api/waf/enforcement", s.AuthMiddleware(http.HandlerFunc(s.handleGetWAFEnforcement)))
	s.mux.Handle("POST /api/waf/sync", s.AuthMiddleware(http.HandlerFunc(s.handleSyncWAFEnforcement)))
	s.mux.Handle("POST /api/waf/attach-vhosts", s.AuthMiddleware(http.HandlerFunc(s.handleAttachWAFVhosts)))
	s.mux.Handle("GET /api/waf/cve", s.AuthMiddleware(http.HandlerFunc(s.handleGetWAFCVEFeed)))
	s.mux.Handle("GET /api/waf/virtual-patches", s.AuthMiddleware(http.HandlerFunc(s.handleListWAFVirtualPatches)))
	s.mux.Handle("POST /api/waf/virtual-patches/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleToggleWAFVirtualPatch)))
	s.mux.Handle("GET /api/waf/autoban", s.AuthMiddleware(http.HandlerFunc(s.handleGetWAFAutoBan)))
	s.mux.Handle("POST /api/waf/autoban", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateWAFAutoBan)))
	s.mux.Handle("POST /api/waf/test-payload", s.AuthMiddleware(http.HandlerFunc(s.handleTestWAFPayload)))
	s.mux.Handle("GET /api/waf/sites", s.AuthMiddleware(http.HandlerFunc(s.handleListWAFSites)))
	s.mux.Handle("POST /api/waf/sites/{domain}", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateWAFSite)))
	s.mux.Handle("GET /api/waf/rules", s.AuthMiddleware(http.HandlerFunc(s.handleListWAFRules)))
	s.mux.Handle("POST /api/waf/rules", s.AuthMiddleware(http.HandlerFunc(s.handleAddWAFRule)))
	s.mux.Handle("DELETE /api/waf/rules/{id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteWAFRule)))
	s.mux.Handle("GET /api/waf/events", s.AuthMiddleware(http.HandlerFunc(s.handleListWAFEvents)))
	s.mux.Handle("DELETE /api/waf/events", s.AuthMiddleware(http.HandlerFunc(s.handleClearWAFEvents)))
	s.mux.Handle("GET /api/waf/access-logs", s.AuthMiddleware(http.HandlerFunc(s.handleListWAFAccessLogs)))
	s.mux.Handle("GET /api/waf/tiles/{z}/{x}/{y}", s.AuthMiddleware(http.HandlerFunc(s.handleWAFMapTile)))

	// Integrasi Cloudflare API v4 & DNS Pointing
	s.mux.Handle("GET /api/cloudflare/config", s.AuthMiddleware(http.HandlerFunc(s.handleGetCloudflareConfig)))
	s.mux.Handle("POST /api/cloudflare/connect", s.AuthMiddleware(http.HandlerFunc(s.handleConnectCloudflare)))
	s.mux.Handle("POST /api/cloudflare/disconnect", s.AuthMiddleware(http.HandlerFunc(s.handleDisconnectCloudflare)))
	s.mux.Handle("GET /api/cloudflare/zones", s.AuthMiddleware(http.HandlerFunc(s.handleListCloudflareZones)))
	s.mux.Handle("GET /api/cloudflare/zones/{id}/dns", s.AuthMiddleware(http.HandlerFunc(s.handleListCloudflareDNSRecords)))
	s.mux.Handle("POST /api/cloudflare/zones/{id}/dns", s.AuthMiddleware(http.HandlerFunc(s.handleSaveCloudflareDNSRecord)))
	s.mux.Handle("DELETE /api/cloudflare/zones/{id}/dns/{record_id}", s.AuthMiddleware(http.HandlerFunc(s.handleDeleteCloudflareDNSRecord)))
	s.mux.Handle("POST /api/cloudflare/zones/{id}/settings", s.AuthMiddleware(http.HandlerFunc(s.handleUpdateCloudflareZoneSetting)))
	s.mux.Handle("POST /api/cloudflare/zones/{id}/point-here", s.AuthMiddleware(http.HandlerFunc(s.handlePointZoneToServer)))
	s.mux.Handle("POST /api/cloudflare/zones/{id}/purge-cache", s.AuthMiddleware(http.HandlerFunc(s.handlePurgeCloudflareCache)))
	s.mux.Handle("POST /api/cloudflare/zones/{id}/dev-mode", s.AuthMiddleware(http.HandlerFunc(s.handleToggleCloudflareDevMode)))

	// Penyajian aset frontend dinamis (Vite HMR proxy -> Local Disk -> Embedded FS dengan Brotli/Gzip)
	viteURL, _ := url.Parse("http://127.0.0.1:5173")
	viteProxy := httputil.NewSingleHostReverseProxy(viteURL)

	localDistDir := "web/dist"
	localDistFS := os.DirFS(localDistDir)

	distSub, _ := fs.Sub(web.DistFS, "dist")

	// Portal webmail standalone (/webmail/api/* dan aset statis terisolasi di bawah /webmail/)
	s.registerWebmailRoutes()
	// Catch-all lintas metode agar rute /webmail/api/* tak dikenal selalu membalas 404 JSON (tidak jatuh ke HTML admin)
	s.mux.HandleFunc("/webmail/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "endpoint webmail tidak ditemukan"})
	})
	s.mux.HandleFunc("GET /webmail", func(w http.ResponseWriter, r *http.Request) {
		target := "/webmail/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
	// Daftarkan tanpa metode agar tidak bentrok dengan catch-all /webmail/api/ pada ServeMux Go 1.22+
	s.mux.HandleFunc("/webmail/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/webmail/api" || strings.HasPrefix(r.URL.Path, "/webmail/api/") {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "endpoint webmail tidak ditemukan"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "metode HTTP tidak diizinkan"})
			return
		}
		w.Header().Set("Content-Security-Policy", webmailCSP)
		if stat, err := os.Stat(localDistDir); s.devMode && err == nil && stat.IsDir() {
			serveStaticWithCompression(w, r, localDistFS)
			return
		}
		if distSub != nil {
			serveStaticWithCompression(w, r, distSub)
			return
		}
		http.Error(w, "portal webmail belum dibangun", http.StatusNotFound)
	})

	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 1. Mode dev saja: cek apakah Vite Dev Server aktif di port 5173 (HMR otomatis saat file disimpan)
		if s.devMode {
			conn, err := net.DialTimeout("tcp", "127.0.0.1:5173", 50*time.Millisecond)
			if err == nil {
				conn.Close()
				viteProxy.ServeHTTP(w, r)
				return
			}
		}

		// Terapkan Content Security Policy ketat pada mode produksi/statis (izinkan ws/wss same-origin untuk PTY terminal)
		setCSP := func() {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https://avatars.githubusercontent.com https://*.githubusercontent.com https://github.com https://services.arcgisonline.com https://*.arcgisonline.com https://*.tile.openstreetmap.org https://tile.openstreetmap.org; font-src 'self' data:; connect-src 'self' ws: wss: https://services.arcgisonline.com; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'")
		}

		// 2. Mode dev saja: jika Vite tidak aktif, sajikan dari disk lokal (refresh membaca build terbaru tanpa restart Go)
		if stat, err := os.Stat(localDistDir); s.devMode && err == nil && stat.IsDir() {
			setCSP()
			serveStaticWithCompression(w, r, localDistFS)
			return
		}

		// 3. Fallback biner produksi (disematkan via embed.FS + dukungan pre-compressed Brotli & Gzip)
		if distSub != nil {
			setCSP()
			serveStaticWithCompression(w, r, distSub)
			return
		}

		http.NotFound(w, r)
	})
}

// startWebmailSessionPurger menjalankan pembersihan berkala sesi webmail dan token SSO kedaluwarsa saat startup dan setiap 15 menit.
func (s *Server) startWebmailSessionPurger(ctx context.Context) {
	if ctx == nil || s.store == nil {
		return
	}
	go func() {
		purge := func() {
			if ctx.Err() != nil {
				return
			}
			if _, err := s.store.PurgeExpiredWebmailSessions(ctx); err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
				log.Printf("webmail session purger: gagal membersihkan sesi kedaluwarsa: %v", err)
			}
		}

		// Bersihkan sisa sesi kedaluwarsa segera setelah panel berjalan
		purge()

		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				purge()
			}
		}
	}()
}

// Start menjalankan listener HTTP (atau HTTPS + redirect bila EnableTLS dipanggil)
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return err
	}
	go s.nginx.RunWatchdog(s.bgCtx, time.Minute)
	go s.sites.RunRenewLoop(s.bgCtx, func(ok bool, target, msg string) {
		_ = s.store.RecordAudit(s.bgCtx, "system", "ssl.renew", target, ok, msg, nil)
	})
	s.startWebmailSessionPurger(s.bgCtx)
	if s.certs == nil {
		return s.server.Serve(ln)
	}
	sl := newSniffListener(ln, s.certs.TLSConfig())
	go func() { _ = s.redirectSrv.Serve(sl.redirect) }()
	return s.server.Serve(sl)
}

// Shutdown menghentikan server secara graceful dengan batas waktu
func (s *Server) Shutdown(ctx context.Context) error {
	s.bgCancel()
	if s.mail != nil {
		s.mail.Close()
	}
	if s.redirectSrv != nil {
		_ = s.redirectSrv.Shutdown(ctx)
	}
	return s.server.Shutdown(ctx)
}

// quietServerLog membuang log "TLS handshake error" yang muncul setiap kali browser menolak
// sertifikat self-signed sebelum admin menerimanya, agar journal tidak dibanjiri pesan tak penting.
func quietServerLog() *log.Logger {
	return log.New(filteredWriter{w: os.Stderr}, "", log.LstdFlags)
}

type filteredWriter struct{ w io.Writer }

func (f filteredWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("TLS handshake error")) {
		return len(p), nil
	}
	return f.w.Write(p)
}
