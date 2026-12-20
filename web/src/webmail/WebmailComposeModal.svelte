<script lang="ts">
  import Modal from '../lib/components/ui/Modal.svelte';
  import { confirmDialog } from '../lib/stores/confirm.svelte';
  import { toast } from '../lib/stores/toast.svelte';
  import { formatBytes } from '../lib/utils/format';
  import { validateAttachmentFiles } from '../lib/mail/compose';
  import type { ComposeDraft } from '../lib/mail/types';
  import { buildWebmailComposeForm, webmailSaveDraft, webmailSend } from '../lib/webmail/client';
  import type { WebmailState } from '../lib/webmail/state.svelte';

  interface Props {
    wm: WebmailState;
  }

  let { wm }: Props = $props();

  let draft = $state<ComposeDraft | null>(null);
  let files = $state<File[]>([]);
  let showCc = $state(false);
  let showBcc = $state(false);
  let dragging = $state(false);
  let sending = $state(false);
  let saving = $state(false);
  let dirty = $state(false);
  let formError = $state('');
  let fileInput = $state<HTMLInputElement | null>(null);

  let wasOpen = false;
  let openEpoch = 0;
  let destroyed = false;

  const isEn = $derived(wm.lang === 'en');

  // Lacak unmount komponen agar mutasi kirim/simpan yang terlambat tidak mengubah state
  $effect(() => {
    destroyed = false;
    return () => {
      destroyed = true;
      openEpoch++;
    };
  });

  // Salin draf awal hanya saat modal berubah dari tertutup menjadi terbuka
  $effect(() => {
    const isOpen = wm.compose.open;
    const initial = wm.compose.draft;
    if (isOpen && !wasOpen && initial) {
      openEpoch++;
      draft = { ...initial, references: [...initial.references] };
      files = [];
      showCc = Boolean(initial.cc);
      showBcc = Boolean(initial.bcc);
      dragging = false;
      sending = false;
      saving = false;
      dirty = false;
      formError = '';
    } else if (!isOpen && wasOpen) {
      openEpoch++;
      sending = false;
      saving = false;
    }
    wasOpen = isOpen;
  });

  const modalTitle = $derived.by(() => {
    if (!draft) return isEn ? 'Compose Message' : 'Tulis Pesan';
    switch (draft.mode) {
      case 'reply':
        return isEn ? 'Reply' : 'Balas Pesan';
      case 'reply-all':
        return isEn ? 'Reply All' : 'Balas ke Semua';
      case 'forward':
        return isEn ? 'Forward' : 'Teruskan Pesan';
      case 'draft':
        return isEn ? 'Edit Draft' : 'Edit Draf';
      default:
        return isEn ? 'Compose Message' : 'Tulis Pesan Baru';
    }
  });

  function addFiles(incoming: FileList | File[]) {
    const next = [...files, ...Array.from(incoming)];
    const err = validateAttachmentFiles(next);
    if (err) {
      formError = err;
      return;
    }
    formError = '';
    files = next;
    dirty = true;
  }

  function removeFile(idx: number) {
    files = files.filter((_, i) => i !== idx);
    dirty = true;
  }

  function handleDrop(ev: DragEvent) {
    ev.preventDefault();
    dragging = false;
    if (ev.dataTransfer?.files?.length) addFiles(ev.dataTransfer.files);
  }

  // Konfirmasi penutupan bila ada perubahan draf yang belum disimpan
  async function requestClose() {
    if (sending || saving) return;
    if (dirty) {
      const ok = await confirmDialog({
        title: isEn ? 'Discard unsaved message?' : 'Tutup editor pesan?',
        message: isEn
          ? 'Changes not saved to Drafts will be lost.'
          : 'Perubahan yang belum disimpan ke Draf akan hilang.',
        confirmText: isEn ? 'Discard' : 'Buang Perubahan',
        cancelText: isEn ? 'Keep Writing' : 'Lanjut Menulis',
        tone: 'danger',
      });
      if (!ok || destroyed) return;
    }
    wm.closeCompose();
  }

  // Simpan draf ke folder Drafts sambil menjaga UID lampiran tetap sinkron agar tidak terduplikasi
  async function handleSaveDraft() {
    if (!draft || !wm.mailbox || saving || sending) return;
    const reqEpoch = openEpoch;
    const reqMailboxId = wm.mailbox.id;
    saving = true;
    formError = '';

    try {
      const fd = buildWebmailComposeForm(draft, files);
      const res = await webmailSaveDraft(fd);
      if (destroyed || openEpoch !== reqEpoch || wm.mailbox?.id !== reqMailboxId || !draft) return;

      if (res.uid > 0) {
        const savedAtts = draft.forward_attachments_count + files.length;
        draft.draft_uid = res.uid;
        if (savedAtts > 0 && wm.draftsFolderName) {
          draft.forward_folder = wm.draftsFolderName;
          draft.forward_uid = res.uid;
          draft.forward_attachments_count = savedAtts;
          files = [];
        } else if (savedAtts === 0) {
          draft.forward_uid = 0;
          draft.forward_folder = '';
        }
      }
      dirty = false;
      toast.success(isEn ? 'Draft saved.' : 'Draf tersimpan.');
      void wm.refresh();
    } catch (err) {
      if (destroyed || openEpoch !== reqEpoch || wm.mailbox?.id !== reqMailboxId) return;
      formError = err instanceof Error && err.message
        ? err.message
        : (isEn ? 'Failed to save draft.' : 'Gagal menyimpan draf.');
    } finally {
      if (!destroyed && openEpoch === reqEpoch) {
        saving = false;
      }
    }
  }

  // Kirim email melalui submission lokal /webmail/api/messages/send
  async function handleSend() {
    if (!draft || !wm.mailbox || sending || saving) return;
    if (!draft.to.trim() && !draft.cc.trim() && !draft.bcc.trim()) {
      formError = isEn
        ? 'Enter at least one recipient in To, Cc, or Bcc.'
        : 'Isi minimal satu penerima pada Kepada, Cc, atau Bcc.';
      return;
    }

    const reqEpoch = openEpoch;
    const reqMailboxId = wm.mailbox.id;
    sending = true;
    formError = '';

    try {
      const fd = buildWebmailComposeForm(draft, files);
      const res = await webmailSend(fd);
      if (destroyed || openEpoch !== reqEpoch || wm.mailbox?.id !== reqMailboxId) return;

      dirty = false;
      if (res.warnings?.length) {
        toast.warning(res.warnings[0]);
      } else {
        toast.success(isEn ? 'Message sent.' : 'Email berhasil dikirim.');
      }
      wm.closeCompose();
      void wm.refresh();
    } catch (err) {
      if (destroyed || openEpoch !== reqEpoch || wm.mailbox?.id !== reqMailboxId) return;
      formError = err instanceof Error && err.message
        ? err.message
        : (isEn ? 'Failed to send message.' : 'Gagal mengirim email.');
    } finally {
      if (!destroyed && openEpoch === reqEpoch) {
        sending = false;
      }
    }
  }
