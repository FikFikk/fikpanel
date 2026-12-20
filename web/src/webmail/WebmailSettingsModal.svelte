<script lang="ts">
  import Modal from '../lib/components/ui/Modal.svelte';
  import type { WebmailState } from '../lib/webmail/state.svelte';

  interface Props {
    wm: WebmailState;
  }

  let { wm }: Props = $props();

  let displayName = $state('');
  let imagePolicy = $state<'ask' | 'never' | 'always'>('ask');
  let signatureHtml = $state('');
  let currentPassword = $state('');
  let newPassword = $state('');
  let confirmPassword = $state('');
  let saving = $state(false);
  let submitError = $state('');
  let passwordError = $state('');

  let wasOpen = false;
  let openEpoch = 0;
  let destroyed = false;

  const isEn = $derived(wm.lang === 'en');

  // Normalisasi kebijakan gambar eksternal lama (allow/block) ke opsi modern UI
  function normalizeImagePolicy(raw?: string): 'ask' | 'never' | 'always' {
    if (raw === 'always' || raw === 'allow') return 'always';
    if (raw === 'never' || raw === 'block') return 'never';
    return 'ask';
  }

  // Pantau lifecycle komponen agar respons async setelah unmount tidak memutasi state
  $effect(() => {
    destroyed = false;
    return () => {
      destroyed = true;
      openEpoch++;
    };
  });

  // Inisialisasi ulang nilai formulir hanya ketika modal berubah dari tertutup menjadi terbuka
  $effect(() => {
    const isOpen = wm.settingsOpen;
    if (isOpen && !wasOpen) {
      openEpoch++;
      const mb = wm.mailbox;
      displayName = mb?.display_name ?? '';
      imagePolicy = normalizeImagePolicy(mb?.external_images_policy);
      signatureHtml = mb?.signature_html ?? '';
      currentPassword = '';
      newPassword = '';
      confirmPassword = '';
      submitError = '';
      passwordError = '';
      saving = false;
    } else if (!isOpen && wasOpen) {
      openEpoch++;
      saving = false;
    }
    wasOpen = isOpen;
  });

  function handleClose() {
    if (saving) return;
    wm.closeSettings();
  }

  // Validasi form profil dan pergantian kata sandi (HTTP 422 ditampilkan inline tanpa logout)
  async function handleSubmit(ev: SubmitEvent) {
    ev.preventDefault();
    if (saving || !wm.mailbox) return;

    submitError = '';
    passwordError = '';

    const wantsPasswordChange = Boolean(currentPassword || newPassword || confirmPassword);
    if (wantsPasswordChange) {
      if (!currentPassword) {
        passwordError = isEn
          ? 'Current password is required to set a new password.'
          : 'Kata sandi saat ini wajib diisi untuk mengganti kata sandi.';
        return;
      }
      if (newPassword.length < 8 || newPassword.length > 72) {
        passwordError = isEn
          ? 'New password must be between 8 and 72 characters.'
          : 'Kata sandi baru harus berjumlah 8 hingga 72 karakter.';
        return;
      }
      if (newPassword !== confirmPassword) {
        passwordError = isEn
          ? 'New password confirmation does not match.'
          : 'Konfirmasi kata sandi baru tidak cocok.';
        return;
      }
    }

    const reqEpoch = openEpoch;
    const reqMailboxId = wm.mailbox.id;
    saving = true;

    try {
      const payload = {
        display_name: displayName.trim(),
        external_images_policy: imagePolicy,
        signature_html: signatureHtml,
        ...(wantsPasswordChange
          ? { current_password: currentPassword, new_password: newPassword }
          : {}),
      };
      const res = await wm.updateProfile(payload);
      if (destroyed || openEpoch !== reqEpoch || wm.mailbox?.id !== reqMailboxId) return;

      if (!res.ok) {
        if (res.error) {
          submitError = res.error;
        }
        return;
      }

      currentPassword = '';
      newPassword = '';
      confirmPassword = '';
      wm.closeSettings();
    } finally {
      if (!destroyed && openEpoch === reqEpoch) {
        saving = false;
      }
    }
  }
</script>

<Modal
  open={wm.settingsOpen}
  title={isEn ? 'Mailbox Settings' : 'Pengaturan Mailbox'}
  subtitle={wm.mailbox?.email ?? ''}
  size="md"
  onclose={handleClose}
