package mailserver

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Batas jumlah baris log yang disimpan dalam memori per tugas instalasi
	maxInstallLogLines = 2000
	// Batas buffer channel subscriber SSE per klien agar installer tidak pernah terblokir
	installEventBufSize = 128
	// Batas waktu maksimum seluruh proses instalasi stack mail server
	defaultInstallTimeout = 15 * time.Minute

	// Penanda blok konfigurasi terkelola FikPanel pada berkas Postfix main.cf dan master.cf
	postfixMainBeginMarker   = "# BEGIN FIKPANEL MAIL"
	postfixMainEndMarker     = "# END FIKPANEL MAIL"
	postfixMasterBeginMarker = "# BEGIN FIKPANEL SUBMISSION"
	postfixMasterEndMarker   = "# END FIKPANEL SUBMISSION"
)

// StreamingCommandRunner memperluas CommandRunner agar keluaran perintah dapat disiarkan per baris secara realtime.
type StreamingCommandRunner interface {
	RunStream(ctx context.Context, env []string, onLine func(line string), name string, args ...string) error
}

// lineEmitter mengubah stream byte stdout/stderr menjadi baris teks yang aman dipakai paralel dari banyak goroutine.
type lineEmitter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	onLine func(string)
}

// Write menampung byte masuk dan memancarkan setiap baris lengkap yang diakhiri newline.
func (e *lineEmitter) Write(p []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	n, err := e.buf.Write(p)
	for {
		data := e.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(string(data[:idx]), "\r")
		e.buf.Next(idx + 1)
		if e.onLine != nil && line != "" {
			e.onLine(line)
		}
	}
	return n, err
}

// Flush memancarkan sisa teks yang tidak diakhiri newline saat perintah selesai.
func (e *lineEmitter) Flush() {
	e.mu.Lock()
	defer e.mu.Unlock()

	line := strings.TrimRight(e.buf.String(), "\r\n")
	e.buf.Reset()
	if e.onLine != nil && line != "" {
		e.onLine(line)
	}
}

// RunStream mengeksekusi perintah sistem dengan variabel lingkungan tambahan dan menyiarkan stdout/stderr baris demi baris.
func (ExecCommandRunner) RunStream(ctx context.Context, env []string, onLine func(line string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	emitter := &lineEmitter{onLine: onLine}
	cmd.Stdout = emitter
	cmd.Stderr = emitter

	err := cmd.Run()
	emitter.Flush()
	return err
}

// InstallEvent merepresentasikan satu pesan SSE yang dipancarkan selama proses instalasi stack mail server.
type InstallEvent struct {
	Type   string `json:"type"`   // "log" | "done"
	TaskID string `json:"task_id"`
	Seq    int    `json:"seq,omitempty"`
	Line   string `json:"line,omitempty"`
	Status string `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

// InstallTask menyimpan status, riwayat log, dan daftar subscriber SSE untuk satu tugas instalasi.
type InstallTask struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"` // "running" | "success" | "failed"
	Logs       []string `json:"logs"`
	TotalLogs  int      `json:"total_logs"`
	NextOffset int      `json:"next_offset"`
	StartedAt  int64    `json:"started_at"`
	FinishedAt int64    `json:"finished_at,omitempty"`
	Error      string   `json:"error,omitempty"`

	baseOffset int
	subs       map[chan InstallEvent]struct{}
}

// installRegistry mengelola siklus hidup tugas instalasi asinkron secara thread-safe.
type installRegistry struct {
	mu           sync.Mutex
	tasks        map[string]*InstallTask
	activeTaskID string
	latestTaskID string
}

// newInstallRegistry membuat registry tugas instalasi baru.
func newInstallRegistry() *installRegistry {
	return &installRegistry{
		tasks: make(map[string]*InstallTask),
	}
}

// newInstallTaskID membangkitkan ID tugas instalasi acak berbasis crypto/rand.
func newInstallTaskID() (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("gagal membangkitkan ID tugas instalasi: %w", err)
	}
	return "mailinst-" + hex.EncodeToString(raw[:]), nil
}

// createTask mendaftarkan tugas baru sekaligus menolak eksekusi bila instalasi lain masih berjalan.
func (r *installRegistry) createTask() (*InstallTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.activeTaskID != "" {
		if active, ok := r.tasks[r.activeTaskID]; ok && active.Status == "running" {
			return nil, errors.New("instalasi stack mail server sedang berjalan, tunggu hingga selesai")
		}
	}

	id, err := newInstallTaskID()
	if err != nil {
		return nil, err
	}
	task := &InstallTask{
		ID:        id,
		Status:    "running",
		Logs:      make([]string, 0, 32),
		StartedAt: time.Now().UTC().Unix(),
		subs:      make(map[chan InstallEvent]struct{}),
	}
	r.tasks[id] = task
	r.activeTaskID = id
	r.latestTaskID = id
	return task, nil
}

