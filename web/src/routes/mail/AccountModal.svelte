<script lang="ts">
  import '../../styles/pages/mail/account.css';
  import Modal from '../../lib/components/ui/Modal.svelte';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { toast } from '../../lib/stores/toast.svelte';
  import { mailApi } from '../../lib/mail/client';
  import type {
    MailAccount,
    MailAccountInput,
    MailAutoconfigSuggestion,
    MailSecurity,
  } from '../../lib/mail/types';

  interface Props {
    open: boolean;
    editing: MailAccount | null;
    onclose: () => void;
    onsaved: (accountId?: number) => void;
  }

  let { open, editing, onclose, onsaved }: Props = $props();

  let form = $state<MailAccountInput>(emptyForm());
  let suggestions = $state<MailAutoconfigSuggestion[]>([]);
  let detecting = $state(false);
  let testing = $state(false);
  let saving = $state(false);
  let deleting = $state(false);

  function emptyForm(): MailAccountInput {
    return {
      label: '',
      email: '',
      display_name: '',
      imap_host: '',
      imap_port: 993,
      imap_security: 'tls',
      smtp_host: '',
      smtp_port: 465,
      smtp_security: 'tls',
      username: '',
      password: '',
      signature: '',
      remote_images: 'ask',
      save_sent: true,
    };
  }

  // Inisialisasi ulang form setiap kali modal dibuka untuk tambah atau ubah akun
  $effect(() => {
    if (!open) return;
    suggestions = [];
    if (editing) {
      form = {
        id: editing.id,
        label: editing.label,
        email: editing.email,
        display_name: editing.display_name,
        imap_host: editing.imap_host,
        imap_port: editing.imap_port,
        imap_security: editing.imap_security,
        smtp_host: editing.smtp_host,
        smtp_port: editing.smtp_port,
        smtp_security: editing.smtp_security,
        username: editing.username,
        password: '',
        signature: editing.signature,
        remote_images: editing.remote_images,
        save_sent: editing.save_sent,
      };
    } else {
      form = emptyForm();
    }
  });

  function setImapSec(sec: MailSecurity) {
    form.imap_security = sec;
    form.imap_port = sec === 'tls' ? 993 : 143;
  }

  function setSmtpSec(sec: MailSecurity) {
    form.smtp_security = sec;
    form.smtp_port = sec === 'tls' ? 465 : sec === 'starttls' ? 587 : 25;
  }

  async function runAutoconfig() {
    if (!form.email.includes('@') || detecting) return;
    detecting = true;
    try {
      const res = await mailApi.autoconfig(form.email);
      suggestions = res.suggestions ?? [];
      if (suggestions.length === 0) {
        toast.info('Tidak ditemukan saran otomatis; isi host IMAP/SMTP secara manual.');
      } else {
        applySuggestion(suggestions[0]);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Deteksi otomatis gagal');
    } finally {
      detecting = false;
    }
  }

  function applySuggestion(s: MailAutoconfigSuggestion) {
    form.imap_host = s.imap.host;
    form.imap_port = s.imap.port;
    form.imap_security = s.imap.security;
    form.smtp_host = s.smtp.host;
    form.smtp_port = s.smtp.port;
    form.smtp_security = s.smtp.security;
    if (!form.username) form.username = form.email.trim();
  }

  async function handleTest() {
    if (testing || saving || deleting) return;
    testing = true;
    try {
      await mailApi.testAccount(form);
      toast.success('Koneksi IMAP & SMTP berhasil diverifikasi');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Uji koneksi gagal');
    } finally {
      testing = false;
    }
  }

  async function handleSave() {
    if (saving || testing || deleting) return;
    saving = true;
    try {
      const res = editing
        ? await mailApi.updateAccount(editing.id, form)
        : await mailApi.createAccount(form);
      toast.success(editing ? 'Akun email diperbarui' : 'Akun email terhubung');
      onsaved(res.account.id);
      onclose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Gagal menyimpan akun email');
    } finally {
      saving = false;
    }
  }

  async function handleDelete() {
    if (!editing || deleting || saving || testing) return;
    const ok = await confirmDialog({
      title: `Hapus akun ${editing.email}?`,
      message: 'Koneksi webmail ini akan dilepas dari FikPanel. Email di server tidak dihapus.',
      confirmText: 'Hapus Akun',
      cancelText: 'Batal',
      tone: 'danger',
    });
    if (!ok) return;
    deleting = true;
    try {
      await mailApi.deleteAccount(editing.id);
      toast.success('Akun email dihapus');
      onsaved();
      onclose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Gagal menghapus akun');
    } finally {
      deleting = false;
    }
  }
</script>

<Modal
  {open}
  title={editing ? 'Pengaturan Akun Email' : 'Hubungkan Akun Email'}
  subtitle="Password disimpan terenkripsi AES-256-GCM dan diverifikasi sebelum disimpan."
  size="lg"
  {onclose}
>
  <div class="pg-mail-account">
    <div class="grid-2">
      <div class="field">
        <label class="field__label" for="acc-email">Alamat Email</label>
        <input
          id="acc-email"
          class="input"
          type="email"
          placeholder="admin@domainanda.com"
          bind:value={form.email}
          onblur={() => {
            if (!form.username && form.email.includes('@')) form.username = form.email.trim();
          }}
        />
      </div>
      <div class="field">
        <label class="field__label" for="acc-name">Nama Pengirim</label>
        <input id="acc-name" class="input" type="text" placeholder="Tim Support" bind:value={form.display_name} />
      </div>
    </div>

    <div class="autoconfig-row">
      <button class="btn btn--secondary btn--sm" type="button" onclick={() => void runAutoconfig()} disabled={detecting || !form.email.includes('@')}>
        <i class="ri-magic-line" aria-hidden="true"></i>
        <span>{detecting ? 'Mendeteksi…' : 'Deteksi Server Otomatis'}</span>
      </button>
      {#each suggestions as s, i (`${s.source}-${i}`)}
        <button class="btn btn--ghost btn--xs" type="button" onclick={() => applySuggestion(s)}>
          Pakai {s.source === 'local' ? 'Server Lokal' : s.source === 'dns-srv' ? 'DNS SRV' : s.imap.host}
        </button>
      {/each}
    </div>

    <div class="grid-2">
      <div class="field">
        <label class="field__label" for="acc-user">Username IMAP/SMTP</label>
        <input id="acc-user" class="input" type="text" bind:value={form.username} />
      </div>
      <div class="field">
        <label class="field__label" for="acc-pass">Password {editing ? '(kosongkan jika tidak diubah)' : ''}</label>
        <input id="acc-pass" class="input" type="password" autocomplete="new-password" bind:value={form.password} />
      </div>
    </div>

    <div>
      <p class="section-title">Server Masuk (IMAP)</p>
      <div class="grid-endpoint">
        <input class="input" type="text" placeholder="127.0.0.1 atau mail.domain.com" aria-label="Host IMAP" bind:value={form.imap_host} />
        <input class="input" type="number" min="1" max="65535" aria-label="Port IMAP" bind:value={form.imap_port} />
        <select
          class="select"
          aria-label="Keamanan IMAP"
          value={form.imap_security}
          onchange={(e) => setImapSec((e.currentTarget as HTMLSelectElement).value as MailSecurity)}
        >
          <option value="tls">SSL/TLS</option>
          <option value="starttls">STARTTLS</option>
          <option value="none">Tanpa TLS (Lokal)</option>
        </select>
      </div>
    </div>

    <div>
      <p class="section-title">Server Keluar (SMTP)</p>
      <div class="grid-endpoint">
        <input class="input" type="text" placeholder="127.0.0.1 atau mail.domain.com" aria-label="Host SMTP" bind:value={form.smtp_host} />
        <input class="input" type="number" min="1" max="65535" aria-label="Port SMTP" bind:value={form.smtp_port} />
        <select
          class="select"
          aria-label="Keamanan SMTP"
          value={form.smtp_security}
          onchange={(e) => setSmtpSec((e.currentTarget as HTMLSelectElement).value as MailSecurity)}
        >
          <option value="tls">SSL/TLS</option>
          <option value="starttls">STARTTLS</option>
          <option value="none">Tanpa TLS (Lokal)</option>
        </select>
      </div>
    </div>

    <div class="grid-2">
      <div class="field">
        <label class="field__label" for="acc-label">Label Akun (opsional)</label>
        <input id="acc-label" class="input" type="text" placeholder="Kantor" bind:value={form.label} />
      </div>
      <div class="field">
        <label class="field__label" for="acc-img">Gambar Eksternal</label>
        <select id="acc-img" class="select" bind:value={form.remote_images}>
          <option value="ask">Tanya dulu (Rekomendasi)</option>
          <option value="always">Selalu muat via proxy aman</option>
          <option value="never">Selalu blokir</option>
        </select>
      </div>
    </div>

    <div class="field">
      <label class="field__label" for="acc-sig">Tanda Tangan Email</label>
      <textarea id="acc-sig" class="input" rows="3" bind:value={form.signature}></textarea>
    </div>

    <label class="check-row">
      <input type="checkbox" bind:checked={form.save_sent} />
      <span>Simpan salinan email keluar ke folder Sent</span>
    </label>
  </div>

  {#snippet footer()}
    {#if editing}
      <button class="btn btn--danger" type="button" onclick={() => void handleDelete()} disabled={deleting || saving || testing}>
        {deleting ? 'Menghapus…' : 'Hapus Akun'}
      </button>
    {/if}
    <button class="btn btn--secondary" type="button" onclick={() => void handleTest()} disabled={testing || saving || deleting}>
      {testing ? 'Menguji…' : 'Uji Koneksi'}
    </button>
    <button class="btn btn--primary" type="button" onclick={() => void handleSave()} disabled={saving || testing || deleting}>
      {saving ? 'Menyimpan…' : 'Simpan Akun'}
    </button>
  {/snippet}
</Modal>
