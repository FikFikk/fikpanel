package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrMailDomainNotFound dikembalikan bila domain email tidak ditemukan
	ErrMailDomainNotFound = errors.New("domain email tidak ditemukan")
	// ErrMailDomainExists dikembalikan bila domain email sudah terdaftar
	ErrMailDomainExists = errors.New("domain email sudah terdaftar")
	// ErrMailMailboxNotFound dikembalikan bila mailbox tidak ditemukan
	ErrMailMailboxNotFound = errors.New("mailbox tidak ditemukan")
	// ErrMailMailboxExists dikembalikan bila alamat mailbox sudah terdaftar
	ErrMailMailboxExists = errors.New("mailbox sudah terdaftar")
	// ErrMailAliasNotFound dikembalikan bila alias email tidak ditemukan
	ErrMailAliasNotFound = errors.New("alias email tidak ditemukan")
	// ErrMailAliasExists dikembalikan bila pasangan sumber dan tujuan alias sudah ada
	ErrMailAliasExists = errors.New("alias email sudah terdaftar")
	// ErrWebmailSessionNotFound dikembalikan bila sesi webmail tidak ditemukan atau kedaluwarsa
	ErrWebmailSessionNotFound = errors.New("sesi webmail tidak valid atau telah kedaluwarsa")
	// ErrWebmailSSOTokenInvalid dikembalikan bila token SSO webmail tidak ditemukan, sudah dipakai, atau kedaluwarsa
	ErrWebmailSSOTokenInvalid = errors.New("token SSO webmail tidak valid atau telah kedaluwarsa")
)

const (
	// Kunci tabel settings untuk konfigurasi SMTP relay dan master secret Dovecot
	SettingMailRelayHost     = "mailserver_relay_host"
	SettingMailRelayPort     = "mailserver_relay_port"
	SettingMailRelayUsername = "mailserver_relay_username"
	SettingMailRelayPassword = "mailserver_relay_password"
	SettingMailRelayTLS      = "mailserver_relay_tls"
	SettingMailMasterSecret  = "mailserver_master_secret"
)

// MailDomain merepresentasikan konfigurasi domain email terkelola beserta kebijakan deliverability
type MailDomain struct {
	ID              int64  `json:"id"`
	Domain          string `json:"domain"`
	MailHostname    string `json:"mail_hostname"`
	WebmailHostname string `json:"webmail_hostname"`
	WebmailEnabled  bool   `json:"webmail_enabled"`
	Active          bool   `json:"active"`
	DKIMSelector    string `json:"dkim_selector"`
	DKIMPublicTXT   string `json:"dkim_public_txt"`
	DKIMKeyPath     string `json:"dkim_key_path"`
	SPFPolicy       string `json:"spf_policy"`
	SPFIncludes     string `json:"spf_includes"`
	DMARCPolicy     string `json:"dmarc_policy"`
	DMARCPct        int    `json:"dmarc_pct"`
	DMARCADKIM      string `json:"dmarc_adkim"`
	DMARCASPF       string `json:"dmarc_aspf"`
	DMARCRUA        string `json:"dmarc_rua"`
	DMARCRUF        string `json:"dmarc_ruf"`
	CatchAllTarget  string `json:"catch_all_target"`
	TLSEnabled      bool   `json:"tls_enabled"`
	MailboxCount    int    `json:"mailbox_count"`
	AliasCount      int    `json:"alias_count"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

// MailMailbox merepresentasikan satu kotak surat virtual di server mail lokal
type MailMailbox struct {
	ID                   int64  `json:"id"`
	DomainID             int64  `json:"domain_id"`
	LocalPart            string `json:"local_part"`
	Email                string `json:"email"`
	DisplayName          string `json:"display_name"`
	PasswordHash         string `json:"-"` // hash Dovecot tidak pernah diserialisasi ke JSON
	QuotaMB              int    `json:"quota_mb"`
	SignatureHTML        string `json:"signature_html"`
	ExternalImagesPolicy string `json:"external_images_policy"`
	Active               bool   `json:"active"`
	CreatedAt            int64  `json:"created_at"`
	UpdatedAt            int64  `json:"updated_at"`
}

// MailAlias merepresentasikan pemetaan alias atau forwarder email
type MailAlias struct {
	ID               int64  `json:"id"`
	DomainID         int64  `json:"domain_id"`
	SourceEmail      string `json:"source_email"`
	DestinationEmail string `json:"destination_email"`
	Active           bool   `json:"active"`
	CreatedAt        int64  `json:"created_at"`
}

// DMARCReport merepresentasikan ringkasan laporan agregat DMARC (RUA) yang telah diimpor
type DMARCReport struct {
	ID          int64  `json:"id"`
	DomainID    int64  `json:"domain_id"`
	ReportID    string `json:"report_id"`
	OrgName     string `json:"org_name"`
	BeginTS     int64  `json:"begin_ts"`
	EndTS       int64  `json:"end_ts"`
	PolicyP     string `json:"policy_p"`
	TotalCount  int    `json:"total_count"`
	PassCount   int    `json:"pass_count"`
	FailCount   int    `json:"fail_count"`
	RecordsJSON string `json:"records_json"`
	ImportedAt  int64  `json:"imported_at"`
}

// WebmailSession merepresentasikan sesi login portal webmail standalone
type WebmailSession struct {
	TokenHash    string `json:"-"`
	MailboxID    int64  `json:"mailbox_id"`
	Email        string `json:"email"`
	IMAPUsername string `json:"imap_username"`
	SecretEnc    string `json:"-"` // kredensial terenkripsi tidak pernah diserialisasi
	IsSSO        bool   `json:"is_sso"`
	ExpiresAt    int64  `json:"expires_at"`
	CreatedAt    int64  `json:"created_at"`
	LastUsedAt   int64  `json:"last_used_at"`
}

// WebmailSSOToken merepresentasikan token sekali pakai untuk lompat ke webmail dari panel admin
type WebmailSSOToken struct {
	TokenHash       string `json:"-"`
	MailboxID       int64  `json:"mailbox_id"`
	CreatedByUserID int64  `json:"created_by_user_id"`
	ExpiresAt       int64  `json:"expires_at"`
	CreatedAt       int64  `json:"created_at"`
}

// MailRelayConfig merepresentasikan konfigurasi smarthost SMTP relay keluar
type MailRelayConfig struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"-"` // plaintext tidak pernah diserialisasi ke JSON
	HasPassword   bool   `json:"has_password"`
	ClearPassword bool   `json:"clear_password,omitempty"`
	UseTLS        bool   `json:"use_tls"`
}