// appendLog menambahkan satu baris log ke riwayat tugas dan mengirimkannya ke seluruh subscriber SSE aktif.
func (r *installRegistry) appendLog(taskID, line string) {
	clean := strings.TrimRight(line, "\r\n")
	if clean == "" {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	task, ok := r.tasks[taskID]
	if !ok {
		return
	}
	if len(task.Logs) >= maxInstallLogLines {
		copy(task.Logs, task.Logs[1:])
		task.Logs[len(task.Logs)-1] = clean
		task.baseOffset++
	} else {
		task.Logs = append(task.Logs, clean)
	}
	task.TotalLogs++
	seq := task.TotalLogs

	evt := InstallEvent{
		Type:   "log",
		TaskID: taskID,
		Seq:    seq,
		Line:   clean,
	}
	for ch := range task.subs {
		select {
		case ch <- evt:
		default:
			// Lewati pengiriman agar subscriber lambat tidak menghambat proses instalasi.
		}
	}
}

// finish menandai tugas sebagai selesai (success/failed), menyiarkan event akhir, lalu menutup seluruh channel subscriber.
func (r *installRegistry) finish(taskID, status, errMsg string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	task, ok := r.tasks[taskID]
	if !ok {
		return
	}
	task.Status = status
	task.Error = errMsg
	task.FinishedAt = time.Now().UTC().Unix()
	if r.activeTaskID == taskID {
		r.activeTaskID = ""
	}

	doneEvt := InstallEvent{
		Type:   "done",
		TaskID: taskID,
		Status: status,
		Error:  errMsg,
	}
	for ch := range task.subs {
		select {
		case ch <- doneEvt:
		default:
		}
		close(ch)
		delete(task.subs, ch)
	}
}

// snapshotFromOffset membangun salinan InstallTask dengan potongan log sejak offset global tertentu tanpa duplikasi.
func snapshotFromOffset(task *InstallTask, offset int) InstallTask {
	if offset < 0 {
		offset = 0
	}
	startIdx := offset - task.baseOffset
	if startIdx < 0 {
		startIdx = 0
	}
	var logs []string
	if startIdx < len(task.Logs) {
		logs = append([]string(nil), task.Logs[startIdx:]...)
	} else {
		logs = []string{}
	}
	return InstallTask{
		ID:         task.ID,
		Status:     task.Status,
		Logs:       logs,
		TotalLogs:  task.TotalLogs,
		NextOffset: task.TotalLogs,
		StartedAt:  task.StartedAt,
		FinishedAt: task.FinishedAt,
		Error:      task.Error,
	}
}

// getTask mengambil snapshot tugas instalasi berdasarkan ID mulai dari offset baris log tertentu.
func (r *installRegistry) getTask(taskID string, offset int) (InstallTask, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	task, ok := r.tasks[taskID]
	if !ok {
		return InstallTask{}, false
	}
	return snapshotFromOffset(task, offset), true
}

// getLatest mengambil snapshot tugas instalasi aktif atau yang terakhir dijalankan.
func (r *installRegistry) getLatest(offset int) (InstallTask, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	id := r.activeTaskID
	if id == "" {
		id = r.latestTaskID
	}
	if id == "" {
		return InstallTask{}, false
	}
	task, ok := r.tasks[id]
	if !ok {
		return InstallTask{}, false
	}
	return snapshotFromOffset(task, offset), true
}

// subscribe mengambil snapshot log saat ini dan mendaftarkan channel SSE baru bila tugas masih berjalan.
func (r *installRegistry) subscribe(taskID string) (InstallTask, <-chan InstallEvent, func(), error) {
	return r.subscribeFrom(taskID, 0)
}

// subscribeFrom mengambil snapshot log mulai dari offset tertentu dan mendaftarkan channel SSE baru bila tugas masih berjalan.
func (r *installRegistry) subscribeFrom(taskID string, offset int) (InstallTask, <-chan InstallEvent, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	task, ok := r.tasks[taskID]
	if !ok {
		return InstallTask{}, nil, nil, errors.New("tugas instalasi mail server tidak ditemukan")
	}

	snapshot := snapshotFromOffset(task, offset)

	if task.Status != "running" {
		closed := make(chan InstallEvent)
		close(closed)
		return snapshot, closed, func() {}, nil
	}

	ch := make(chan InstallEvent, installEventBufSize)
	task.subs[ch] = struct{}{}
	unsub := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, exists := task.subs[ch]; exists {
			delete(task.subs, ch)
			close(ch)
		}
	}
	return snapshot, ch, unsub, nil
}

// emitOutputLines memecah byte output gabungan stdout/stderr menjadi panggilan onLine per baris non-kosong.
func emitOutputLines(out []byte, onLine func(string)) {
	if onLine == nil || len(out) == 0 {
		return
	}
	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimRight(raw, "\r")
		if line != "" {
			onLine(line)
		}
	}
}