</script>

<Modal
  open={wm.compose.open}
  title={modalTitle}
  subtitle={wm.mailbox ? `${isEn ? 'From' : 'Dari'}: ${wm.mailbox.email}` : ''}
  size="lg"
  onclose={() => void requestClose()}
>
  {#if draft}
    <div class="wm-compose-body">
      {#if formError}
        <div class="alert alert--danger" role="alert">
          <i class="ri-error-warning-line" aria-hidden="true"></i>
          <span>{formError}</span>
        </div>
      {/if}

      <div class="field">
        <label class="field__label" for="wm-compose-to">
          {isEn ? 'To' : 'Kepada'}
        </label>
        <div class="wm-addr-row">
          <input
            id="wm-compose-to"
            class="input wm-addr-input"
            type="text"
            placeholder="nama@domain.com, lain@domain.com"
            bind:value={draft.to}
            oninput={() => {
              dirty = true;
              formError = '';
            }}
            disabled={sending || saving}
          />
          {#if !showCc}
            <button class="btn btn--ghost btn--xs" type="button" onclick={() => (showCc = true)}>
              Cc
            </button>
          {/if}
          {#if !showBcc}
            <button class="btn btn--ghost btn--xs" type="button" onclick={() => (showBcc = true)}>
              Bcc
            </button>
          {/if}
        </div>
      </div>

      {#if showCc}
        <div class="field">
          <label class="field__label" for="wm-compose-cc">Cc</label>
          <input
            id="wm-compose-cc"
            class="input"
            type="text"
            bind:value={draft.cc}
            oninput={() => {
              dirty = true;
              formError = '';
            }}
            disabled={sending || saving}
          />
        </div>
      {/if}

      {#if showBcc}
        <div class="field">
          <label class="field__label" for="wm-compose-bcc">Bcc</label>
          <input
            id="wm-compose-bcc"
            class="input"
            type="text"
            bind:value={draft.bcc}
            oninput={() => {
              dirty = true;
              formError = '';
            }}
            disabled={sending || saving}
          />
        </div>
      {/if}

      <div class="field">
        <label class="field__label" for="wm-compose-subject">
          {isEn ? 'Subject' : 'Subjek'}
        </label>
        <input
          id="wm-compose-subject"
          class="input"
          type="text"
          bind:value={draft.subject}
          oninput={() => (dirty = true)}
          disabled={sending || saving}
        />
      </div>

      <div class="field">
        <label class="field__label" for="wm-compose-body">
          {isEn ? 'Message' : 'Pesan'}
        </label>
        <textarea
          id="wm-compose-body"
          class="input wm-compose-textarea"
          bind:value={draft.text}
          oninput={() => (dirty = true)}
          disabled={sending || saving}
        ></textarea>
      </div>

      {#if draft.forward_attachments_count > 0}
        <div class="alert alert--info" role="status">
          <i class="ri-attachment-2" aria-hidden="true"></i>
          <span>
            {isEn
              ? `${draft.forward_attachments_count} attachment(s) from the original message will be included.`
              : `${draft.forward_attachments_count} lampiran dari pesan asli akan otomatis disertakan.`}
          </span>
        </div>
      {/if}

      <div
        class="wm-dropzone"
        class:is-over={dragging}
        role="region"
        aria-label={isEn ? 'Attachments' : 'Lampiran email'}
        ondragover={(e) => {
          e.preventDefault();
          dragging = true;
        }}
        ondragleave={() => (dragging = false)}
        ondrop={handleDrop}
      >
        <div class="row-between">
          <span class="text-xs text-muted">
            {isEn
              ? 'Drop files here or pick attachments (max 25 MB, 20 files)'
              : 'Tarik file ke sini atau pilih lampiran (maks. 25 MB, 20 file)'}
          </span>
          <button
            class="btn btn--secondary btn--xs"
            type="button"
            onclick={() => fileInput?.click()}
            disabled={sending || saving}
          >
            <i class="ri-attachment-2" aria-hidden="true"></i>
            <span>{isEn ? 'Attach' : 'Lampirkan'}</span>
          </button>
          <input
            bind:this={fileInput}
            class="wm-file-input-hidden"
            type="file"
            multiple
            onchange={(e) => {
              const list = (e.currentTarget as HTMLInputElement).files;
              if (list?.length) addFiles(list);
              (e.currentTarget as HTMLInputElement).value = '';
            }}
          />
        </div>

        {#if files.length > 0}
          <div class="wm-file-list">
            {#each files as f, i (`${f.name}-${i}`)}
              <span class="wm-file-chip">
                <span>{f.name}</span>
                <span class="text-muted tabular">({formatBytes(f.size)})</span>
                <button
                  class="btn btn--ghost btn--icon btn--xs"
                  type="button"
                  onclick={() => removeFile(i)}
                  disabled={sending || saving}
                  aria-label={isEn ? `Remove attachment ${f.name}` : `Hapus lampiran ${f.name}`}
                >
                  <i class="ri-close-line" aria-hidden="true"></i>
                </button>
              </span>
            {/each}
          </div>
        {/if}
      </div>
    </div>
  {/if}

  {#snippet footer()}
    <button
      class="btn btn--ghost"
      type="button"
      onclick={() => void requestClose()}
      disabled={sending || saving}
    >
      {isEn ? 'Cancel' : 'Batal'}
    </button>
    <button
      class="btn btn--secondary"
      type="button"
      onclick={() => void handleSaveDraft()}
      disabled={sending || saving}
    >
      {saving ? (isEn ? 'Saving…' : 'Menyimpan…') : (isEn ? 'Save Draft' : 'Simpan Draf')}
    </button>
    <button
      class="btn btn--primary"
      type="button"
      onclick={() => void handleSend()}
      disabled={sending || saving}
    >
      <i class="ri-send-plane-fill" aria-hidden="true"></i>
      <span>{sending ? (isEn ? 'Sending…' : 'Mengirim…') : (isEn ? 'Send' : 'Kirim')}</span>
    </button>
  {/snippet}
</Modal>
