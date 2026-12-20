package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

func testCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func folderByName(t *testing.T, fs []Folder, name string) Folder {
	t.Helper()
	for _, f := range fs {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("folder %s tidak ditemukan di %+v", name, fs)
	return Folder{}
}

func TestFoldersRolesAndCounts(t *testing.T) {
	env := newTestEnv(t)
	env.seed(t, "INBOX", "Satu", "<p>1</p>")
	env.seed(t, "INBOX", "Dua", "<p>2</p>")
	fs, err := env.svc.Folders(testCtx(t), env.acct)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]FolderRole{"INBOX": RoleInbox, "Sent": RoleSent, "Drafts": RoleDrafts, "Trash": RoleTrash, "Archive": RoleArchive}
	for name, role := range want {
		if f := folderByName(t, fs, name); f.Role != role {
			t.Fatalf("role %s salah: %s", name, f.Role)
		}
	}
	if inbox := folderByName(t, fs, "INBOX"); inbox.Total != 2 || inbox.Unseen != 2 {
		t.Fatalf("hitungan INBOX salah: %+v", inbox)
	}
	if fs[0].Role != RoleInbox {
		t.Fatalf("INBOX harus urutan pertama: %+v", fs)
	}
}

func TestListMessagesCursorPagination(t *testing.T) {
	env := newTestEnv(t)
	for i := 1; i <= 7; i++ {
		env.seed(t, "INBOX", fmt.Sprintf("Pesan %d", i), "<p>x</p>")
	}
	ctx := testCtx(t)
	var subjects []string
	var cursor uint32
	for page := 0; page < 3; page++ {
		res, err := env.svc.ListMessages(ctx, env.acct, ListQuery{Limit: 3, Before: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if res.Total != 7 {
			t.Fatalf("total harus 7, dapat %d", res.Total)
		}
		for _, it := range res.Items {
			subjects = append(subjects, it.Subject)
		}
		cursor = res.NextCursor
	}
	got := strings.Join(subjects, ",")
	if got != "Pesan 7,Pesan 6,Pesan 5,Pesan 4,Pesan 3,Pesan 2,Pesan 1" || cursor != 0 {
		t.Fatalf("urutan/kursor salah: %s cursor=%d", got, cursor)
	}
}

func TestListMessagesSearchAndUnread(t *testing.T) {
	env := newTestEnv(t)
	env.seed(t, "INBOX", "Invoice Mei", "<p>tagihan</p>")
	env.seed(t, "INBOX", "Halo", "<p>apa kabar</p>")
	ctx := testCtx(t)
	res, err := env.svc.ListMessages(ctx, env.acct, ListQuery{Search: "Invoice"})
	if err != nil || len(res.Items) != 1 || res.Items[0].Subject != "Invoice Mei" {
		t.Fatalf("pencarian header salah: %+v %v", res, err)
	}
	all, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	if err := env.svc.SetFlags(ctx, env.acct, "INBOX", []uint32{all.Items[0].UID}, []imap.Flag{imap.FlagSeen}, nil); err != nil {
		t.Fatal(err)
	}
	unread, err := env.svc.ListMessages(ctx, env.acct, ListQuery{UnreadOnly: true})
	if err != nil || len(unread.Items) != 1 {
		t.Fatalf("filter belum dibaca salah (cache harus ter-invalidasi): %+v %v", unread, err)
	}
}

func TestGetMessageMarksSeenAndSanitizes(t *testing.T) {
	env := newTestEnv(t)
	env.seed(t, "INBOX", "Promo", `<p>hai</p><script>x()</script><img src="https://t.example/p.gif">`)
	ctx := testCtx(t)
	list, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	uid := list.Items[0].UID

	msg, err := env.svc.GetMessage(ctx, env.acct, GetOptions{UID: uid, MarkSeen: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg.HTML, "<script") || !strings.Contains(msg.HTML, "hai") || msg.RemoteBlocked != 1 {
		t.Fatalf("sanitasi salah: blocked=%d html=%s", msg.RemoteBlocked, msg.HTML)
	}
	if msg.MessageID != "Promo@example.test" || !msg.Seen {
		t.Fatalf("metadata salah: %+v", msg.Envelope)
	}
	again, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	if !again.Items[0].Seen {
		t.Fatal("pesan harus tertandai terbaca di server")
	}
	proxied, err := env.svc.GetMessage(ctx, env.acct, GetOptions{UID: uid, Images: ImagesProxy})
	if err != nil || !strings.Contains(proxied.HTML, "/api/mail/img?") {
		t.Fatalf("mode proxy gambar salah: %v %s", err, proxied.HTML)
	}
	if _, err := env.svc.GetMessage(ctx, env.acct, GetOptions{UID: 9999}); err != ErrNotFound {
		t.Fatalf("UID tidak ada harus ErrNotFound, dapat %v", err)
	}
}

func TestMoveFlagAndDelete(t *testing.T) {
	env := newTestEnv(t)
	env.seed(t, "INBOX", "A", "<p>a</p>")
	env.seed(t, "INBOX", "B", "<p>b</p>")
	ctx := testCtx(t)
	list, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	uidB, uidA := list.Items[0].UID, list.Items[1].UID

	if err := env.svc.SetFlags(ctx, env.acct, "INBOX", []uint32{uidB}, []imap.Flag{imap.FlagFlagged}, nil); err != nil {
		t.Fatal(err)
	}
	if l, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{}); !l.Items[0].Flagged {
		t.Fatal("flag bintang tidak tersimpan")
	}
	if err := env.svc.Move(ctx, env.acct, "INBOX", []uint32{uidA}, "Archive"); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.Delete(ctx, env.acct, "INBOX", []uint32{uidB}, false); err != nil {
		t.Fatal(err)
	}
	fs, _ := env.svc.Folders(ctx, env.acct)
	if folderByName(t, fs, "INBOX").Total != 0 || folderByName(t, fs, "Archive").Total != 1 || folderByName(t, fs, "Trash").Total != 1 {
		t.Fatalf("hasil move/delete salah: %+v", fs)
	}
	trash, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{Folder: "Trash"})
	if err := env.svc.Delete(ctx, env.acct, "Trash", []uint32{trash.Items[0].UID}, false); err != nil {
		t.Fatal(err)
	}
	fs, _ = env.svc.Folders(ctx, env.acct)
	if folderByName(t, fs, "Trash").Total != 0 {
		t.Fatal("hapus di Trash harus permanen")
	}
}

func TestSendSavesSentCopyAndDraftReplace(t *testing.T) {
	env := newTestEnv(t)
	ctx := testCtx(t)
	out := Outgoing{To: []Address{{"Bob", "bob@example.test"}}, Bcc: []Address{{"", "audit@example.test"}}, Subject: "Uji kirim", Text: "halo"}
	res, err := env.svc.Send(ctx, env.acct, SendRequest{Out: out, SaveSent: true})
	if err != nil || res.MessageID == "" || len(res.Warnings) != 0 {
		t.Fatalf("send gagal: %+v %v", res, err)
	}
	select {
	case data := <-env.smtpGot:
		if !bytes.Contains(data, []byte("From: \"Alice\" <alice@example.test>")) && !bytes.Contains(data, []byte("From: Alice <alice@example.test>")) {
			t.Fatalf("From harus dipaksa sesuai akun: %s", data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SMTP tidak menerima pesan")
	}
	fs, _ := env.svc.Folders(ctx, env.acct)
	if folderByName(t, fs, "Sent").Total != 1 {
		t.Fatal("salinan Sent tidak tersimpan")
	}

	uid, err := env.svc.SaveDraft(ctx, env.acct, SendRequest{Out: Outgoing{Subject: "Draf", Text: "v1"}})
	if err != nil || uid == 0 {
		t.Fatalf("simpan draf gagal: %d %v", uid, err)
	}
	if _, err := env.svc.SaveDraft(ctx, env.acct, SendRequest{Out: Outgoing{Subject: "Draf", Text: "v2"}, DraftUID: uid}); err != nil {
		t.Fatal(err)
	}
	fs, _ = env.svc.Folders(ctx, env.acct)
	if folderByName(t, fs, "Drafts").Total != 1 {
		t.Fatal("draf lama harus terganti")
	}
}

func TestStreamAttachmentAndForward(t *testing.T) {
	env := newTestEnv(t)
	env.seedRaw(t, "INBOX", crlf(fixtureMixed))
	ctx := testCtx(t)
	list, _ := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	uid := list.Items[0].UID
	if !list.Items[0].HasAttachment {
		t.Fatal("envelope harus menandai ada lampiran")
	}
	var got string
	err := env.svc.StreamAttachment(ctx, env.acct, "INBOX", uid, "1", func(name, ct string, body io.Reader) error {
		b, err := io.ReadAll(body)
		got = name + ":" + string(b)
		return err
	})
	if err != nil || got != "hello.txt:hello" {
		t.Fatalf("stream lampiran salah: %q %v", got, err)
	}
	_, err = env.svc.Send(ctx, env.acct, SendRequest{
		Out:     Outgoing{To: []Address{{"", "bob@example.test"}}, Subject: "Fwd: Lampiran", Text: "terusan"},
		Forward: &MessageRef{Folder: "INBOX", UID: uid},
	})
	if err != nil {
		t.Fatal(err)
	}
	data := <-env.smtpGot
	if !bytes.Contains(data, []byte("hello.txt")) {
		t.Fatal("lampiran asli harus ikut diteruskan")
	}
}

func TestSubfolderDoesNotHijackTrashRole(t *testing.T) {
	env := newTestEnv(t)
	if err := env.user.Create("A/Trash", nil); err != nil {
		t.Fatalf("gagal membuat subfolder A/Trash: %v", err)
	}
	env.seed(t, "INBOX", "Hapus saya", "<p>uji</p>")
	ctx := testCtx(t)

	fs, err := env.svc.Folders(ctx, env.acct)
	if err != nil {
		t.Fatal(err)
	}
	if f := folderByName(t, fs, "A/Trash"); f.Role != RoleNone {
		t.Fatalf("subfolder A/Trash tidak boleh mengambil role Trash, dapat %q", f.Role)
	}
	if f := folderByName(t, fs, "Trash"); f.Role != RoleTrash {
		t.Fatalf("folder Trash tingkat atas harus RoleTrash, dapat %q", f.Role)
	}
	list, err := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("gagal memuat INBOX: %+v %v", list, err)
	}
	if err := env.svc.Delete(ctx, env.acct, "INBOX", []uint32{list.Items[0].UID}, false); err != nil {
		t.Fatal(err)
	}
	env.svc.Forget(env.acct.ID)
	fs, err = env.svc.Folders(ctx, env.acct)
	if err != nil {
		t.Fatal(err)
	}
	if folderByName(t, fs, "Trash").Total != 1 || folderByName(t, fs, "A/Trash").Total != 0 {
		t.Fatalf("Delete harus memindahkan ke Trash tingkat atas, bukan A/Trash: %+v", fs)
	}

	// Pastikan fallback anak langsung INBOX dan atribut SPECIAL-USE tetap dihormati
	if got := roleOf(&imap.ListData{Mailbox: "INBOX.Trash", Delim: '.'}); got != RoleTrash {
		t.Fatalf("INBOX.Trash harus RoleTrash, dapat %q", got)
	}
	if got := roleOf(&imap.ListData{Mailbox: "INBOX/Sub/Trash", Delim: '/'}); got != RoleNone {
		t.Fatalf("INBOX/Sub/Trash harus RoleNone, dapat %q", got)
	}
	if got := roleOf(&imap.ListData{Mailbox: "A/Trash", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrTrash}}); got != RoleTrash {
		t.Fatalf("atribut SPECIAL-USE harus tetap mengembalikan RoleTrash, dapat %q", got)
	}
}

func TestServiceTestSuccessAndWrongPassword(t *testing.T) {
	env := newTestEnv(t)
	ctx := testCtx(t)
	if err := env.svc.Test(ctx, env.acct); err != nil {
		t.Fatalf("Test() akun valid harus berhasil: %v", err)
	}
	wrong := env.acct
	wrong.Password = "salah"
	if err := env.svc.Test(ctx, wrong); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Test() password salah harus ErrAuthFailed, dapat %v", err)
	}
}