const mailDomainSelectCols = `d.id, d.domain, d.mail_hostname, d.webmail_hostname, d.webmail_enabled, d.active,
	d.dkim_selector, d.dkim_public_txt, d.dkim_key_path, d.spf_policy, d.spf_includes,
	d.dmarc_policy, d.dmarc_pct, d.dmarc_adkim, d.dmarc_aspf, d.dmarc_rua, d.dmarc_ruf,
	d.catch_all_target, d.tls_enabled,
	(SELECT COUNT(1) FROM mail_mailboxes m WHERE m.domain_id = d.id),
	(SELECT COUNT(1) FROM mail_aliases a WHERE a.domain_id = d.id),
	d.created_at, d.updated_at`

const mailMailboxCols = `id, domain_id, local_part, email, display_name, password_hash, quota_mb,
	signature_html, external_images_policy, active, created_at, updated_at`

const mailAliasCols = `id, domain_id, source_email, destination_email, active, created_at`

const dmarcReportCols = `id, domain_id, report_id, org_name, begin_ts, end_ts, policy_p,
	total_count, pass_count, fail_count, records_json, imported_at`

// scanMailDomain memetakan satu baris query mail_domains beserta jumlah mailbox dan alias
func scanMailDomain(row rowScanner) (*MailDomain, error) {
	var d MailDomain
	var webmailEnabled, active, tlsEnabled int
	err := row.Scan(
		&d.ID, &d.Domain, &d.MailHostname, &d.WebmailHostname, &webmailEnabled, &active,
		&d.DKIMSelector, &d.DKIMPublicTXT, &d.DKIMKeyPath, &d.SPFPolicy, &d.SPFIncludes,
		&d.DMARCPolicy, &d.DMARCPct, &d.DMARCADKIM, &d.DMARCASPF, &d.DMARCRUA, &d.DMARCRUF,
		&d.CatchAllTarget, &tlsEnabled, &d.MailboxCount, &d.AliasCount, &d.CreatedAt, &d.UpdatedAt,
	)
	d.WebmailEnabled = webmailEnabled == 1
	d.Active = active == 1
	d.TLSEnabled = tlsEnabled == 1
	return &d, err
}

// scanMailMailbox memetakan satu baris query mail_mailboxes ke struct MailMailbox
func scanMailMailbox(row rowScanner) (*MailMailbox, error) {
	var m MailMailbox
	var active int
	err := row.Scan(
		&m.ID, &m.DomainID, &m.LocalPart, &m.Email, &m.DisplayName, &m.PasswordHash, &m.QuotaMB,
		&m.SignatureHTML, &m.ExternalImagesPolicy, &active, &m.CreatedAt, &m.UpdatedAt,
	)
	m.Active = active == 1
	return &m, err
}

// hashWebmailToken menghasilkan hash SHA-256 hex dari token mentah agar tidak disimpan polos di SQLite
func hashWebmailToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// normalizeEmail merapikan format alamat email atau domain menjadi huruf kecil tanpa spasi tepi
func normalizeEmail(val string) string {
	return strings.ToLower(strings.TrimSpace(val))
}

// isUniqueConstraintErr mendeteksi error duplikasi kunci unik dari driver SQLite
func isUniqueConstraintErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE")
}

