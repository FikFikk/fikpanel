// Package mail menyediakan gateway webmail IMAP/SMTP FikPanel: pool koneksi, parsing MIME streaming,
// sanitasi HTML berlapis, proxy gambar bertanda tangan, pengiriman SMTP, dan notifikasi realtime IDLE.
package mail

import (
	"crypto/sha256"
	"fmt"
)

// ImageMode menentukan perlakuan terhadap gambar jarak jauh saat merender pesan HTML
type ImageMode int

const (
	ImagesBlock ImageMode = iota // blokir gambar jarak jauh
	ImagesProxy                  // muat gambar jarak jauh melalui proxy bertanda tangan
)

// Security adalah mode enkripsi transport ke server IMAP/SMTP
type Security string

const (
	SecurityTLS      Security = "tls"      // TLS implisit (IMAPS 993 / SMTPS 465)
	SecurityStartTLS Security = "starttls" // upgrade STARTTLS (IMAP 143 / Submission 587)
	SecurityNone     Security = "none"     // tanpa enkripsi, hanya diizinkan ke loopback
)

// Endpoint adalah alamat satu layanan IMAP atau SMTP
type Endpoint struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security Security `json:"security"`
}

// Account adalah parameter koneksi lengkap satu akun (password plaintext hanya di memori)
type Account struct {
	ID          int64
	Email       string
	DisplayName string
	Username    string
	Password    string `json:"-"`
	IMAP        Endpoint
	SMTP        Endpoint
}

// String menyamarkan password agar tidak bocor ke log atau output debug
func (a Account) String() string {
	return fmt.Sprintf("Account{ID:%d Email:%q Username:%q Password:[REDACTED] IMAP:%s:%d(%s) SMTP:%s:%d(%s)}",
		a.ID, a.Email, a.Username, a.IMAP.Host, a.IMAP.Port, a.IMAP.Security, a.SMTP.Host, a.SMTP.Port, a.SMTP.Security)
}

// poolKey unik per akun + kredensial; perubahan password/host otomatis berhenti memakai koneksi lama
func (a Account) poolKey() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s:%d:%s", a.Username, a.Password, a.IMAP.Host, a.IMAP.Port, a.IMAP.Security)))
	return fmt.Sprintf("%s%x", accountPrefix(a.ID), sum[:8])
}

// accountPrefix dipakai untuk membuang seluruh cache/koneksi milik satu akun
func accountPrefix(id int64) string { return fmt.Sprintf("%d:", id) }

// FolderRole adalah fungsi khusus folder (RFC 6154 SPECIAL-USE atau tebakan nama)
type FolderRole string

const (
	RoleInbox   FolderRole = "inbox"
	RoleSent    FolderRole = "sent"
	RoleDrafts  FolderRole = "drafts"
	RoleTrash   FolderRole = "trash"
	RoleJunk    FolderRole = "junk"
	RoleArchive FolderRole = "archive"
	RoleNone    FolderRole = ""
)

// Folder merepresentasikan metadata satu mailbox IMAP beserta ringkasan jumlah pesan
type Folder struct {
	Name     string     `json:"name"`
	Delim    string     `json:"delim"`
	Role     FolderRole `json:"role"`
	Total    uint32     `json:"total"`
	Unseen   uint32     `json:"unseen"`
	NoSelect bool       `json:"no_select"`
}

// Address merepresentasikan satu alamat email beserta nama tampilannya
type Address struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Envelope adalah ringkasan satu pesan untuk daftar
type Envelope struct {
	UID           uint32    `json:"uid"`
	Subject       string    `json:"subject"`
	From          []Address `json:"from"`
	To            []Address `json:"to"`
	Date          int64     `json:"date"`
	Size          int64     `json:"size"`
	Seen          bool      `json:"seen"`
	Flagged       bool      `json:"flagged"`
	Answered      bool      `json:"answered"`
	Draft         bool      `json:"draft"`
	HasAttachment bool      `json:"has_attachment"`
}

// Attachment adalah metadata lampiran; PartID adalah indeks leaf MIME yang stabil
type Attachment struct {
	PartID      string `json:"part_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline"`
}

// Message adalah isi lengkap satu pesan; HTML sudah tersanitasi
type Message struct {
	Envelope
	Cc            []Address    `json:"cc"`
	Bcc           []Address    `json:"bcc"`
	ReplyTo       []Address    `json:"reply_to"`
	MessageID     string       `json:"message_id"`
	InReplyTo     string       `json:"in_reply_to"`
	References    []string     `json:"references"`
	Text          string       `json:"text"`
	TextTruncated bool         `json:"text_truncated"`
	HTML          string       `json:"html"`
	RemoteBlocked int          `json:"remote_blocked"`
	Attachments   []Attachment `json:"attachments"`
}

// ListQuery adalah parameter daftar pesan berbasis kursor UID
type ListQuery struct {
	Folder      string
	Search      string
	Deep        bool // true = cari juga di isi pesan (TEXT), lebih lambat
	UnreadOnly  bool
	StarredOnly bool
	Before      uint32 // kursor: ambil UID < Before; 0 = halaman pertama
	Limit       int
}

// ListPage adalah satu halaman hasil daftar pesan beserta metadata paginasi
type ListPage struct {
	Items       []Envelope `json:"items"`
	Total       int        `json:"total"`
	NextCursor  uint32     `json:"next_cursor"`
	UIDValidity uint32     `json:"uid_validity"`
}

// GetOptions mengatur opsi pengambilan detail satu pesan
type GetOptions struct {
	Folder   string
	UID      uint32
	MarkSeen bool
	Images   ImageMode
}

// OutgoingAttachment adalah satu berkas lampiran yang akan dikirim melalui SMTP
type OutgoingAttachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Outgoing adalah email keluar sebelum disusun menjadi MIME
type Outgoing struct {
	From        Address
	To          []Address
	Cc          []Address
	Bcc         []Address
	Subject     string
	Text        string
	InReplyTo   string
	References  []string
	Attachments []OutgoingAttachment
}

// MessageRef menunjuk satu pesan di folder tertentu
type MessageRef struct {
	Folder string
	UID    uint32
}

// SendRequest membungkus payload pengiriman email serta aksi lanjutan pasca-kirim
type SendRequest struct {
	Out      Outgoing
	Reply    *MessageRef // pesan asal yang akan ditandai \Answered
	Forward  *MessageRef // pesan asal yang lampirannya ikut diteruskan
	DraftUID uint32      // draf yang dihapus setelah terkirim
	SaveSent bool
}

// SendResult berisi Message-ID hasil pengiriman dan peringatan non-fatal jika ada
type SendResult struct {
	MessageID string   `json:"message_id"`
	Warnings  []string `json:"warnings"`
}

// Event adalah notifikasi realtime untuk klien SSE
type Event struct {
	Type   string `json:"type"` // ready | mailbox | error | fatal
	Folder string `json:"folder"`
}
