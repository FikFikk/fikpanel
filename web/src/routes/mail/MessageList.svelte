<script lang="ts">
  import '../../styles/pages/mail/list.css';
  import { formatRelative } from '../../lib/utils/format';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import type { MailEnvelope } from '../../lib/mail/types';
  import type { MailState } from '../../lib/mail/state.svelte';

  interface Props {
    mail: MailState;
    searchInput?: HTMLInputElement | null;
  }

  let { mail, searchInput = $bindable(null) }: Props = $props();

  const ROW_H = 74;
  const OVERSCAN = 8;

  let scrollEl = $state<HTMLDivElement | null>(null);
  let scrollTop = $state(0);
  let viewportH = $state(600);
  let draftSearch = $state('');
  let searchTimer: ReturnType<typeof setTimeout> | undefined;

  // Sinkronkan input pencarian saat ganti akun/folder
  $effect(() => {
    draftSearch = mail.search;
  });

  // Reset posisi gulir ke atas saat berpindah akun atau folder
  $effect(() => {
    void mail.activeAccountId;
    void mail.activeFolder;
    scrollTop = 0;
    if (scrollEl) scrollEl.scrollTop = 0;
  });

  // Batalkan timer debounce pencarian saat komponen dilepas
  $effect(() => {
    return () => clearTimeout(searchTimer);
  });

  // Ukur tinggi viewport daftar agar virtualisasi akurat saat resize jendela
  $effect(() => {
    if (!scrollEl) return;
    const ro = new ResizeObserver((entries) => {
      viewportH = entries[0]?.contentRect.height || 600;
    });
    ro.observe(scrollEl);
    return () => ro.disconnect();
  });

  const totalHeight = $derived(mail.items.length * ROW_H);
  const startIndex = $derived(Math.max(0, Math.floor(scrollTop / ROW_H) - OVERSCAN));
  const endIndex = $derived(
    Math.min(mail.items.length, Math.ceil((scrollTop + viewportH) / ROW_H) + OVERSCAN),
  );
  const visibleSlice = $derived(mail.items.slice(startIndex, endIndex));
  const selectedSet = $derived(new Set(mail.selectedUids));
  const allSelected = $derived(mail.items.length > 0 && mail.selectedUids.length === mail.items.length);

  function handleScroll(ev: Event) {
    const el = ev.currentTarget as HTMLDivElement;
    scrollTop = el.scrollTop;
    // Muat halaman berikutnya otomatis saat mendekati 400px dari dasar
    if (mail.nextCursor > 0 && !mail.loadingMore && el.scrollHeight - el.scrollTop - el.clientHeight < 400) {
      void mail.loadMessages(false);
    }
  }

  function handleSearchInput(ev: Event) {
    draftSearch = (ev.currentTarget as HTMLInputElement).value;
    clearTimeout(searchTimer);
    searchTimer = setTimeout(() => {
      void mail.applyFilter({ search: draftSearch });
    }, 300);
  }

  function clearSearch() {
    clearTimeout(searchTimer);
    draftSearch = '';
    void mail.applyFilter({ search: '', deep: false });
  }

  function senderLabel(m: MailEnvelope): string {
    const first = m.from[0];
    if (!first) return '(Tanpa pengirim)';
    return first.name || first.email;
  }

  async function handleBulkDelete() {
    const uids = [...mail.selectedUids];
    if (uids.length === 0) return;
    const permanent = mail.activeFolder === mail.trashFolderName || !mail.trashFolderName;
    if (permanent) {
      const ok = await confirmDialog({
        title: 'Hapus permanen pesan terpilih?',
        message: `${uids.length} email akan dihapus permanen dari server dan tidak dapat dikembalikan.`,
        confirmText: 'Hapus Permanen',
        cancelText: 'Batal',
        tone: 'danger',
      });
      if (!ok) return;
    }
    await mail.deleteUids(uids, permanent);
  }
</script>