// ListMailDomains mengembalikan seluruh domain email beserta jumlah mailbox dan alias masing-masing
func (s *Store) ListMailDomains(ctx context.Context) ([]MailDomain, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+mailDomainSelectCols+" FROM mail_domains d ORDER BY d.domain ASC")
	if err != nil {
		return nil, fmt.Errorf("gagal membaca daftar domain email: %w", err)
	}
	defer rows.Close()

	out := []MailDomain{}
	for rows.Next() {
		d, err := scanMailDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("gagal memetakan domain email: %w", err)
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// GetMailDomain membaca satu domain email berdasarkan ID beserta jumlah mailbox dan alias
func (s *Store) GetMailDomain(ctx context.Context, id int64) (*MailDomain, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+mailDomainSelectCols+" FROM mail_domains d WHERE d.id = ?", id)
	d, err := scanMailDomain(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailDomainNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca domain email: %w", err)
	}
	return d, nil
}

// GetMailDomainByName membaca satu domain email berdasarkan nama domain (case-insensitive)
func (s *Store) GetMailDomainByName(ctx context.Context, domain string) (*MailDomain, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+mailDomainSelectCols+" FROM mail_domains d WHERE d.domain = ?", normalizeEmail(domain))
	d, err := scanMailDomain(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailDomainNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca domain email: %w", err)
	}
	return d, nil
}

// CreateMailDomain menyimpan domain email baru dengan nilai default deliverability bila dikosongkan
func (s *Store) CreateMailDomain(ctx context.Context, d *MailDomain) (int64, error) {
	if d == nil {
		return 0, errors.New("data domain email wajib diisi")
	}
	d.Domain = normalizeEmail(d.Domain)
	d.MailHostname = normalizeEmail(d.MailHostname)
	d.WebmailHostname = normalizeEmail(d.WebmailHostname)
	d.CatchAllTarget = normalizeEmail(d.CatchAllTarget)
	if d.SPFPolicy == "" {
		d.SPFPolicy = "~all"
	}
	if d.DMARCPolicy == "" {
		d.DMARCPolicy = "none"
	}
	if d.DMARCPct <= 0 {
		d.DMARCPct = 100
	}
	if d.DMARCADKIM == "" {
		d.DMARCADKIM = "r"
	}
	if d.DMARCASPF == "" {
		d.DMARCASPF = "r"
	}

	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `INSERT INTO mail_domains
		(domain, mail_hostname, webmail_hostname, webmail_enabled, active,
		 dkim_selector, dkim_public_txt, dkim_key_path, spf_policy, spf_includes,
		 dmarc_policy, dmarc_pct, dmarc_adkim, dmarc_aspf, dmarc_rua, dmarc_ruf,
		 catch_all_target, tls_enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.Domain, d.MailHostname, d.WebmailHostname, boolInt(d.WebmailEnabled), boolInt(d.Active),
		d.DKIMSelector, d.DKIMPublicTXT, d.DKIMKeyPath, d.SPFPolicy, d.SPFIncludes,
		d.DMARCPolicy, d.DMARCPct, d.DMARCADKIM, d.DMARCASPF, d.DMARCRUA, d.DMARCRUF,
		d.CatchAllTarget, boolInt(d.TLSEnabled), now, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return 0, ErrMailDomainExists
		}
		return 0, fmt.Errorf("gagal menyimpan domain email: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("gagal membaca ID domain email: %w", err)
	}
	d.ID = id
	d.CreatedAt = now
	d.UpdatedAt = now
	return id, nil
}

// UpdateMailDomainPolicy memperbarui hostname, status aktif/webmail, kebijakan SPF/DMARC, dan catch-all domain
func (s *Store) UpdateMailDomainPolicy(ctx context.Context, d *MailDomain) error {
	if d == nil {
		return errors.New("data domain email wajib diisi")
	}
	d.MailHostname = normalizeEmail(d.MailHostname)
	d.WebmailHostname = normalizeEmail(d.WebmailHostname)
	d.CatchAllTarget = normalizeEmail(d.CatchAllTarget)

	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `UPDATE mail_domains SET
		mail_hostname = ?, webmail_hostname = ?, webmail_enabled = ?, active = ?,
		spf_policy = ?, spf_includes = ?,
		dmarc_policy = ?, dmarc_pct = ?, dmarc_adkim = ?, dmarc_aspf = ?, dmarc_rua = ?, dmarc_ruf = ?,
		catch_all_target = ?, updated_at = ?
		WHERE id = ?`,
		d.MailHostname, d.WebmailHostname, boolInt(d.WebmailEnabled), boolInt(d.Active),
		d.SPFPolicy, d.SPFIncludes,
		d.DMARCPolicy, d.DMARCPct, d.DMARCADKIM, d.DMARCASPF, d.DMARCRUA, d.DMARCRUF,
		d.CatchAllTarget, now, d.ID,
	)
	if err != nil {
		return fmt.Errorf("gagal memperbarui kebijakan domain email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil pembaruan domain email: %w", err)
	}
	if n == 0 {
		return ErrMailDomainNotFound
	}
	d.UpdatedAt = now
	return nil
}

// UpdateMailDomainDKIM memperbarui metadata selector, public TXT, dan path kunci DKIM untuk sebuah domain
func (s *Store) UpdateMailDomainDKIM(ctx context.Context, id int64, selector, publicTXT, keyPath string) error {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`UPDATE mail_domains SET dkim_selector = ?, dkim_public_txt = ?, dkim_key_path = ?, updated_at = ? WHERE id = ?`,
		selector, publicTXT, keyPath, now, id,
	)
	if err != nil {
		return fmt.Errorf("gagal memperbarui DKIM domain email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil pembaruan DKIM: %w", err)
	}
	if n == 0 {
		return ErrMailDomainNotFound
	}
	return nil
}

// UpdateMailDomainTLS memperbarui status pengaktifan TLS untuk sebuah domain email
func (s *Store) UpdateMailDomainTLS(ctx context.Context, id int64, enabled bool) error {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`UPDATE mail_domains SET tls_enabled = ?, updated_at = ? WHERE id = ?`,
		boolInt(enabled), now, id,
	)
	if err != nil {
		return fmt.Errorf("gagal memperbarui status TLS domain email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil pembaruan TLS domain email: %w", err)
	}
	if n == 0 {
		return ErrMailDomainNotFound
	}
	return nil
}

// DeleteMailDomain menghapus domain email beserta seluruh mailbox, alias, laporan DMARC, dan sesi terkait
func (s *Store) DeleteMailDomain(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM mail_domains WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("gagal menghapus domain email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil penghapusan domain email: %w", err)
	}
	if n == 0 {
		return ErrMailDomainNotFound
	}
	return nil
}

// ListMailMailboxes mengembalikan seluruh mailbox pada satu domain, atau lintas semua domain bila domainID == 0
func (s *Store) ListMailMailboxes(ctx context.Context, domainID int64) ([]MailMailbox, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if domainID > 0 {
		rows, err = s.db.QueryContext(ctx,
			"SELECT "+mailMailboxCols+" FROM mail_mailboxes WHERE domain_id = ? ORDER BY email ASC", domainID)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT "+mailMailboxCols+" FROM mail_mailboxes ORDER BY email ASC")
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca daftar mailbox: %w", err)
	}
	defer rows.Close()

	out := []MailMailbox{}
	for rows.Next() {
		m, err := scanMailMailbox(rows)
		if err != nil {
			return nil, fmt.Errorf("gagal memetakan mailbox: %w", err)
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// GetMailMailbox membaca satu mailbox berdasarkan ID
func (s *Store) GetMailMailbox(ctx context.Context, id int64) (*MailMailbox, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+mailMailboxCols+" FROM mail_mailboxes WHERE id = ?", id)
	m, err := scanMailMailbox(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailMailboxNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca mailbox: %w", err)
	}
	return m, nil
}

// GetMailMailboxByEmail membaca satu mailbox berdasarkan alamat email (case-insensitive)
func (s *Store) GetMailMailboxByEmail(ctx context.Context, email string) (*MailMailbox, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+mailMailboxCols+" FROM mail_mailboxes WHERE email = ?", normalizeEmail(email))
	m, err := scanMailMailbox(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMailMailboxNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca mailbox: %w", err)
	}
	return m, nil
}

// CreateMailMailbox menyimpan mailbox baru beserta hash password Dovecot
func (s *Store) CreateMailMailbox(ctx context.Context, m *MailMailbox) (int64, error) {
	if m == nil {
		return 0, errors.New("data mailbox wajib diisi")
	}
	m.LocalPart = normalizeEmail(m.LocalPart)
	m.Email = normalizeEmail(m.Email)
	if m.ExternalImagesPolicy == "" {
		m.ExternalImagesPolicy = "ask"
	}

	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `INSERT INTO mail_mailboxes
		(domain_id, local_part, email, display_name, password_hash, quota_mb,
		 signature_html, external_images_policy, active, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.DomainID, m.LocalPart, m.Email, m.DisplayName, m.PasswordHash, m.QuotaMB,
		m.SignatureHTML, m.ExternalImagesPolicy, boolInt(m.Active), now, now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return 0, ErrMailMailboxExists
		}
		return 0, fmt.Errorf("gagal menyimpan mailbox: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("gagal membaca ID mailbox: %w", err)
	}
	m.ID = id
	m.CreatedAt = now
	m.UpdatedAt = now
	return id, nil
}