func TestForgetDropsIdleAndInvalidatesInFlight(t *testing.T) {
	env := newTestEnv(t)
	ctx := testCtx(t)
	key := env.acct.poolKey()

	if _, err := env.svc.Folders(ctx, env.acct); err != nil {
		t.Fatal(err)
	}
	pool := env.svc.pool
	pool.mu.Lock()
	if len(pool.idle[key]) != 1 {
		pool.mu.Unlock()
		t.Fatalf("harus ada 1 koneksi idle setelah Folders, dapat %d", len(pool.idle[key]))
	}
	idlePC := pool.idle[key][0]
	semBefore := pool.sems[key]
	epochBefore := pool.epoch
	pool.mu.Unlock()

	env.svc.Forget(env.acct.ID)

	pool.mu.Lock()
	idleAfter := len(pool.idle[key])
	semAfter := pool.sems[key]
	epochAfter := pool.epoch
	pool.mu.Unlock()

	if idleAfter != 0 || idlePC.alive() {
		t.Fatalf("Forget harus menutup dan menghapus koneksi idle: idle=%d alive=%v", idleAfter, idlePC.alive())
	}
	if semAfter != semBefore {
		t.Fatal("Drop tidak boleh menghapus semaphore yang masih dapat dipakai operasi in-flight")
	}
	if epochAfter <= epochBefore {
		t.Fatalf("Drop harus menaikkan epoch: before=%d after=%d", epochBefore, epochAfter)
	}

	// Koneksi in-flight yang sudah di-take sebelum Forget tidak boleh kembali ke idle pool
	inflight, _, err := pool.take(ctx, env.acct, key)
	if err != nil {
		t.Fatal(err)
	}
	env.svc.Forget(env.acct.ID)
	pool.put(inflight)

	pool.mu.Lock()
	requeued := len(pool.idle[key])
	pool.mu.Unlock()
	if requeued != 0 || inflight.alive() {
		t.Fatalf("koneksi in-flight lama harus ditutup dan tidak di-pool ulang: idle=%d alive=%v", requeued, inflight.alive())
	}

	if _, err := env.svc.Folders(ctx, env.acct); err != nil {
		t.Fatalf("Folders setelah Forget harus membuat koneksi baru dan berhasil: %v", err)
	}
}