// runInstallCmd menjalankan satu perintah instalasi menggunakan streaming runner bila tersedia.
func runInstallCmd(ctx context.Context, runner CommandRunner, env []string, onLine func(string), name string, args ...string) error {
	if runner == nil {
		return errors.New("runner perintah sistem tidak tersedia")
	}
	if sr, ok := runner.(StreamingCommandRunner); ok {
		return sr.RunStream(ctx, env, onLine, name, args...)
	}
	out, err := runner.Run(ctx, name, args...)
	emitOutputLines(out, onLine)
	return err
}

// upsertManagedBlock menyisipkan atau mengganti blok konfigurasi di antara penanda awal dan akhir secara atomik.
func upsertManagedBlock(path, beginMarker, endMarker, block string) error {
	var existing string
	if raw, err := os.ReadFile(path); err == nil {
		existing = string(raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gagal membaca berkas konfigurasi %s: %w", filepath.Base(path), err)
	}

	managed := beginMarker + "\n" + strings.TrimRight(block, "\n") + "\n" + endMarker + "\n"

	startIdx := strings.Index(existing, beginMarker)
	endIdx := -1
	if startIdx >= 0 {
		if rel := strings.Index(existing[startIdx:], endMarker); rel >= 0 {
			endIdx = startIdx + rel + len(endMarker)
			if endIdx < len(existing) && existing[endIdx] == '\n' {
				endIdx++
			}
		}
	}

	var updated string
	switch {
	case startIdx >= 0 && endIdx > startIdx:
		updated = existing[:startIdx] + managed + existing[endIdx:]
	case strings.TrimSpace(existing) == "":
		updated = managed
	default:
		updated = strings.TrimRight(existing, "\n") + "\n\n" + managed
	}

	return WriteFileAtomic(path, []byte(updated), 0644)
}

// isDefaultExecRunner menentukan apakah runner adalah implementasi sistem nyata (bukan mock/fake test).
func isDefaultExecRunner(runner CommandRunner) bool {
	if runner == nil {
		return true
	}
	_, ok := runner.(ExecCommandRunner)
	return ok
}

// StartInstall memulai instalasi asinkron stack Postfix, Dovecot, Rspamd, dan Fail2ban dengan streaming log SSE.
func (m *Manager) StartInstall(ctx context.Context) (string, error) {
	if m.cfg.Store == nil {
		return "", errors.New("store database belum diinisialisasi")
	}

	task, err := m.installer.createTask()
	if err != nil {
		return "", err
	}

	// Pisahkan konteks latar dari pembatalan HTTP agar koneksi SSE yang terputus tidak memotong proses apt-get.
	bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultInstallTimeout)
	go func() {
		defer cancel()
		m.executeInstall(bgCtx, task.ID)
	}()

	return task.ID, nil
}

// SubscribeInstallTask mengembalikan snapshot log terkini serta channel SSE untuk memantau progres instalasi.
func (m *Manager) SubscribeInstallTask(taskID string) (InstallTask, <-chan InstallEvent, func(), error) {
	return m.installer.subscribe(strings.TrimSpace(taskID))
}

// SubscribeInstallTaskFrom mengembalikan snapshot log mulai dari offset tertentu serta channel SSE untuk resume tanpa duplikasi.
func (m *Manager) SubscribeInstallTaskFrom(taskID string, offset int) (InstallTask, <-chan InstallEvent, func(), error) {
	return m.installer.subscribeFrom(strings.TrimSpace(taskID), offset)
}

// GetInstallTask mengembalikan status dan log tambahan tugas instalasi sejak offset tertentu untuk polling tahan putus.
func (m *Manager) GetInstallTask(taskID string, offset int) (InstallTask, bool) {
	return m.installer.getTask(strings.TrimSpace(taskID), offset)
}

// GetLatestInstallTask mengembalikan status tugas instalasi yang sedang berjalan atau terakhir dijalankan.
func (m *Manager) GetLatestInstallTask(offset int) (InstallTask, bool) {
	return m.installer.getLatest(offset)
}