// UpdateMailMailbox memperbarui nama tampilan, kuota, status aktif, dan password opsional mailbox;
// sesi webmail dan token SSO aktif langsung dicabut bila password berubah atau mailbox dinonaktifkan
func (s *Store) UpdateMailMailbox(ctx context.Context, id int64, displayName string, quotaMB int, active bool, newPasswordHash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gagal memulai transaksi pembaruan mailbox: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	var res sql.Result
	if newPasswordHash != "" {
		res, err = tx.ExecContext(ctx,
			`UPDATE mail_mailboxes SET display_name = ?, quota_mb = ?, active = ?, password_hash = ?, updated_at = ? WHERE id = ?`,
			displayName, quotaMB, boolInt(active), newPasswordHash, now, id,
		)
	} else {
		res, err = tx.ExecContext(ctx,
			`UPDATE mail_mailboxes SET display_name = ?, quota_mb = ?, active = ?, updated_at = ? WHERE id = ?`,
			displayName, quotaMB, boolInt(active), now, id,
		)
	}
	if err != nil {
		return fmt.Errorf("gagal memperbarui mailbox: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil pembaruan mailbox: %w", err)
	}
	if n == 0 {
		return ErrMailMailboxNotFound
	}

	if !active || newPasswordHash != "" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM webmail_sessions WHERE mailbox_id = ?", id); err != nil {
			return fmt.Errorf("gagal mencabut sesi webmail mailbox: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM webmail_sso_tokens WHERE mailbox_id = ?", id); err != nil {
			return fmt.Errorf("gagal mencabut token SSO mailbox: %w", err)
		}
	}
	return tx.Commit()
}

