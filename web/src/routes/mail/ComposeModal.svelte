<script lang="ts">
  import '../../styles/pages/mail/compose.css';
  import Modal from '../../lib/components/ui/Modal.svelte';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { toast } from '../../lib/stores/toast.svelte';
  import { formatBytes } from '../../lib/utils/format';
  import { mailApi } from '../../lib/mail/client';
  import { validateAttachmentFiles } from '../../lib/mail/compose';
  import type { ComposeDraft } from '../../lib/mail/types';

  interface Props {
    open: boolean;
    accountId: number;
    fromEmail: string;
    draftsFolder: string;
    initial: ComposeDraft | null;
    onclose: () => void;
    onsent: () => void;
  }

  let { open, accountId, fromEmail, draftsFolder, initial, onclose, onsent }: Props = $props();

  let draft = $state<ComposeDraft | null>(null);
  let files = $state<File[]>([]);
  let showCc = $state(false);
  let showBcc = $state(false);
  let dragging = $state(false);
  let sending = $state(false);
  let saving = $state(false);
  let dirty = $state(false);
  let fileInput = $state<HTMLInputElement | null>(null);

  // Salin draf awal setiap kali modal dibuka
  $effect(() => {
    if (!open || !initial) return;
    draft = { ...initial, references: [...initial.references] };
    files = [];
    showCc = Boolean(initial.cc);
    showBcc = Boolean(initial.bcc);
    dirty = false;
  });

  const modalTitle = $derived.by(() => {
    if (!draft) return 'Tulis Email';
    switch (draft.mode) {
      case 'reply':
        return 'Balas Email';
      case 'reply-all':
        return 'Balas ke Semua';
      case 'forward':
        return 'Teruskan Email';
      case 'draft':
        return 'Edit Draf';
      default:
        return 'Tulis Email Baru';
    }
  });

  function addFiles(incoming: FileList | File[]) {
    const next = [...files, ...Array.from(incoming)];
    const err = validateAttachmentFiles(next);
    if (err) {
      toast.error(err);
      return;
    }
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

  // Konfirmasi sebelum menutup apabila ada perubahan yang belum tersimpan
  async function requestClose() {
    if (sending || saving) return;
    if (dirty) {
      const ok = await confirmDialog({
        title: 'Tutup editor email?',
        message: 'Perubahan yang belum disimpan ke Draf akan hilang.',
        confirmText: 'Buang Perubahan',
        cancelText: 'Lanjut Menulis',
        tone: 'danger',
      });
      if (!ok) return;
    }
    onclose();
  }

  async function handleSaveDraft() {
    if (!draft || saving || sending) return;
    saving = true;
    try {
      const res = await mailApi.saveDraft(accountId, draft, files);
      if (res.uid > 0) {
        const savedAtts = draft.forward_attachments_count + files.length;
        draft.draft_uid = res.uid;
        if (savedAtts > 0 && draftsFolder) {
          // Arahkan referensi lampiran ke draf terbaru dan kosongkan antrean lokal agar tidak terduplikasi
          draft.forward_folder = draftsFolder;
          draft.forward_uid = res.uid;
          draft.forward_attachments_count = savedAtts;
          files = [];
        } else if (savedAtts === 0) {
          draft.forward_uid = 0;
          draft.forward_folder = '';
        }
      }
      dirty = false;
      toast.success('Draf tersimpan');
      onsent();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Gagal menyimpan draf');
    } finally {
      saving = false;
    }
  }

  async function handleSend() {
    if (!draft || sending || saving) return;
    if (!draft.to.trim() && !draft.cc.trim() && !draft.bcc.trim()) {
      toast.warning('Isi minimal satu penerima pada Kepada, Cc, atau Bcc');
      return;
    }
    sending = true;
    try {
      const res = await mailApi.send(accountId, draft, files);
      dirty = false;
      if (res.warnings?.length) {
        toast.warning(res.warnings[0]);
      } else {
        toast.success('Email berhasil dikirim');
      }
      onsent();
      onclose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Gagal mengirim email');
    } finally {
      sending = false;
    }
  }
</script>

<Modal {open} title={modalTitle} subtitle={`Dari: ${fromEmail}`} size="lg" onclose={() => void requestClose()}>
  {#if draft}
    <div class="pg-mail-compose">
      <div class="field">
        <label class="field__label" for="mail-to">Kepada</label>
        <div class="addr-row">
          <input
            id="mail-to"
            class="input addr-row__input"
            type="text"
            placeholder="nama@domain.com, lain@domain.com"
            bind:value={draft.to}
            oninput={() => (dirty = true)}
          />
          {#if !showCc}
            <button class="btn btn--ghost btn--xs" type="button" onclick={() => (showCc = true)}>Cc</button>
          {/if}
          {#if !showBcc}
            <button class="btn btn--ghost btn--xs" type="button" onclick={() => (showBcc = true)}>Bcc</button>
          {/if}
        </div>
      </div>

      {#if showCc}
        <div class="field">
          <label class="field__label" for="mail-cc">Cc</label>
          <input id="mail-cc" class="input" type="text" bind:value={draft.cc} oninput={() => (dirty = true)} />
        </div>
      {/if}

      {#if showBcc}
        <div class="field">
          <label class="field__label" for="mail-bcc">Bcc</label>
          <input id="mail-bcc" class="input" type="text" bind:value={draft.bcc} oninput={() => (dirty = true)} />
        </div>
      {/if}

      <div class="field">
        <label class="field__label" for="mail-subject">Subjek</label>
        <input id="mail-subject" class="input" type="text" bind:value={draft.subject} oninput={() => (dirty = true)} />
      </div>

      <div class="field">
        <label class="field__label" for="mail-body">Pesan</label>
        <textarea
          id="mail-body"
          class="input body-textarea"
          bind:value={draft.text}
          oninput={() => (dirty = true)}
        ></textarea>
      </div>

      {#if draft.forward_attachments_count > 0}
        <div class="alert alert--info">
          <span>{draft.forward_attachments_count} lampiran dari pesan asli akan otomatis disertakan.</span>
        </div>
      {/if}

      <div
        class="dropzone"
        class:is-over={dragging}
        role="region"
        aria-label="Lampiran email"
        ondragover={(e) => {
          e.preventDefault();
          dragging = true;
        }}
        ondragleave={() => (dragging = false)}
        ondrop={handleDrop}
      >
        <div class="row-between">
          <span class="text-muted">Tarik file ke sini atau pilih lampiran (maks. 25 MB, 20 file)</span>
          <button class="btn btn--secondary btn--xs" type="button" onclick={() => fileInput?.click()}>
            <i class="ri-attachment-2" aria-hidden="true"></i>
            <span>Lampirkan</span>
          </button>
          <input
            bind:this={fileInput}
            class="file-input-hidden"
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
          <div class="file-list">
            {#each files as f, i (`${f.name}-${i}`)}
              <span class="file-chip">
                <span>{f.name}</span>
                <span class="text-muted tabular">({formatBytes(f.size)})</span>
                <button
                  class="btn btn--ghost btn--icon btn--xs"
                  type="button"
                  onclick={() => removeFile(i)}
                  aria-label={`Hapus lampiran ${f.name}`}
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
    <button class="btn btn--ghost" type="button" onclick={() => void requestClose()} disabled={sending || saving}>
      Batal
    </button>
    <button class="btn btn--secondary" type="button" onclick={() => void handleSaveDraft()} disabled={sending || saving}>
      {saving ? 'Menyimpan…' : 'Simpan Draf'}
    </button>
    <button class="btn btn--primary" type="button" onclick={() => void handleSend()} disabled={sending || saving}>
      <i class="ri-send-plane-fill" aria-hidden="true"></i>
      <span>{sending ? 'Mengirim…' : 'Kirim'}</span>
    </button>
  {/snippet}
</Modal>