// executeInstall menjalankan tahapan instalasi dan konfigurasi penuh stack mail server secara berurutan.
func (m *Manager) executeInstall(ctx context.Context, taskID string) {
	logLine := func(line string) {
		m.installer.appendLog(taskID, line)
	}

	// Pada host non-Linux dengan runner default, laporkan secara informatif bahwa stack mail hanya berjalan di Linux.
	if runtime.GOOS != "linux" && !m.hasCustomRunner {
		msg := "Instalasi otomatis stack mail server (Postfix/Dovecot/Rspamd) hanya didukung pada server Linux Debian/Ubuntu."
		logLine(msg)
		m.installer.finish(taskID, "failed", msg)
		return
	}

	runner := m.cfg.Runner
	if runner == nil {
		runner = ExecCommandRunner{}
	}

	logLine("Memulai instalasi stack mail server FikPanel (Postfix, Dovecot, Rspamd, Fail2ban)...")

	// 1. Pastikan pengguna dan grup sistem vmail (UID/GID 5000) serta direktori /var/vmail tersedia.
	logLine("[1/7] Menyiapkan akun sistem vmail (UID/GID 5000) dan direktori Maildir...")
	if err := runInstallCmd(ctx, runner, nil, logLine, "getent", "group", "vmail"); err != nil {
		if err := runInstallCmd(ctx, runner, nil, logLine, "groupadd", "-g", "5000", "vmail"); err != nil {
			m.installer.finish(taskID, "failed", fmt.Sprintf("gagal membuat grup sistem vmail: %v", err))
			return
		}
	}
	if err := runInstallCmd(ctx, runner, nil, logLine, "getent", "passwd", "vmail"); err != nil {
		if err := runInstallCmd(ctx, runner, nil, logLine, "useradd", "-u", "5000", "-g", "5000", "-d", m.cfg.Paths.VmailRoot, "-s", "/usr/sbin/nologin", "-M", "vmail"); err != nil {
			m.installer.finish(taskID, "failed", fmt.Sprintf("gagal membuat pengguna sistem vmail: %v", err))
			return
		}
	}
	if err := os.MkdirAll(m.cfg.Paths.VmailRoot, 0750); err != nil {
		m.installer.finish(taskID, "failed", fmt.Sprintf("gagal membuat direktori penyimpanan vmail: %v", err))
		return
	}
	// Gunakan chown rekursif agar mailbox yang sempat dibuat sebelum instalasi stack ikut dimiliki vmail (5000:5000).
	if err := runInstallCmd(ctx, runner, nil, logLine, "chown", "-R", "5000:5000", m.cfg.Paths.VmailRoot); err != nil {
		logLine(fmt.Sprintf("Peringatan: kepemilikan direktori vmail belum dapat diperbarui: %v", err))
	}
	chownVmailRecursive(m.cfg.Paths.VmailRoot)

	// 2. Pasang paket Debian/Ubuntu secara non-interaktif dengan koordinasi aptLock opsional.
	logLine("[2/7] Memperbarui indeks paket dan memasang postfix, libsasl2-modules, ca-certificates, dovecot-imapd, dovecot-lmtpd, rspamd...")
	aptEnv := []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l"}
	installPkgs := func() error {
		// Pulihkan status dpkg bila proses apt sebelumnya sempat terputus sebelum memulai apt-get.
		_ = runInstallCmd(ctx, runner, aptEnv, logLine, "dpkg", "--configure", "-a")
		if err := runInstallCmd(ctx, runner, aptEnv, logLine, "apt-get", "update"); err != nil {
			return fmt.Errorf("apt-get update gagal: %w", err)
		}
		if err := runInstallCmd(
			ctx,
			runner,
			aptEnv,
			logLine,
			"apt-get",
			"install",
			"-y",
			"--no-install-recommends",
			"-o", "Dpkg::Options::=--force-confdef",
			"-o", "Dpkg::Options::=--force-confold",
			"postfix", "libsasl2-modules", "ca-certificates", "dovecot-imapd", "dovecot-lmtpd", "rspamd",
		); err != nil {
			return fmt.Errorf("apt-get install paket mail gagal: %w", err)
		}
		return nil
	}
	var aptErr error
	if m.cfg.AptLock != nil {
		aptErr = m.cfg.AptLock(ctx, installPkgs)
	} else {
		aptErr = installPkgs()
	}
	if aptErr != nil {
		m.installer.finish(taskID, "failed", aptErr.Error())
		return
	}

	// 3. Pastikan master secret Dovecot tersedia dan dapat di-hash dengan {BLF-CRYPT}.
	logLine("[3/7] Menyiapkan rahasia master-user Dovecot terenkripsi untuk loopback...")
	masterSecret, err := m.cfg.Store.GetOrCreateMailMasterSecret(ctx)
	if err != nil {
		m.installer.finish(taskID, "failed", fmt.Sprintf("gagal menyiapkan master secret Dovecot: %v", err))
		return
	}
	if _, err := HashMailboxPassword(masterSecret); err != nil {
		m.installer.finish(taskID, "failed", fmt.Sprintf("gagal melakukan hash master secret Dovecot: %v", err))
		return
	}

	// 4. Tulis konfigurasi Postfix, submission 465/587, Dovecot, Rspamd, AppArmor, dan Fail2ban.
	logLine("[4/7] Menulis konfigurasi Postfix, Dovecot, Rspamd, dan Fail2ban...")
	if err := m.writeStackConfigs(ctx); err != nil {
		m.installer.finish(taskID, "failed", err.Error())
		return
	}
	if runtime.GOOS == "linux" && !m.hasCustomRunner {
		configureDovecotAppArmor(ctx, "/etc/apparmor.d", m.cfg.Paths, runner, logLine)
	}

	// 5. Bangun peta virtual domain, mailbox, alias, DKIM, dan SNI lalu jalankan postmap.
	logLine("[5/7] Menyinkronkan peta Postfix, Dovecot, dan Rspamd...")
	if err := m.SyncMaps(ctx); err != nil {
		m.installer.finish(taskID, "failed", fmt.Sprintf("gagal menyinkronkan peta mail server: %v", err))
		return
	}

	// 6. Buka port firewall 25, 465, 587, 993 secara best-effort bila UFW terpasang.
	logLine("[6/7] Membuka port firewall 25, 465, 587, dan 993 (best-effort)...")
	for _, port := range []string{"25/tcp", "465/tcp", "587/tcp", "993/tcp"} {
		if err := runInstallCmd(ctx, runner, nil, logLine, "ufw", "allow", port); err != nil {
			logLine(fmt.Sprintf("Peringatan: melewati aturan UFW untuk port %s (%v)", port, err))
		}
	}

	// 7. Aktifkan dan mulai ulang seluruh layanan inti stack mail server; kumpulkan log journalctl bila ada yang gagal.
	logLine("[7/7] Mengaktifkan dan memulai ulang layanan postfix, dovecot, dan rspamd...")
	var failedServices []string
	for _, svc := range []string{"postfix", "dovecot", "rspamd"} {
		if err := runInstallCmd(ctx, runner, nil, logLine, "systemctl", "enable", svc); err != nil {
			logLine(fmt.Sprintf("Peringatan: gagal mengaktifkan layanan %s: %v", svc, err))
			failedServices = append(failedServices, svc)
			continue
		}
		if err := runInstallCmd(ctx, runner, nil, logLine, "systemctl", "restart", svc); err != nil {
			logLine(fmt.Sprintf("Galat: layanan %s gagal dimulai ulang: %v", svc, err))
			_ = runInstallCmd(ctx, runner, nil, logLine, "journalctl", "-u", svc, "-n", "15", "--no-pager")
			failedServices = append(failedServices, svc)
		}
	}
	if err := runInstallCmd(ctx, runner, nil, logLine, "systemctl", "reload", "fail2ban"); err != nil {
		logLine(fmt.Sprintf("Peringatan: reload Fail2ban dilewati (%v)", err))
	}
	if len(failedServices) > 0 {
		m.installer.finish(taskID, "failed", fmt.Sprintf("sebagian layanan gagal aktif (%s); periksa detail log journalctl di atas", strings.Join(failedServices, ", ")))
		return
	}

	// Uji cepat pembacaan userdb Dovecot bila sudah ada mailbox terdaftar agar masalah izin/AppArmor langsung terdeteksi.
	if mbs, merr := m.cfg.Store.ListMailMailboxes(ctx, 0); merr == nil {
		for _, mb := range mbs {
			if mb.Active {
				if err := runInstallCmd(ctx, runner, nil, logLine, "doveadm", "user", mb.Email); err != nil {
					logLine(fmt.Sprintf("Peringatan: uji lookup Dovecot untuk %s gagal (%v)", mb.Email, err))
				}
				break
			}
		}
	}

	logLine("Instalasi dan konfigurasi stack mail server selesai dengan sukses.")
	m.installer.finish(taskID, "success", "")
}