// UpdateMailMailboxProfile memperbarui profil webmail pengguna; bila password berubah, seluruh sesi webmail
// dan token SSO lama dicabut secara atomik sehingga pemanggil perlu menerbitkan ulang sesi pemakai saat ini
func (s *Store) UpdateMailMailboxProfile(ctx context.Context, id int64, displayName, signatureHTML, externalImagesPolicy, newPasswordHash string) error {
	if externalImagesPolicy == "" {
		externalImagesPolicy = "ask"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gagal memulai transaksi pembaruan profil mailbox: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	var res sql.Result
	if newPasswordHash != "" {
		res, err = tx.ExecContext(ctx,
			`UPDATE mail_mailboxes SET display_name = ?, signature_html = ?, external_images_policy = ?, password_hash = ?, updated_at = ? WHERE id = ?`,
			displayName, signatureHTML, externalImagesPolicy, newPasswordHash, now, id,
		)
	} else {
		res, err = tx.ExecContext(ctx,
			`UPDATE mail_mailboxes SET display_name = ?, signature_html = ?, external_images_policy = ?, updated_at = ? WHERE id = ?`,
			displayName, signatureHTML, externalImagesPolicy, now, id,
		)
	}
	if err != nil {
		return fmt.Errorf("gagal memperbarui profil mailbox: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil pembaruan profil mailbox: %w", err)
	}
	if n == 0 {
		return ErrMailMailboxNotFound
	}

	if newPasswordHash != "" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM webmail_sessions WHERE mailbox_id = ?", id); err != nil {
			return fmt.Errorf("gagal mencabut sesi webmail mailbox: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM webmail_sso_tokens WHERE mailbox_id = ?", id); err != nil {
			return fmt.Errorf("gagal mencabut token SSO mailbox: %w", err)
		}
	}
	return tx.Commit()
}

// DeleteMailMailbox menghapus mailbox beserta seluruh sesi webmail dan token SSO terkait
func (s *Store) DeleteMailMailbox(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM mail_mailboxes WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("gagal menghapus mailbox: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil penghapusan mailbox: %w", err)
	}
	if n == 0 {
		return ErrMailMailboxNotFound
	}
	return nil
}