<section class="pg-mail-list" aria-label="Daftar pesan">
  <div class="list-head">
    <div class="search-row">
      <div class="input-wrap search-input-box">
        <i class="ri-search-line input__icon" aria-hidden="true"></i>
        <input
          bind:this={searchInput}
          class="input input--search"
          type="search"
          placeholder="Cari pengirim atau subjek… (tekan /)"
          value={draftSearch}
          oninput={handleSearchInput}
          aria-label="Cari email"
        />
      </div>
      {#if draftSearch}
        <button class="btn btn--ghost btn--icon btn--sm" type="button" onclick={clearSearch} aria-label="Bersihkan pencarian">
          <i class="ri-close-line" aria-hidden="true"></i>
        </button>
      {/if}
    </div>

    <div class="filter-row">
      <div class="filter-chips">
        <button
          type="button"
          class="btn btn--xs"
          class:btn--primary={mail.unreadOnly}
          class:btn--ghost={!mail.unreadOnly}
          onclick={() => void mail.applyFilter({ unreadOnly: !mail.unreadOnly })}
        >
          Belum dibaca
        </button>
        {#if draftSearch.trim()}
          <button
            type="button"
            class="btn btn--xs"
            class:btn--primary={mail.deepSearch}
            class:btn--ghost={!mail.deepSearch}
            onclick={() => void mail.applyFilter({ deep: !mail.deepSearch })}
            title="Cari juga di dalam isi email (lebih lambat)"
          >
            Termasuk isi
          </button>
        {/if}
      </div>
      <span class="tabular">{mail.total} pesan</span>
    </div>
  </div>

  {#if mail.selectedUids.length > 0}
    <div class="bulk-bar" role="toolbar" aria-label="Aksi pesan terpilih">
      <input type="checkbox" checked={allSelected} onchange={() => mail.toggleSelectAll()} aria-label="Pilih semua pesan" />
      <span class="bulk-count">{mail.selectedUids.length} dipilih</span>
      <button
        class="btn btn--ghost btn--icon btn--xs"
        type="button"
        onclick={() => void mail.setSeen(mail.selectedUids, true)}
        aria-label="Tandai sudah dibaca"
      >
        <i class="ri-mail-open-line" aria-hidden="true"></i>
      </button>
      <button
        class="btn btn--ghost btn--icon btn--xs"
        type="button"
        onclick={() => void mail.setSeen(mail.selectedUids, false)}
        aria-label="Tandai belum dibaca"
      >
        <i class="ri-mail-unread-line" aria-hidden="true"></i>
      </button>
      {#if mail.archiveFolderName && mail.activeFolder !== mail.archiveFolderName}
        <button
          class="btn btn--ghost btn--icon btn--xs"
          type="button"
          onclick={() => void mail.moveUids(mail.selectedUids, mail.archiveFolderName)}
          aria-label="Arsipkan pesan terpilih"
        >
          <i class="ri-archive-line" aria-hidden="true"></i>
        </button>
      {/if}
      <button
        class="btn btn--ghost btn--icon btn--xs"
        type="button"
        onclick={() => void handleBulkDelete()}
        aria-label="Hapus pesan terpilih"
      >
        <i class="ri-delete-bin-6-line" aria-hidden="true"></i>
      </button>
      <button class="btn btn--ghost btn--icon btn--xs" type="button" onclick={() => mail.clearSelection()} aria-label="Batal pilih">
        <i class="ri-close-line" aria-hidden="true"></i>
      </button>
    </div>
  {/if}

  <div class="list-scroll" bind:this={scrollEl} onscroll={handleScroll}>
    {#if mail.loadingList && mail.items.length === 0}
      <div class="list-skeletons">
        <div class="skeleton sk-row"></div>
        <div class="skeleton sk-row"></div>
        <div class="skeleton sk-row"></div>
        <div class="skeleton sk-row"></div>
      </div>
    {:else if mail.listError}
      <div class="empty-state">
        <i class="ri-error-warning-line state__icon" aria-hidden="true"></i>
        <p class="empty-state__title">Gagal memuat pesan</p>
        <p class="state__desc">{mail.listError}</p>
        <div class="state__actions">
          <button class="btn btn--secondary btn--sm" type="button" onclick={() => void mail.loadMessages(true)}>Coba Lagi</button>
        </div>
      </div>
    {:else if mail.items.length === 0}
      <div class="empty-state">
        <i class="ri-mail-open-line state__icon" aria-hidden="true"></i>
        <p class="empty-state__title">Folder kosong</p>
        <p class="state__desc">
          {mail.search || mail.unreadOnly ? 'Tidak ada email yang cocok dengan filter.' : 'Belum ada pesan di folder ini.'}
        </p>
      </div>
    {:else}
      <div class="virtual-spacer" style="--list-h: {totalHeight}px">
        {#each visibleSlice as item, i (item.uid)}
          {@const idx = startIndex + i}
          <div
            class="msg-row"
            class:is-unread={!item.seen}
            class:is-active={mail.activeUid === item.uid}
            style="--row-y: {idx * ROW_H}px"
          >
            <div class="row-checks">
              <input
                type="checkbox"
                checked={selectedSet.has(item.uid)}
                onchange={() => mail.toggleSelect(item.uid)}
                aria-label={`Pilih email ${item.subject || 'tanpa subjek'}`}
              />
              <button
                type="button"
                class="star-btn"
                class:is-starred={item.flagged}
                onclick={() => void mail.toggleFlagged(item.uid)}
                aria-label={item.flagged ? 'Hapus bintang' : 'Beri bintang'}
              >
                <i class={item.flagged ? 'ri-star-fill' : 'ri-star-line'} aria-hidden="true"></i>
              </button>
            </div>

            <button type="button" class="row-main" onclick={() => void mail.openMessage(item.uid)}>
              <div class="row-top">
                <span class="row-sender">{senderLabel(item)}</span>
              </div>
              <span class="row-subject">{item.subject || '(Tanpa subjek)'}</span>
            </button>

            <div class="row-meta">
              <span class="tabular">{item.date ? formatRelative(item.date) : ''}</span>
              <span class="row-icons">
                {#if item.answered}
                  <i class="ri-reply-line" title="Sudah dibalas" aria-hidden="true"></i>
                {/if}
                {#if item.has_attachment}
                  <i class="ri-attachment-2" title="Ada lampiran" aria-hidden="true"></i>
                {/if}
              </span>
            </div>
          </div>
        {/each}
      </div>

      {#if mail.loadingMore}
        <div class="list-foot">
          <span class="spinner" aria-label="Memuat pesan lebih lama"></span>
        </div>
      {/if}
    {/if}
  </div>
</section>