// resolveMailHostname menentukan hostname Postfix yang valid dari domain aktif atau hostname sistem.
func (m *Manager) resolveMailHostname(ctx context.Context) string {
	domains, err := m.cfg.Store.ListMailDomains(ctx)
	if err == nil {
		for _, d := range domains {
			if d.MailHostname != "" {
				if norm, normErr := NormalizeDomain(d.MailHostname); normErr == nil {
					return norm
				}
			}
			if norm, normErr := NormalizeDomain("mail." + d.Domain); normErr == nil {
				return norm
			}
		}
	}
	if host, err := os.Hostname(); err == nil {
		if norm, normErr := NormalizeDomain(strings.TrimSpace(host)); normErr == nil {
			return norm
		}
	}
	return "mail.localdomain.local"
}

// configureDovecotAppArmor menambahkan aturan lokal AppArmor untuk profil Dovecot pada Ubuntu/Debian agar
// proses auth, imap, dan lmtp diizinkan membaca /etc/fikpanel/mail/** serta mengelola Maildir di /var/vmail/**.
func configureDovecotAppArmor(ctx context.Context, apparmorDir string, paths OSPaths, runner CommandRunner, logLine func(string)) {
	localDir := filepath.Join(apparmorDir, "local")
	if fi, err := os.Stat(localDir); err != nil || !fi.IsDir() {
		return
	}

	mailCfg := strings.TrimRight(filepath.ToSlash(sanitizeConfigPathForTemplate(paths.MailConfigDir)), "/")
	vmailRoot := strings.TrimRight(filepath.ToSlash(sanitizeConfigPathForTemplate(paths.VmailRoot)), "/")
	if mailCfg == "" || vmailRoot == "" {
		return
	}

	authRules := fmt.Sprintf("%s/ r,\n%s/** r,", mailCfg, mailCfg)
	maildirRules := fmt.Sprintf("%s/ r,\n%s/** rwk,", vmailRoot, vmailRoot)
	masterRules := authRules + "\n" + maildirRules

	profiles := []struct {
		name  string
		rules string
	}{
		{name: "usr.lib.dovecot.auth", rules: authRules},
		{name: "usr.sbin.dovecot", rules: masterRules},
		{name: "usr.lib.dovecot.imap", rules: maildirRules},
		{name: "usr.lib.dovecot.lmtp", rules: maildirRules},
	}

	reloaded := false
	for _, prof := range profiles {
		profilePath := filepath.Join(apparmorDir, prof.name)
		if !isReadableFile(profilePath) {
			continue
		}
		localPath := filepath.Join(localDir, prof.name)
		if err := upsertManagedBlock(localPath, postfixMainBeginMarker, postfixMainEndMarker, prof.rules); err != nil {
			if logLine != nil {
				logLine(fmt.Sprintf("Peringatan: gagal menulis override AppArmor %s: %v", prof.name, err))
			}
			continue
		}
		if runner != nil {
			if err := runInstallCmd(ctx, runner, nil, logLine, "apparmor_parser", "-r", profilePath); err != nil {
				if logLine != nil {
					logLine(fmt.Sprintf("Peringatan: reload profil AppArmor %s dilewati (%v)", prof.name, err))
				}
			} else {
				reloaded = true
			}
		}
	}
	if reloaded && logLine != nil {
		logLine("Profil AppArmor Dovecot diperbarui untuk mengizinkan akses peta mail dan Maildir.")
	}
}

