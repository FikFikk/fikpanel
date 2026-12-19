<script lang="ts">
  import '../../styles/pages/mail/reader.css';
  import { formatBytes, formatDateTime } from '../../lib/utils/format';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { mailApi } from '../../lib/mail/client';
  import { formatAddressList } from '../../lib/mail/compose';
  import { splitLinks } from '../../lib/mail/linkify';
  import type { MailMessage } from '../../lib/mail/types';
  import type { MailState } from '../../lib/mail/state.svelte';
  import MailFrame from './MailFrame.svelte';

  interface Props {
    mail: MailState;
    onreply: (msg: MailMessage, all: boolean) => void;
    onforward: (msg: MailMessage) => void;
    oneditdraft: (msg: MailMessage) => void;
  }

  let { mail, onreply, onforward, oneditdraft }: Props = $props();

  let forcePlain = $state(false);
  let lightPaper = $state(true);

  const msg = $derived(mail.activeMessage);
  const visibleAttachments = $derived(msg ? msg.attachments.filter((a) => !a.inline) : []);
  const plainSegments = $derived(msg ? splitLinks(msg.text || '') : []);
  const selectableFolders = $derived(mail.folders.filter((f) => !f.no_select && f.name !== mail.activeFolder));

  // Reset mode teks polos saat berpindah pesan
  $effect(() => {
    void mail.activeUid;
    forcePlain = false;
  });

  async function handleDelete() {
    if (!msg) return;
    const permanent = mail.activeFolder === mail.trashFolderName || !mail.trashFolderName;
    if (permanent) {
      const ok = await confirmDialog({
        title: 'Hapus permanen email ini?',
        message: 'Pesan yang dihapus permanen tidak dapat dikembalikan.',
        confirmText: 'Hapus Permanen',
        cancelText: 'Batal',
        tone: 'danger',
      });
      if (!ok) return;
    }
    await mail.deleteUids([msg.uid], permanent);
  }

  function handleMoveSelect(ev: Event) {
    const sel = ev.currentTarget as HTMLSelectElement;
    const target = sel.value;
    sel.value = '';
    if (target && msg) void mail.moveUids([msg.uid], target);
  }

  // Izinkan pratinjau langsung hanya untuk gambar raster yang aman (SVG diblokir)
  function isSafeRaster(ct: string): boolean {
    const mime = ct.split(';')[0].trim().toLowerCase();
    return ['image/png', 'image/jpeg', 'image/gif', 'image/webp'].includes(mime);
  }
</script>