func TestDeleteEmptyUIDsReturnsErrInvalid(t *testing.T) {
	env := newTestEnv(t)
	ctx := testCtx(t)
	// Gunakan port tertutup agar test membuktikan validasi terjadi sebelum roundtrip IMAP
	unreachable := env.acct
	unreachable.IMAP.Port = 1
	if err := env.svc.Delete(ctx, unreachable, "INBOX", nil, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Delete dengan UID nil harus ErrInvalid, dapat %v", err)
	}
	if err := env.svc.Delete(ctx, unreachable, "INBOX", []uint32{}, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Delete dengan UID kosong harus ErrInvalid, dapat %v", err)
	}
}

func TestMoveToMissingFolderReturnsNotFound(t *testing.T) {
	env := newTestEnv(t)
	env.seed(t, "INBOX", "A", "<p>a</p>")
	ctx := testCtx(t)
	list, err := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("gagal memuat INBOX: %+v %v", list, err)
	}
	if err := env.svc.Move(ctx, env.acct, "INBOX", []uint32{list.Items[0].UID}, "TidakAda"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Move ke folder tidak ada harus ErrNotFound, dapat %v", err)
	}
}

func TestAccountStringRedactsPassword(t *testing.T) {
	a := Account{ID: 1, Email: "a@example.test", Username: "alice", Password: "super-secret-password"}
	if strings.Contains(a.String(), "super-secret-password") || !strings.Contains(a.String(), "[REDACTED]") {
		t.Fatalf("Account.String() harus menyamarkan password, dapat %s", a.String())
	}
}