// EnsureDefaultMailTLS membangkitkan sertifikat self-signed fallback (ECDSA P-256, 10 tahun) bila belum tersedia
// agar Dovecot (993) dan Postfix submission (587) selalu dapat memulai TLS meski Let's Encrypt atau ssl-cert belum ada.
func EnsureDefaultMailTLS(paths OSPaths) error {
	certPath := filepath.Join(paths.MailConfigDir, "mail-default.pem")
	keyPath := filepath.Join(paths.MailConfigDir, "mail-default.key")
	if err := ensureMailConfigDirTraversable(paths.MailConfigDir); err != nil {
		return err
	}

	if isReadableFile(certPath) && isReadableFile(keyPath) {
		chownToAnyGroup(keyPath, "dovecot")
		return nil
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("gagal membangkitkan kunci TLS fallback mail server: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return fmt.Errorf("gagal membangkitkan nomor seri sertifikat TLS fallback: %w", err)
	}

	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "localhost",
			Organization: []string{"FikPanel Mail Server"},
		},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return fmt.Errorf("gagal membuat sertifikat TLS fallback mail server: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return fmt.Errorf("gagal mengenkode kunci privat TLS fallback mail server: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := WriteFileAtomic(certPath, certPEM, 0644); err != nil {
		return fmt.Errorf("gagal menulis sertifikat TLS fallback mail server: %w", err)
	}
	if err := WriteFileAtomic(keyPath, keyPEM, 0640); err != nil {
		return fmt.Errorf("gagal menulis kunci privat TLS fallback mail server: %w", err)
	}
	chownToAnyGroup(keyPath, "dovecot")
	return nil
}

// disableDovecotSystemPAM mengomentari "!include auth-system.conf.ext" di 10-auth.conf bila ada agar akun virtual
// tidak terkena jeda gagal PAM 3–4 detik dan noise log pam_unix pada setiap login IMAP.
func disableDovecotSystemPAM(dovecotConfDir string) {
	authConfPath := filepath.Join(dovecotConfDir, "10-auth.conf")
	raw, err := os.ReadFile(authConfPath)
	if err != nil {
		return
	}
	lines := strings.Split(string(raw), "\n")
	changed := false
	for i, line := range lines {
		if strings.TrimSpace(line) == "!include auth-system.conf.ext" {
			lines[i] = "#!include auth-system.conf.ext # dinonaktifkan oleh FikPanel (memakai virtual passwd-file)"
			changed = true
		}
	}
	if !changed {
		return
	}
	_ = WriteFileAtomic(authConfPath, []byte(strings.Join(lines, "\n")), 0644)
}

// writeStackConfigs menulis seluruh berkas konfigurasi Postfix, Dovecot, Rspamd, dan Fail2ban secara atomik.
func (m *Manager) writeStackConfigs(ctx context.Context) error {
	if err := EnsureDefaultMailTLS(m.cfg.Paths); err != nil {
		return err
	}

	domains, err := m.cfg.Store.ListMailDomains(ctx)
	if err != nil {
		return fmt.Errorf("gagal membaca daftar domain email: %w", err)
	}
	relay, relayPass, err := m.cfg.Store.GetMailRelayConfigWithSecret(ctx)
	if err != nil {
		return fmt.Errorf("gagal membaca konfigurasi SMTP relay: %w", err)
	}
	if relay != nil && relay.Host != "" {
		relay.Password = relayPass
	}

	hostname := m.resolveMailHostname(ctx)
	postfixDropIn, err := RenderPostfixDropIn(hostname, m.cfg.Paths, relay)
	if err != nil {
		return fmt.Errorf("gagal menyusun konfigurasi Postfix: %w", err)
	}

	if err := WriteFileAtomic(filepath.Join(m.cfg.Paths.PostfixDir, "fikpanel-mail.cf"), []byte(postfixDropIn), 0644); err != nil {
		return fmt.Errorf("gagal menulis drop-in Postfix: %w", err)
	}
	if err := upsertManagedBlock(filepath.Join(m.cfg.Paths.PostfixDir, "main.cf"), postfixMainBeginMarker, postfixMainEndMarker, postfixDropIn); err != nil {
		return fmt.Errorf("gagal memperbarui main.cf Postfix: %w", err)
	}
	if err := upsertManagedBlock(filepath.Join(m.cfg.Paths.PostfixDir, "master.cf"), postfixMasterBeginMarker, postfixMasterEndMarker, RenderPostfixMasterSubmission()); err != nil {
		return fmt.Errorf("gagal memperbarui master.cf Postfix: %w", err)
	}

	sniPairs := DiscoverSNICerts(m.cfg.Paths, domains)
	dovecotConf := RenderDovecotConfig(m.cfg.Paths, sniPairs)
	if err := WriteFileAtomic(filepath.Join(m.cfg.Paths.DovecotConfDir, "99-fikpanel.conf"), []byte(dovecotConf), 0644); err != nil {
		return fmt.Errorf("gagal menulis konfigurasi Dovecot: %w", err)
	}
	disableDovecotSystemPAM(m.cfg.Paths.DovecotConfDir)

	if err := os.MkdirAll(m.cfg.Paths.RspamdDKIMDir, 0750); err != nil {
		return fmt.Errorf("gagal membuat direktori kunci DKIM Rspamd: %w", err)
	}
	chownToAnyGroup(m.cfg.Paths.RspamdDKIMDir, "_rspamd", "rspamd")
	if entries, rerr := os.ReadDir(m.cfg.Paths.RspamdDKIMDir); rerr == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".key") {
				chownToAnyGroup(filepath.Join(m.cfg.Paths.RspamdDKIMDir, e.Name()), "_rspamd", "rspamd")
			}
		}
	}
	if err := WriteFileAtomic(filepath.Join(m.cfg.Paths.RspamdLocalDir, "dkim_signing.conf"), []byte(RenderRspamdDKIMConfig(m.cfg.Paths)), 0644); err != nil {
		return fmt.Errorf("gagal menulis dkim_signing.conf Rspamd: %w", err)
	}
	dmarcConf, ratelimitConf := RenderRspamdDMARCAndRatelimit()
	if err := WriteFileAtomic(filepath.Join(m.cfg.Paths.RspamdLocalDir, "dmarc.conf"), []byte(dmarcConf), 0644); err != nil {
		return fmt.Errorf("gagal menulis dmarc.conf Rspamd: %w", err)
	}
	if err := WriteFileAtomic(filepath.Join(m.cfg.Paths.RspamdLocalDir, "ratelimit.conf"), []byte(ratelimitConf), 0644); err != nil {
		return fmt.Errorf("gagal menulis ratelimit.conf Rspamd: %w", err)
	}
	if err := WriteFileAtomic(filepath.Join(m.cfg.Paths.Fail2banDir, "fikpanel-mail.conf"), []byte(RenderFail2banMailJail()), 0644); err != nil {
		return fmt.Errorf("gagal menulis konfigurasi jail Fail2ban: %w", err)
	}
	return nil
}