>
  <form id="wm-settings-form" class="wm-settings-grid" onsubmit={(e) => void handleSubmit(e)} novalidate>
    {#if submitError}
      <div class="alert alert--danger wm-settings-full" role="alert">
        <i class="ri-error-warning-line" aria-hidden="true"></i>
        <span>{submitError}</span>
      </div>
    {/if}

    <div class="field wm-settings-full">
      <label class="field__label" for="wm-set-name">
        {isEn ? 'Sender name' : 'Nama Pengirim'}
      </label>
      <input
        id="wm-set-name"
        class="input"
        type="text"
        maxlength="120"
        placeholder={isEn ? 'e.g. Support Team' : 'contoh: Tim Dukungan'}
        bind:value={displayName}
        disabled={saving}
      />
    </div>

    <div class="field wm-settings-full">
      <label class="field__label" for="wm-set-images">
        {isEn ? 'External images policy' : 'Kebijakan Gambar Eksternal'}
      </label>
      <select id="wm-set-images" class="select" bind:value={imagePolicy} disabled={saving}>
        <option value="ask">
          {isEn ? 'Ask before loading (recommended)' : 'Tanyakan sebelum memuat (disarankan)'}
        </option>
        <option value="never">
          {isEn ? 'Never load external images' : 'Jangan pernah muat gambar eksternal'}
        </option>
        <option value="always">
          {isEn ? 'Always load via privacy proxy' : 'Selalu muat melalui proxy privasi'}
        </option>
      </select>
    </div>

    <div class="field wm-settings-full">
      <label class="field__label" for="wm-set-sig">
        {isEn ? 'Email signature' : 'Tanda Tangan Email'}
      </label>
      <textarea
        id="wm-set-sig"
        class="input"
        rows="4"
        placeholder={isEn ? 'Best regards,\nYour Name' : 'Salam hangat,\nNama Anda'}
        bind:value={signatureHtml}
        disabled={saving}
      ></textarea>
      <span class="field__hint">
        {isEn
          ? 'Converted safely to plain text when composing new messages.'
          : 'Dikonversi secara aman menjadi teks polos saat menulis pesan baru.'}
      </span>
    </div>

    <div class="wm-section-divider">
      <h3 class="wm-section-title">
        {isEn ? 'Change mailbox password' : 'Ganti Kata Sandi Mailbox'}
      </h3>
      <p class="wm-section-desc">
        {isEn
          ? 'Leave blank if you do not want to change your password.'
          : 'Biarkan kosong jika tidak ingin mengganti kata sandi.'}
      </p>
    </div>

    <div class="field wm-settings-full">
      <label class="field__label" for="wm-set-cur-pw">
        {isEn ? 'Current password' : 'Kata Sandi Saat Ini'}
      </label>
      <input
        id="wm-set-cur-pw"
        class="input"
        type="password"
        autocomplete="current-password"
        bind:value={currentPassword}
        oninput={() => {
          passwordError = '';
          submitError = '';
        }}
        disabled={saving}
      />
    </div>

    <div class="field">
      <label class="field__label" for="wm-set-new-pw">
        {isEn ? 'New password' : 'Kata Sandi Baru'}
      </label>
      <input
        id="wm-set-new-pw"
        class="input"
        type="password"
        autocomplete="new-password"
        minlength="8"
        maxlength="72"
        placeholder={isEn ? '8–72 characters' : '8–72 karakter'}
        bind:value={newPassword}
        oninput={() => {
          passwordError = '';
          submitError = '';
        }}
        disabled={saving}
      />
    </div>

    <div class="field">
      <label class="field__label" for="wm-set-confirm-pw">
        {isEn ? 'Confirm new password' : 'Konfirmasi Kata Sandi Baru'}
      </label>
      <input
        id="wm-set-confirm-pw"
        class="input"
        type="password"
        autocomplete="new-password"
        minlength="8"
        maxlength="72"
        bind:value={confirmPassword}
        oninput={() => {
          passwordError = '';
          submitError = '';
        }}
        disabled={saving}
      />
    </div>

    {#if passwordError}
      <p class="field__error wm-settings-full" role="alert">
        <i class="ri-error-warning-line" aria-hidden="true"></i>
        <span>{passwordError}</span>
      </p>
    {/if}
  </form>

  {#snippet footer()}
    <button class="btn btn--ghost" type="button" onclick={handleClose} disabled={saving}>
      {isEn ? 'Cancel' : 'Batal'}
    </button>
    <button class="btn btn--primary" type="submit" form="wm-settings-form" disabled={saving}>
      {#if saving}
        <span class="spinner" aria-hidden="true"></span>
        <span>{isEn ? 'Saving…' : 'Menyimpan…'}</span>
      {:else}
        <span>{isEn ? 'Save Settings' : 'Simpan Pengaturan'}</span>
      {/if}
    </button>
  {/snippet}
</Modal>