func TestGetMessagePopulatesBcc(t *testing.T) {
	env := newTestEnv(t)
	raw := crlf("From: Alice <alice@example.test>\nTo: Bob <bob@example.test>\nBcc: Audit <audit@example.test>\nSubject: Draf Bcc\nMessage-ID: <bcc@example.test>\n\nisi draf\n")
	env.seedRaw(t, "Drafts", raw)
	ctx := testCtx(t)
	list, err := env.svc.ListMessages(ctx, env.acct, ListQuery{Folder: "Drafts"})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("gagal memuat Drafts: %+v %v", list, err)
	}
	msg, err := env.svc.GetMessage(ctx, env.acct, GetOptions{Folder: "Drafts", UID: list.Items[0].UID})
	if err != nil {
		t.Fatalf("gagal membuka draf: %v", err)
	}
	if len(msg.Bcc) != 1 || msg.Bcc[0].Email != "audit@example.test" {
		t.Fatalf("Bcc draf harus terisi, dapat %+v", msg.Bcc)
	}
}

func TestWithRawBodyRejectsOversizedWithoutDeadlock(t *testing.T) {
	env := newTestEnv(t)
	env.seed(t, "INBOX", "Pesan Besar", "<p>"+strings.Repeat("x", 128)+"</p>")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	list, err := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("gagal memuat INBOX: %+v %v", list, err)
	}
	uid := list.Items[0].UID

	err = env.svc.pool.WithAbort(ctx, env.acct, 3*time.Second, func(c *imapclient.Client, abort func()) error {
		if _, err := selectFolder(c, "INBOX"); err != nil {
			return err
		}
		return withRawBody(c, abort, imap.UIDSetNum(imap.UID(uid)), 32, func(r io.Reader) error {
			_, rerr := io.ReadAll(r)
			return rerr
		})
	})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("literal melebihi batas harus ErrTooLarge tanpa deadlock, dapat %v", err)
	}

	// Pastikan slot semaphore pool tetap bebas dan koneksi baru berjalan normal
	after, err := env.svc.ListMessages(ctx, env.acct, ListQuery{})
	if err != nil || len(after.Items) != 1 {
		t.Fatalf("operasi pool berikutnya gagal setelah abort literal: %+v %v", after, err)
	}
}