// detectBinaryExists memeriksa keberadaan biner layanan stack mail pada PATH atau lokasi standar Debian/Ubuntu.
func detectBinaryExists(service string) bool {
	candidates := map[string][]string{
		"postfix": {"postfix", "/usr/sbin/postfix", "/usr/lib/postfix/sbin/master"},
		"dovecot": {"dovecot", "/usr/sbin/dovecot"},
		"rspamd":  {"rspamd", "/usr/bin/rspamd", "/usr/sbin/rspamd", "/usr/bin/rspamc"},
	}[service]

	for _, c := range candidates {
		if filepath.IsAbs(c) {
			if isReadableFile(c) {
				return true
			}
			continue
		}
		if _, err := exec.LookPath(c); err == nil {
			return true
		}
	}
	return false
}

// detectServiceStatus memeriksa status instalasi dan keaktifan satu layanan systemd secara aman di seluruh OS.
func (m *Manager) detectServiceStatus(ctx context.Context, name string) StackServiceStatus {
	st := StackServiceStatus{Name: name}

	if runtime.GOOS != "linux" && !m.hasCustomRunner {
		return st
	}

	runner := m.cfg.Runner
	if runner == nil {
		runner = ExecCommandRunner{}
	}

	if !m.hasCustomRunner {
		st.Installed = detectBinaryExists(name)
	}

	out, err := runner.Run(ctx, "systemctl", "is-active", name)
	state := strings.TrimSpace(strings.ToLower(string(out)))
	switch state {
	case "active":
		st.Installed = true
		st.Active = true
	case "inactive", "failed", "activating", "deactivating", "reloading":
		st.Installed = true
		st.Active = false
	default:
		if err == nil && state != "" {
			st.Installed = true
		}
	}

	return st
}