// ListMailAliases mengembalikan seluruh alias email untuk satu domain, atau lintas semua domain bila domainID == 0
func (s *Store) ListMailAliases(ctx context.Context, domainID int64) ([]MailAlias, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if domainID > 0 {
		rows, err = s.db.QueryContext(ctx,
			"SELECT "+mailAliasCols+" FROM mail_aliases WHERE domain_id = ? ORDER BY source_email ASC, destination_email ASC", domainID)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT "+mailAliasCols+" FROM mail_aliases ORDER BY source_email ASC, destination_email ASC")
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membaca daftar alias email: %w", err)
	}
	defer rows.Close()

	out := []MailAlias{}
	for rows.Next() {
		var a MailAlias
		var active int
		if err := rows.Scan(&a.ID, &a.DomainID, &a.SourceEmail, &a.DestinationEmail, &active, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("gagal memetakan alias email: %w", err)
		}
		a.Active = active == 1
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateMailAlias menambahkan pemetaan alias baru dan menolak duplikasi pasangan sumber-tujuan
func (s *Store) CreateMailAlias(ctx context.Context, a *MailAlias) (int64, error) {
	if a == nil {
		return 0, errors.New("data alias email wajib diisi")
	}
	a.SourceEmail = normalizeEmail(a.SourceEmail)
	a.DestinationEmail = normalizeEmail(a.DestinationEmail)
	now := time.Now().Unix()

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO mail_aliases (domain_id, source_email, destination_email, active, created_at) VALUES (?, ?, ?, ?, ?)`,
		a.DomainID, a.SourceEmail, a.DestinationEmail, boolInt(a.Active), now,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return 0, ErrMailAliasExists
		}
		return 0, fmt.Errorf("gagal menyimpan alias email: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("gagal membaca ID alias email: %w", err)
	}
	a.ID = id
	a.CreatedAt = now
	return id, nil
}

// DeleteMailAlias menghapus satu alias email berdasarkan ID
func (s *Store) DeleteMailAlias(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM mail_aliases WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("gagal menghapus alias email: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("gagal memeriksa hasil penghapusan alias email: %w", err)
	}
	if n == 0 {
		return ErrMailAliasNotFound
	}
	return nil
}

// UpsertDMARCReport menyisipkan laporan agregat DMARC baru dan mengabaikan duplikat tanpa error
func (s *Store) UpsertDMARCReport(ctx context.Context, r *DMARCReport) (bool, error) {
	if r == nil {
		return false, errors.New("data laporan DMARC wajib diisi")
	}
	if r.RecordsJSON == "" {
		r.RecordsJSON = "[]"
	}
	now := time.Now().Unix()
	if r.ImportedAt == 0 {
		r.ImportedAt = now
	}

	res, err := s.db.ExecContext(ctx, `INSERT INTO mail_dmarc_reports
		(domain_id, report_id, org_name, begin_ts, end_ts, policy_p, total_count, pass_count, fail_count, records_json, imported_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(domain_id, org_name, report_id) DO NOTHING`,
		r.DomainID, r.ReportID, r.OrgName, r.BeginTS, r.EndTS, r.PolicyP,
		r.TotalCount, r.PassCount, r.FailCount, r.RecordsJSON, r.ImportedAt,
	)
	if err != nil {
		return false, fmt.Errorf("gagal menyimpan laporan DMARC: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("gagal memeriksa hasil penyimpanan laporan DMARC: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return false, fmt.Errorf("gagal membaca ID laporan DMARC: %w", err)
	}
	r.ID = id
	return true, nil
}

// ListDMARCReports mengembalikan laporan agregat DMARC terurut dari end_ts terbaru
func (s *Store) ListDMARCReports(ctx context.Context, domainID, sinceTS int64, limit int) ([]DMARCReport, error) {
	var conditions []string
	var args []any
	if domainID > 0 {
		conditions = append(conditions, "domain_id = ?")
		args = append(args, domainID)
	}
	if sinceTS > 0 {
		conditions = append(conditions, "end_ts >= ?")
		args = append(args, sinceTS)
	}

	q := "SELECT " + dmarcReportCols + " FROM mail_dmarc_reports"
	if len(conditions) > 0 {
		q += " WHERE " + strings.Join(conditions, " AND ")
	}
	q += " ORDER BY end_ts DESC, id DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca laporan DMARC: %w", err)
	}
	defer rows.Close()

	out := []DMARCReport{}
	for rows.Next() {
		var r DMARCReport
		if err := rows.Scan(
			&r.ID, &r.DomainID, &r.ReportID, &r.OrgName, &r.BeginTS, &r.EndTS,
			&r.PolicyP, &r.TotalCount, &r.PassCount, &r.FailCount, &r.RecordsJSON, &r.ImportedAt,
		); err != nil {
			return nil, fmt.Errorf("gagal memetakan laporan DMARC: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateWebmailSession menyimpan sesi webmail baru dengan token ter-hash SHA-256 dan rahasia terenkripsi AES-256-GCM
func (s *Store) CreateWebmailSession(ctx context.Context, rawToken string, sess *WebmailSession, plainSecret string) error {
	if strings.TrimSpace(rawToken) == "" {
		return errors.New("token sesi webmail wajib diisi")
	}
	if sess == nil {
		return errors.New("data sesi webmail wajib diisi")
	}
	if plainSecret == "" {
		return errors.New("kredensial sesi webmail wajib diisi")
	}

	enc, err := s.EncryptSecret(plainSecret)
	if err != nil {
		return fmt.Errorf("gagal mengenkripsi kredensial sesi webmail: %w", err)
	}
	tokenHash := hashWebmailToken(rawToken)
	now := time.Now().Unix()
	if sess.CreatedAt == 0 {
		sess.CreatedAt = now
	}
	if sess.LastUsedAt == 0 {
		sess.LastUsedAt = now
	}

	_, err = s.db.ExecContext(ctx, `INSERT INTO webmail_sessions
		(token_hash, mailbox_id, email, imap_username, secret_enc, is_sso, expires_at, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tokenHash, sess.MailboxID, normalizeEmail(sess.Email), sess.IMAPUsername, enc,
		boolInt(sess.IsSSO), sess.ExpiresAt, sess.CreatedAt, sess.LastUsedAt,
	)
	if err != nil {
		return fmt.Errorf("gagal menyimpan sesi webmail: %w", err)
	}
	sess.TokenHash = tokenHash
	sess.Email = normalizeEmail(sess.Email)
	sess.SecretEnc = enc
	return nil
}

// GetWebmailSession memvalidasi token sesi webmail aktif, mendekripsi rahasia secara fail-closed, dan memperbarui last_used_at
func (s *Store) GetWebmailSession(ctx context.Context, rawToken string) (*WebmailSession, string, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, "", ErrWebmailSessionNotFound
	}
	tokenHash := hashWebmailToken(rawToken)
	now := time.Now().Unix()

	var sess WebmailSession
	var isSSO int
	err := s.db.QueryRowContext(ctx, `SELECT token_hash, mailbox_id, email, imap_username, secret_enc, is_sso, expires_at, created_at, last_used_at
		FROM webmail_sessions
		WHERE token_hash = ? AND expires_at > ?`,
		tokenHash, now,
	).Scan(&sess.TokenHash, &sess.MailboxID, &sess.Email, &sess.IMAPUsername, &sess.SecretEnc,
		&isSSO, &sess.ExpiresAt, &sess.CreatedAt, &sess.LastUsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrWebmailSessionNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("gagal membaca sesi webmail: %w", err)
	}
	sess.IsSSO = isSSO == 1

	// Fail-closed: tolak nilai yang tidak berada pada format ciphertext AES-256-GCM
	if !IsSecretEncrypted(sess.SecretEnc) {
		return nil, "", errors.New("rahasia sesi webmail tidak terenkripsi")
	}
	plain, err := s.DecryptSecret(sess.SecretEnc)
	if err != nil {
		return nil, "", fmt.Errorf("gagal mendekripsi rahasia sesi webmail: %w", err)
	}

	if _, err := s.db.ExecContext(ctx, "UPDATE webmail_sessions SET last_used_at = ? WHERE token_hash = ?", now, tokenHash); err != nil {
		return nil, "", fmt.Errorf("gagal memperbarui waktu akses sesi webmail: %w", err)
	}
	sess.LastUsedAt = now
	return &sess, plain, nil
}

// DeleteWebmailSession menghapus satu sesi webmail berdasarkan token mentah
func (s *Store) DeleteWebmailSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM webmail_sessions WHERE token_hash = ?", hashWebmailToken(rawToken))
	if err != nil {
		return fmt.Errorf("gagal menghapus sesi webmail: %w", err)
	}
	return nil
}

// DeleteWebmailSessionsByMailbox mencabut seluruh sesi webmail aktif milik satu mailbox
func (s *Store) DeleteWebmailSessionsByMailbox(ctx context.Context, mailboxID int64) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM webmail_sessions WHERE mailbox_id = ?", mailboxID); err != nil {
		return fmt.Errorf("gagal mencabut sesi webmail mailbox: %w", err)
	}
	return nil
}