<section class="pg-mail-reader" aria-label="Pembaca pesan">
  {#if mail.loadingMessage && !msg}
    <div class="reader-empty">
      <span class="spinner" aria-label="Memuat isi email"></span>
    </div>
  {:else if mail.messageError}
    <div class="reader-empty">
      <div class="empty-state">
        <i class="ri-error-warning-line state__icon" aria-hidden="true"></i>
        <p class="empty-state__title">Tidak dapat membuka email</p>
        <p class="state__desc">{mail.messageError}</p>
      </div>
    </div>
  {:else if !msg}
    <div class="reader-empty">
      <div class="empty-state">
        <i class="ri-mail-line state__icon" aria-hidden="true"></i>
        <p class="empty-state__title">Pilih email untuk dibaca</p>
        <p class="state__desc">Gunakan j / k untuk berpindah cepat, c untuk menulis email baru.</p>
      </div>
    </div>
  {:else}
    <div class="reader-toolbar" role="toolbar" aria-label="Aksi email">
      {#if msg.draft || mail.activeFolder === mail.draftsFolderName}
        <button class="btn btn--primary btn--sm" type="button" onclick={() => oneditdraft(msg)}>
          <i class="ri-edit-line" aria-hidden="true"></i>
          <span>Lanjutkan Draf</span>
        </button>
      {:else}
        <button class="btn btn--secondary btn--sm" type="button" onclick={() => onreply(msg, false)}>
          <i class="ri-reply-line" aria-hidden="true"></i>
          <span>Balas</span>
        </button>
        <button class="btn btn--ghost btn--sm" type="button" onclick={() => onreply(msg, true)}>
          <i class="ri-reply-all-line" aria-hidden="true"></i>
          <span>Semua</span>
        </button>
        <button class="btn btn--ghost btn--sm" type="button" onclick={() => onforward(msg)}>
          <i class="ri-share-forward-line" aria-hidden="true"></i>
          <span>Teruskan</span>
        </button>
      {/if}

      <button
        class="btn btn--ghost btn--icon btn--sm"
        type="button"
        onclick={() => void mail.toggleFlagged(msg.uid)}
        aria-label={msg.flagged ? 'Hapus bintang' : 'Beri bintang'}
      >
        <i class={msg.flagged ? 'ri-star-fill' : 'ri-star-line'} aria-hidden="true"></i>
      </button>

      <button
        class="btn btn--ghost btn--icon btn--sm"
        type="button"
        onclick={() => void mail.setSeen([msg.uid], !msg.seen)}
        aria-label={msg.seen ? 'Tandai belum dibaca' : 'Tandai sudah dibaca'}
      >
        <i class={msg.seen ? 'ri-mail-unread-line' : 'ri-mail-open-line'} aria-hidden="true"></i>
      </button>

      {#if mail.archiveFolderName && mail.activeFolder !== mail.archiveFolderName}
        <button
          class="btn btn--ghost btn--icon btn--sm"
          type="button"
          onclick={() => void mail.moveUids([msg.uid], mail.archiveFolderName)}
          aria-label="Arsipkan email"
        >
          <i class="ri-archive-line" aria-hidden="true"></i>
        </button>
      {/if}

      {#if selectableFolders.length > 0}
        <select class="select move-select" aria-label="Pindah ke folder" onchange={handleMoveSelect}>
          <option value="">Pindah ke…</option>
          {#each selectableFolders as f (f.name)}
            <option value={f.name}>{f.name}</option>
          {/each}
        </select>
      {/if}

      <button class="btn btn--ghost btn--icon btn--sm" type="button" onclick={() => void handleDelete()} aria-label="Hapus email">
        <i class="ri-delete-bin-6-line" aria-hidden="true"></i>
      </button>

      <span class="toolbar-spacer"></span>

      {#if msg.html}
        <button
          class="btn btn--ghost btn--icon btn--sm"
          type="button"
          onclick={() => (lightPaper = !lightPaper)}
          aria-label={lightPaper ? 'Gunakan kertas ikuti tema' : 'Gunakan kertas terang'}
        >
          <i class={lightPaper ? 'ri-moon-line' : 'ri-sun-line'} aria-hidden="true"></i>
        </button>
        <button
          class="btn btn--ghost btn--xs"
          type="button"
          onclick={() => (forcePlain = !forcePlain)}
        >
          {forcePlain ? 'Tampilan HTML' : 'Teks Polos'}
        </button>
      {/if}
    </div>

    <header class="reader-head">
      <h2 class="reader-subject">{msg.subject || '(Tanpa subjek)'}</h2>
      <div class="reader-meta">
        <span class="reader-from">{formatAddressList(msg.from) || '(Tanpa pengirim)'}</span>
        <span class="tabular">{msg.date ? formatDateTime(msg.date) : ''}</span>
      </div>
      <div class="reader-addrs">
        <span>Kepada: {formatAddressList(msg.to) || '-'}</span>
        {#if msg.cc.length > 0}
          <span>Cc: {formatAddressList(msg.cc)}</span>
        {/if}
      </div>
    </header>

    {#if msg.remote_blocked > 0 && !mail.remoteImagesLoaded && mail.activeAccount?.remote_images !== 'never'}
      <div class="alert alert--info reader-banner" role="status">
        <span>{msg.remote_blocked} gambar eksternal diblokir untuk melindungi privasi Anda.</span>
        <button
          class="btn btn--secondary btn--xs"
          type="button"
          onclick={() => void mail.openMessage(msg.uid, { loadImages: true, markSeen: false })}
        >
          Tampilkan Gambar
        </button>
      </div>
    {/if}

    {#if visibleAttachments.length > 0 && mail.activeAccountId}
      <div class="attachments-bar" aria-label="Daftar lampiran">
        {#each visibleAttachments as att (att.part_id)}
          {@const dlUrl = mailApi.attachmentUrl(mail.activeAccountId, mail.activeFolder, msg.uid, att.part_id, false)}
          <a class="att-chip" href={dlUrl} download={att.filename}>
            <i class="ri-attachment-2" aria-hidden="true"></i>
            <span>{att.filename}</span>
            <span class="text-muted tabular">({formatBytes(att.size)})</span>
          </a>
          {#if isSafeRaster(att.content_type)}
            <a
              class="btn btn--ghost btn--icon btn--xs"
              href={mailApi.attachmentUrl(mail.activeAccountId, mail.activeFolder, msg.uid, att.part_id, true)}
              target="_blank"
              rel="noopener noreferrer"
              aria-label={`Pratinjau gambar ${att.filename}`}
            >
              <i class="ri-eye-line" aria-hidden="true"></i>
            </a>
          {/if}
        {/each}
      </div>
    {/if}

    <div class="reader-body">
      {#if msg.html && !forcePlain}
        <MailFrame html={msg.html} {lightPaper} />
      {:else}
        <pre class="mail-plain">{#each plainSegments as seg}{#if seg.kind === 'link'}<a href={seg.href} target="_blank" rel="noopener noreferrer">{seg.text}</a>{:else}{seg.text}{/if}{/each}{#if msg.text_truncated}

[Isi pesan dipotong karena melebihi 1 MB]{/if}</pre>
      {/if}
    </div>
  {/if}
</section>