// resolveServerIP menentukan alamat IP publik server dari override konfigurasi, setting database, penyedia IP publik, atau antarmuka lokal.
func (m *Manager) resolveServerIP(ctx context.Context) string {
	if candidate := strings.TrimSpace(m.cfg.ServerIP); net.ParseIP(candidate) != nil {
		return candidate
	}
	if m.cfg.Store != nil {
		if candidate, err := m.cfg.Store.GetSetting(ctx, "server_ip"); err == nil {
			trimmed := strings.TrimSpace(candidate)
			if net.ParseIP(trimmed) != nil {
				return trimmed
			}
		}
	}
	if m.cfg.PublicIPFunc != nil {
		if candidate := strings.TrimSpace(m.cfg.PublicIPFunc(ctx)); net.ParseIP(candidate) != nil {
			return candidate
		}
	}

	ifaces, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	var privateIPv4, publicIPv6 string
	for _, addr := range ifaces {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			continue
		}
		if ip4 := ip.To4(); ip4 != nil {
			if !ip4.IsPrivate() && !(ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127) {
				return ip4.String()
			}
			if privateIPv4 == "" {
				privateIPv4 = ip4.String()
			}
			continue
		}
		if publicIPv6 == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			publicIPv6 = ip.String()
		}
	}
	if publicIPv6 != "" {
		return publicIPv6
	}
	return privateIPv4
}

// DetectStackStatus mendeteksi kesiapan stack Postfix/Dovecot/Rspamd, konfigurasi relay ter-masking, serta daftar situs yang belum memiliki email.
func (m *Manager) DetectStackStatus(ctx context.Context, checkPort25 bool) StackStatus {
	services := make([]StackServiceStatus, 0, 3)
	allInstalled := true
	allActive := true
	for _, svc := range []string{"postfix", "dovecot", "rspamd"} {
		st := m.detectServiceStatus(ctx, svc)
		if !st.Installed {
			allInstalled = false
		}
		if !st.Active {
			allActive = false
		}
		services = append(services, st)
	}

	hostname, _ := os.Hostname()
	status := StackStatus{
		Installed:            allInstalled,
		Ready:                allInstalled && allActive,
		Services:             services,
		ServerIP:             m.resolveServerIP(ctx),
		Hostname:             strings.ToLower(strings.TrimSpace(hostname)),
		RelayUseTLS:          true,
		AvailableSiteDomains: []string{},
	}

	if checkPort25 {
		probe := m.cfg.Port25Probe
		if probe == nil {
			probe = DefaultPort25Probe
		}
		open, _ := probe(ctx)
		status.Port25Open = &open
	}

	if m.cfg.Store != nil {
		if relay, err := m.cfg.Store.GetMailRelayConfig(ctx); err == nil && relay != nil {
			status.RelayConfigured = relay.Host != ""
			status.RelayHost = relay.Host
			status.RelayPort = relay.Port
			status.RelayUsername = relay.Username
			status.RelayHasPassword = relay.HasPassword
			if relay.Host != "" {
				status.RelayUseTLS = relay.UseTLS
			}
		}

		configured := make(map[string]struct{})
		if mailDomains, err := m.cfg.Store.ListMailDomains(ctx); err == nil {
			for _, d := range mailDomains {
				configured[strings.ToLower(strings.TrimSpace(d.Domain))] = struct{}{}
			}
		}

		if sites, err := m.cfg.Store.ListSites(ctx); err == nil {
			seen := make(map[string]struct{})
			for _, s := range sites {
				norm, err := NormalizeDomain(s.Domain)
				if err != nil {
					continue
				}
				if _, exists := configured[norm]; exists {
					continue
				}
				if _, dup := seen[norm]; dup {
					continue
				}
				seen[norm] = struct{}{}
				status.AvailableSiteDomains = append(status.AvailableSiteDomains, norm)
			}
			sort.Strings(status.AvailableSiteDomains)
		}
	}

	return status
}