// PurgeExpiredWebmailSessions membersihkan sesi webmail dan token SSO yang telah kedaluwarsa
func (s *Store) PurgeExpiredWebmailSessions(ctx context.Context) (int64, error) {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, "DELETE FROM webmail_sessions WHERE expires_at <= ?", now)
	if err != nil {
		return 0, fmt.Errorf("gagal membersihkan sesi webmail kedaluwarsa: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("gagal membaca jumlah sesi webmail terhapus: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM webmail_sso_tokens WHERE expires_at <= ?", now); err != nil {
		return n, fmt.Errorf("gagal membersihkan token SSO webmail kedaluwarsa: %w", err)
	}
	return n, nil
}

// CreateWebmailSSOToken menyimpan token SSO sekali pakai dalam bentuk hash SHA-256
func (s *Store) CreateWebmailSSOToken(ctx context.Context, rawToken string, mailboxID, createdByUserID int64, ttl time.Duration) error {
	if strings.TrimSpace(rawToken) == "" {
		return errors.New("token SSO webmail wajib diisi")
	}
	if mailboxID <= 0 {
		return errors.New("ID mailbox SSO tidak valid")
	}
	now := time.Now().Unix()
	expiresAt := now + int64(ttl.Seconds())

	_, err := s.db.ExecContext(ctx, `INSERT INTO webmail_sso_tokens
		(token_hash, mailbox_id, created_by_user_id, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		hashWebmailToken(rawToken), mailboxID, createdByUserID, expiresAt, now,
	)
	if err != nil {
		return fmt.Errorf("gagal menyimpan token SSO webmail: %w", err)
	}
	return nil
}

// ConsumeWebmailSSOToken memvalidasi dan menghapus token SSO secara atomik agar hanya dapat dipakai sekali
func (s *Store) ConsumeWebmailSSOToken(ctx context.Context, rawToken string) (int64, error) {
	if strings.TrimSpace(rawToken) == "" {
		return 0, ErrWebmailSSOTokenInvalid
	}
	tokenHash := hashWebmailToken(rawToken)
	now := time.Now().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("gagal memulai transaksi konsumsi token SSO: %w", err)
	}
	defer tx.Rollback()

	var mailboxID, expiresAt int64
	err = tx.QueryRowContext(ctx,
		"SELECT mailbox_id, expires_at FROM webmail_sso_tokens WHERE token_hash = ?",
		tokenHash,
	).Scan(&mailboxID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrWebmailSSOTokenInvalid
	}
	if err != nil {
		return 0, fmt.Errorf("gagal membaca token SSO webmail: %w", err)
	}

	res, err := tx.ExecContext(ctx, "DELETE FROM webmail_sso_tokens WHERE token_hash = ?", tokenHash)
	if err != nil {
		return 0, fmt.Errorf("gagal menghapus token SSO webmail: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return 0, ErrWebmailSSOTokenInvalid
	}

	// Token kedaluwarsa tetap terhapus saat dicoba agar tabel tidak menumpuk
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("gagal menyelesaikan konsumsi token SSO: %w", err)
	}
	if expiresAt <= now {
		return 0, ErrWebmailSSOTokenInvalid
	}
	return mailboxID, nil
}

// GetMailRelayConfig memuat konfigurasi SMTP relay tanpa menyertakan password mentah
func (s *Store) GetMailRelayConfig(ctx context.Context) (*MailRelayConfig, error) {
	cfg, _, err := s.GetMailRelayConfigWithSecret(ctx)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// getEncryptedSettingStrict membaca nilai rahasia dari tabel settings secara fail-closed;
// nilai non-kosong tanpa prefiks enc:v1: atau ciphertext rusak langsung ditolak
func (s *Store) getEncryptedSettingStrict(ctx context.Context, key string) (string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("gagal membaca setting rahasia %s: %w", key, err)
	}
	if !IsSecretEncrypted(raw) {
		return "", fmt.Errorf("nilai setting %s tidak terenkripsi", key)
	}
	plain, err := s.DecryptSecret(raw)
	if err != nil {
		return "", fmt.Errorf("gagal mendekripsi setting rahasia %s: %w", key, err)
	}
	return plain, nil
}

// GetMailRelayConfigWithSecret memuat konfigurasi SMTP relay beserta password terdekripsi secara terpisah
func (s *Store) GetMailRelayConfigWithSecret(ctx context.Context) (*MailRelayConfig, string, error) {
	host, err := s.GetSetting(ctx, SettingMailRelayHost)
	if err != nil {
		return nil, "", err
	}
	portStr, err := s.GetSetting(ctx, SettingMailRelayPort)
	if err != nil {
		return nil, "", err
	}
	username, err := s.GetSetting(ctx, SettingMailRelayUsername)
	if err != nil {
		return nil, "", err
	}
	password, err := s.getEncryptedSettingStrict(ctx, SettingMailRelayPassword)
	if err != nil {
		return nil, "", err
	}
	tlsStr, err := s.GetSetting(ctx, SettingMailRelayTLS)
	if err != nil {
		return nil, "", err
	}

	port := 0
	if portStr != "" {
		if parsed, parseErr := strconv.Atoi(portStr); parseErr == nil {
			port = parsed
		}
	}

	cfg := &MailRelayConfig{
		Host:        host,
		Port:        port,
		Username:    username,
		HasPassword: password != "",
		UseTLS:      tlsStr == "1" || strings.EqualFold(tlsStr, "true"),
	}
	return cfg, password, nil
}

// SaveMailRelayConfig menyimpan konfigurasi SMTP relay secara atomik; password kosong mempertahankan rahasia lama
// kecuali ClearPassword bernilai true atau host relay dikosongkan
func (s *Store) SaveMailRelayConfig(ctx context.Context, cfg *MailRelayConfig, plainPassword string) error {
	if cfg == nil {
		return errors.New("konfigurasi SMTP relay wajib diisi")
	}
	host := strings.TrimSpace(cfg.Host)
	portStr := ""
	if cfg.Port > 0 {
		portStr = strconv.Itoa(cfg.Port)
	}
	tlsStr := "0"
	if cfg.UseTLS {
		tlsStr = "1"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gagal memulai transaksi konfigurasi relay: %w", err)
	}
	defer tx.Rollback()

	upsert := func(key, val string) error {
		_, e := tx.ExecContext(ctx,
			"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
			key, val,
		)
		return e
	}

	if err := upsert(SettingMailRelayHost, host); err != nil {
		return fmt.Errorf("gagal menyimpan host relay: %w", err)
	}
	if err := upsert(SettingMailRelayPort, portStr); err != nil {
		return fmt.Errorf("gagal menyimpan port relay: %w", err)
	}
	if err := upsert(SettingMailRelayUsername, strings.TrimSpace(cfg.Username)); err != nil {
		return fmt.Errorf("gagal menyimpan username relay: %w", err)
	}
	if err := upsert(SettingMailRelayTLS, tlsStr); err != nil {
		return fmt.Errorf("gagal menyimpan opsi TLS relay: %w", err)
	}

	if host == "" || cfg.ClearPassword {
		if err := upsert(SettingMailRelayPassword, ""); err != nil {
			return fmt.Errorf("gagal menghapus password relay: %w", err)
		}
	} else if plainPassword != "" {
		enc, err := s.EncryptSecret(plainPassword)
		if err != nil {
			return fmt.Errorf("gagal mengenkripsi password relay: %w", err)
		}
		if err := upsert(SettingMailRelayPassword, enc); err != nil {
			return fmt.Errorf("gagal menyimpan password relay: %w", err)
		}
	}
	return tx.Commit()
}

// GetOrCreateMailMasterSecret mengembalikan master secret 32-byte hex terenkripsi untuk autentikasi master user Dovecot
func (s *Store) GetOrCreateMailMasterSecret(ctx context.Context) (string, error) {
	existing, err := s.getEncryptedSettingStrict(ctx, SettingMailMasterSecret)
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("gagal membangkitkan master secret mail: %w", err)
	}
	generated := hex.EncodeToString(buf)
	enc, err := s.EncryptSecret(generated)
	if err != nil {
		return "", fmt.Errorf("gagal mengenkripsi master secret mail: %w", err)
	}

	// Hanya isi bila baris belum ada atau masih kosong agar aman terhadap panggilan bersamaan
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value WHERE settings.value = ''`,
		SettingMailMasterSecret, enc,
	)
	if err != nil {
		return "", fmt.Errorf("gagal menyimpan master secret mail: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 1 {
		return generated, nil
	}
	return s.getEncryptedSettingStrict(ctx, SettingMailMasterSecret)
}
