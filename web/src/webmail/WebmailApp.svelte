<script lang="ts">
  import { onMount } from 'svelte';
  import ConfirmHost from '../lib/components/ui/ConfirmHost.svelte';
  import ToastHost from '../lib/components/ui/ToastHost.svelte';
  import { confirmDialog, confirmState, promptDialog } from '../lib/stores/confirm.svelte';
  import { formatBytes, formatDateTime, formatRelative } from '../lib/utils/format';
  import { formatAddressList } from '../lib/mail/compose';
  import { splitLinks } from '../lib/mail/linkify';
  import type { MailEnvelope, MailFolder } from '../lib/mail/types';
  import { webmailAttachmentUrl } from '../lib/webmail/client';
  import { WebmailState } from '../lib/webmail/state.svelte';
  import WebmailComposeModal from './WebmailComposeModal.svelte';
  import WebmailFrame from './WebmailFrame.svelte';
  import WebmailLogin from './WebmailLogin.svelte';
  import WebmailSettingsModal from './WebmailSettingsModal.svelte';

  const wm = new WebmailState();

  let searchInput = $state<HTMLInputElement | null>(null);
  let draftSearch = $state('');
  let drawerOpen = $state(false);
  let lightPaper = $state(true);
  let forcePlain = $state(false);
  let searchTimer: ReturnType<typeof setTimeout> | undefined;

  const isEn = $derived(wm.lang === 'en');

  // Inisialisasi sesi webmail sekali saat komponen dipasang dan bersihkan saat dilepas
  onMount(() => {
    document.documentElement.setAttribute('data-theme', wm.theme);
    void wm.init();
    return () => {
      clearTimeout(searchTimer);
      searchTimer = undefined;
      wm.destroy();
    };
  });

  // Terapkan perubahan tema webmail ke atribut DOM tanpa menyentuh store fp:appearance admin
  $effect(() => {
    if (typeof document !== 'undefined') {
      document.documentElement.setAttribute('data-theme', wm.theme);
    }
  });

  // Batalkan debounce pencarian yang masih tertunda saat sesi berakhir atau pengguna keluar
  $effect(() => {
    if (wm.authStatus !== 'authenticated') {
      clearTimeout(searchTimer);
      searchTimer = undefined;
    }
  });

  // Sinkronkan nilai input pencarian saat store di-reset (logout / ganti sesi)
  $effect(() => {
    draftSearch = wm.search;
  });

  // Reset mode teks polos ketika pengguna berpindah pesan
  $effect(() => {
    void wm.activeUid;
    forcePlain = false;
  });

  function handleToggleTheme() {
    wm.toggleTheme();
    document.documentElement.setAttribute('data-theme', wm.theme);
  }

  // Ambil inisial singkat 1–2 huruf untuk avatar pengguna dan pengirim
  function getInitials(label: string): string {
    const clean = (label || '').replace(/[<>"()]/g, ' ').trim();
    if (!clean) return '?';
    const localPart = clean.includes('@') && !clean.includes(' ') ? clean.split('@')[0] : clean;
    const parts = localPart.split(/[\s._-]+/).filter(Boolean);
    if (parts.length >= 2) {
      return (parts[0][0] + parts[1][0]).toUpperCase();
    }
    return localPart.slice(0, 2).toUpperCase();
  }

  function senderLabel(m: MailEnvelope): string {
    const first = m.from[0];
    if (!first) return isEn ? '(No sender)' : '(Tanpa pengirim)';
    return first.name || first.email;
  }

  function systemFolderLabel(role: string, fallback: string): string {
    switch (role) {
      case 'inbox':
        return isEn ? 'Inbox' : 'Kotak masuk';
      case 'sent':
        return isEn ? 'Sent' : 'Terkirim';
      case 'drafts':
        return isEn ? 'Drafts' : 'Draf';
      case 'junk':
        return 'Spam';
      case 'trash':
        return isEn ? 'Trash' : 'Sampah';
      case 'archive':
        return isEn ? 'Archive' : 'Arsip';
      default:
        return fallback;
    }
  }

  function systemFolderIcon(role: string): string {
    switch (role) {
      case 'inbox':
        return 'ri-inbox-line';
      case 'sent':
        return 'ri-send-plane-line';
      case 'drafts':
        return 'ri-draft-line';
      case 'junk':
        return 'ri-spam-2-line';
      case 'trash':
        return 'ri-delete-bin-6-line';
      case 'archive':
        return 'ri-archive-line';
      default:
        return 'ri-folder-3-line';
    }
  }

  // Izinkan tautan pratinjau tab baru hanya untuk format gambar raster yang aman (SVG diblokir)
  function isSafeRaster(ct: string): boolean {
    const mime = ct.split(';')[0].trim().toLowerCase();
    return ['image/png', 'image/jpeg', 'image/gif', 'image/webp'].includes(mime);
  }

  // Klasifikasikan folder sistem berurutan sesuai tata letak MoorCP dan folder kustom pengguna
  const inboxFolder = $derived(
    wm.folders.find((f) => f.role === 'inbox' && !f.no_select) ??
      wm.folders.find((f) => f.name.toUpperCase() === 'INBOX' && !f.no_select) ??
      null,
  );

  const systemRoles = ['sent', 'drafts', 'junk', 'trash', 'archive'] as const;

  const secondarySystemFolders = $derived.by(() => {
    const out: MailFolder[] = [];
    for (const role of systemRoles) {
      const found = wm.folders.find((f) => f.role === role && !f.no_select);
      if (found) out.push(found);
    }
    return out;
  });

  const systemFolderSet = $derived.by(() => {
    const set = new Set<string>();
    if (inboxFolder) set.add(inboxFolder.name);
    for (const f of secondarySystemFolders) set.add(f.name);
    return set;
  });

  const customFolders = $derived(wm.folders.filter((f) => !f.no_select && !systemFolderSet.has(f.name)));
  const selectableFolders = $derived(wm.folders.filter((f) => !f.no_select && f.name !== wm.activeFolder));

  const isStarredSidebarActive = $derived(
    wm.filterTab === 'starred' && (!inboxFolder || wm.activeFolder === inboxFolder.name),
  );

  const activeHeading = $derived.by(() => {
    if (isStarredSidebarActive) return isEn ? 'Starred' : 'Berbintang';
    const meta = wm.currentFolderMeta;
    if (meta && meta.role) return systemFolderLabel(meta.role, meta.name);
    if (wm.activeFolder.toUpperCase() === 'INBOX') return isEn ? 'Inbox' : 'Kotak masuk';
    return wm.activeFolder;
  });

  const activeUnreadCount = $derived(
    isStarredSidebarActive || wm.filterTab === 'starred'
      ? wm.items.filter((m) => !m.seen).length
      : (wm.currentFolderMeta?.unseen ?? 0),
  );
  const activeMsg = $derived(wm.activeMessage);
  const visibleAttachments = $derived(activeMsg ? activeMsg.attachments.filter((a) => !a.inline) : []);
  const plainSegments = $derived(activeMsg ? splitLinks(activeMsg.text || '') : []);
  const selectedSet = $derived(new Set(wm.selectedUids));
  const allSelected = $derived(wm.items.length > 0 && wm.selectedUids.length === wm.items.length);
  const userInitials = $derived(getInitials(wm.mailbox?.display_name || wm.mailbox?.email || ''));
  const showImageBanner = $derived(
    Boolean(
      activeMsg &&
        activeMsg.remote_blocked > 0 &&
        !wm.remoteImagesLoaded &&
        wm.mailbox?.external_images_policy !== 'never' &&
        wm.mailbox?.external_images_policy !== 'block',
    ),
  );

  const liveStatusText = $derived.by(() => {
    switch (wm.liveStatus) {
      case 'live':
        return isEn ? 'Live' : 'Terhubung';
      case 'reconnecting':
        return isEn ? 'Syncing…' : 'Menyinkronkan…';
      case 'error':
        return isEn ? 'Offline' : 'Terputus';
      default:
        return isEn ? 'Idle' : 'Siaga';
    }
  });

  // Navigasi folder sistem, tampilan virtual Berbintang, dan folder kustom
  async function selectRealFolder(folderName: string) {
    drawerOpen = false;
    if (wm.activeFolder !== folderName) {
      wm.filterTab = 'all';
      await wm.selectFolder(folderName);
    } else if (wm.filterTab !== 'all') {
      await wm.setFilterTab('all');
    }
  }

  async function selectStarredView() {
    drawerOpen = false;
    const targetInbox = inboxFolder?.name ?? 'INBOX';
    if (wm.activeFolder !== targetInbox) {
      wm.filterTab = 'starred';
      await wm.selectFolder(targetInbox);
    } else {
      await wm.setFilterTab('starred');
    }
  }

  async function handleCreateFolder() {
    const name = await promptDialog({
      title: isEn ? 'Create Folder' : 'Buat Folder Baru',
      label: isEn ? 'Folder name' : 'Nama folder',
      placeholder: isEn ? 'e.g. Invoices' : 'contoh: Faktur',
      confirmText: isEn ? 'Create' : 'Buat Folder',
      cancelText: isEn ? 'Cancel' : 'Batal',
    });
    if (!name) return;
    await wm.createFolder(name);
  }

  async function handleDeleteFolder(name: string) {
    const ok = await confirmDialog({
      title: isEn ? `Delete folder "${name}"?` : `Hapus folder "${name}"?`,
      message: isEn
        ? 'The folder and its contents on the mail server will be permanently removed.'
        : 'Folder beserta isinya di server email akan dihapus permanen.',
      confirmText: isEn ? 'Delete Folder' : 'Hapus Folder',
      cancelText: isEn ? 'Cancel' : 'Batal',
      tone: 'danger',
    });
    if (!ok) return;
    await wm.deleteFolder(name);
  }

  // Pencarian dengan debounce 300ms dan dukungan Enter langsung
  function handleSearchInput(ev: Event) {
    draftSearch = (ev.currentTarget as HTMLInputElement).value;
    clearTimeout(searchTimer);
    searchTimer = setTimeout(() => {
      void wm.applySearch(draftSearch);
    }, 300);
  }

  function handleSearchSubmit(ev: SubmitEvent) {
    ev.preventDefault();
    clearTimeout(searchTimer);
    void wm.applySearch(draftSearch);
  }

  function clearSearch() {
    clearTimeout(searchTimer);
    searchTimer = undefined;
    draftSearch = '';
    void wm.applySearch('', false);
  }

  function handleToggleDeepSearch() {
    clearTimeout(searchTimer);
    searchTimer = undefined;
    void wm.applySearch(draftSearch, !wm.deepSearch);
  }

  function handleMoveSelect(ev: Event) {
    const sel = ev.currentTarget as HTMLSelectElement;
    const target = sel.value;
    sel.value = '';
    if (target && activeMsg) void wm.moveUids([activeMsg.uid], target);
  }

  async function handleDeleteMessage(uids: number[]) {
    if (uids.length === 0) return;
    const permanent = wm.activeFolder === wm.trashFolderName || !wm.trashFolderName;
    if (permanent) {
      const ok = await confirmDialog({
        title: isEn ? 'Delete permanently?' : 'Hapus permanen email?',
        message: isEn
          ? `${uids.length} message(s) will be permanently deleted from the server.`
          : `${uids.length} email akan dihapus permanen dan tidak dapat dikembalikan.`,
        confirmText: isEn ? 'Delete Permanently' : 'Hapus Permanen',
        cancelText: isEn ? 'Cancel' : 'Batal',
        tone: 'danger',
      });
      if (!ok) return;
    }
    await wm.deleteUids(uids, permanent);
  }

  // Pintasan keyboard global (diabaikan saat fokus pada input/modal/dialog)
  function isEditableTarget(el: EventTarget | null): boolean {
    if (!(el instanceof HTMLElement)) return false;
    const tag = el.tagName.toLowerCase();
    return tag === 'input' || tag === 'textarea' || tag === 'select' || el.isContentEditable;
  }

  function handleWindowKeydown(ev: KeyboardEvent) {
    if (wm.authStatus !== 'authenticated') return;
    if (wm.compose.open || wm.settingsOpen || confirmState.open) return;
    if (ev.ctrlKey || ev.metaKey || ev.altKey) return;

    if (ev.key === 'Escape') {
      if (isEditableTarget(ev.target)) {
        if (ev.target === searchInput) {
          searchInput?.blur();
        }
        return;
      }
      if (drawerOpen) {
        drawerOpen = false;
      } else if (wm.activeUid !== null) {
        wm.closeMessage();
      }
      return;
    }

    if (isEditableTarget(ev.target)) return;

    if (ev.key === 'c') {
      ev.preventDefault();
      wm.openCompose('new');
      return;
    }
    if (ev.key === '/') {
      ev.preventDefault();
      searchInput?.focus();
      return;
    }
    if (ev.key === 'j' || ev.key === 'k') {
      if (wm.items.length === 0) return;
      ev.preventDefault();
      const idx = wm.items.findIndex((x) => x.uid === wm.activeUid);
      const nextIdx =
        ev.key === 'j'
          ? Math.min(wm.items.length - 1, idx < 0 ? 0 : idx + 1)
          : Math.max(0, idx < 0 ? 0 : idx - 1);
      void wm.openMessage(wm.items[nextIdx].uid);
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<div class="pg-webmail-portal" class:is-drawer-open={drawerOpen} class:has-open-message={wm.activeUid !== null}>
  {#if wm.authStatus === 'loading'}
    <div class="wm-boot" role="status" aria-live="polite">
      <span class="spinner" aria-hidden="true"></span>
      <span>{isEn ? 'Loading webmail…' : 'Memuat portal webmail…'}</span>
    </div>
  {:else if wm.authStatus === 'unauthenticated'}
    <WebmailLogin {wm} ontoggletheme={handleToggleTheme} />
  {:else}
    <div class="wm-workspace">
      <!-- Bilah atas: breadcrumb, pencarian terpusat, muat ulang, tema, profil, & keluar -->
      <header class="wm-topbar">
        <div class="wm-topbar-left">
          <button
            type="button"
            class="btn btn--ghost btn--icon btn--sm wm-mobile-menu-btn"
            onclick={() => (drawerOpen = !drawerOpen)}
            aria-label={isEn ? 'Toggle folders menu' : 'Buka daftar folder'}
            title={isEn ? 'Folders' : 'Daftar folder'}
          >
            <i class="ri-menu-line" aria-hidden="true"></i>
          </button>

          <nav class="wm-breadcrumb" aria-label={isEn ? 'Current folder path' : 'Lokasi folder'}>
            <span class="wm-breadcrumb-root">Email</span>
            <span class="wm-breadcrumb-sep" aria-hidden="true">/</span>
            <span class="wm-breadcrumb-current">{activeHeading}</span>
          </nav>
        </div>

        <form class="wm-topbar-search" onsubmit={handleSearchSubmit}>
          <div class="input-wrap wm-search-box">
            <i class="ri-search-line input__icon" aria-hidden="true"></i>
            <input
              bind:this={searchInput}
              class="input input--search"
              type="search"
              placeholder={isEn
                ? 'Search sender, subject, or message body'
                : 'Cari pengirim, subjek, atau isi pesan'}
              value={draftSearch}
              oninput={handleSearchInput}
              aria-label={isEn ? 'Search messages' : 'Cari pesan email'}
            />
          </div>
          {#if draftSearch.trim()}
            <button
              type="button"
              class="wm-filter-chip"
              class:is-active={wm.deepSearch}
              onclick={handleToggleDeepSearch}
              title={isEn ? 'Search inside message body too' : 'Cari juga di dalam isi pesan'}
            >
              {isEn ? 'Body' : 'Isi'}
            </button>
            <button
              type="button"
              class="btn btn--ghost btn--icon btn--sm"
              onclick={clearSearch}
              aria-label={isEn ? 'Clear search' : 'Bersihkan pencarian'}
              title={isEn ? 'Clear search' : 'Bersihkan pencarian'}
            >
              <i class="ri-close-line" aria-hidden="true"></i>
            </button>
          {/if}
        </form>

        <div class="wm-topbar-actions">
          <button
            type="button"
            class="btn btn--ghost btn--icon btn--sm"
            onclick={() => void wm.refresh()}
            disabled={wm.loadingList || wm.loadingFolders}
            aria-label={isEn ? 'Refresh mailbox' : 'Muat ulang kotak surat'}
            title={isEn ? 'Refresh' : 'Muat ulang'}
          >
            <i class="ri-refresh-line" aria-hidden="true"></i>
          </button>

          <button
            type="button"
            class="btn btn--ghost btn--icon btn--sm"
            onclick={handleToggleTheme}
            aria-label={wm.theme === 'dark'
              ? (isEn ? 'Switch to light theme' : 'Ganti ke tema terang')
              : (isEn ? 'Switch to dark theme' : 'Ganti ke tema gelap')}
            title={wm.theme === 'dark'
              ? (isEn ? 'Light theme' : 'Tema terang')
              : (isEn ? 'Dark theme' : 'Tema gelap')}
          >
            <i class={wm.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'} aria-hidden="true"></i>
          </button>

          <button
            type="button"
            class="wm-avatar-btn"
            onclick={() => wm.openSettings()}
            aria-label={isEn ? 'Open mailbox settings' : 'Buka pengaturan mailbox'}
            title={wm.mailbox?.email ?? ''}
          >
            {userInitials}
          </button>

          <button
            type="button"
            class="btn btn--ghost btn--icon btn--sm"
            onclick={() => void wm.logout()}
            aria-label={isEn ? 'Sign out' : 'Keluar'}
            title={isEn ? 'Sign out' : 'Keluar'}
          >
            <i class="ri-logout-box-r-line" aria-hidden="true"></i>
          </button>
        </div>
      </header>

      <!-- Shell 3-panel penuh -->
      <div class="wm-shell">
        {#if drawerOpen}
          <div class="wm-drawer-scrim" role="presentation" onclick={() => (drawerOpen = false)}></div>
        {/if}

        <!-- Panel kiri: tombol tulis, folder sistem, folder kustom, pengaturan, & kartu kuota -->
        <aside class="wm-sidebar" aria-label={isEn ? 'Folders and account' : 'Daftar folder dan akun'}>
          <div class="wm-sidebar-brand">
            <div class="wm-mailbox-id">
              <span class="wm-mailbox-name">
                {wm.mailbox?.display_name || wm.mailbox?.email || 'Webmail'}
              </span>
              <span class="wm-mailbox-email">{wm.mailbox?.email ?? ''}</span>
            </div>
            <button
              type="button"
              class="wm-lang-btn is-active"
              onclick={() => wm.toggleLang()}
              title={isEn ? 'Switch language' : 'Ganti bahasa'}
            >
              {wm.lang.toUpperCase()}
            </button>
          </div>

          <button
            type="button"
            class="btn btn--primary"
            onclick={() => {
              drawerOpen = false;
              wm.openCompose('new');
            }}
          >
            <i class="ri-edit-box-line" aria-hidden="true"></i>
            <span>{isEn ? 'Compose' : 'Tulis pesan'}</span>
          </button>

          <div class="wm-folder-list" role="navigation" aria-label={isEn ? 'Mail folders' : 'Folder email'}>
            {#if inboxFolder}
              <div class="wm-folder-row">
                <button
                  type="button"
                  class="wm-folder-btn"
                  class:is-active={wm.activeFolder === inboxFolder.name && wm.filterTab !== 'starred'}
                  onclick={() => void selectRealFolder(inboxFolder.name)}
                >
                  <i class="ri-inbox-line" aria-hidden="true"></i>
                  <span class="wm-folder-name">{systemFolderLabel('inbox', inboxFolder.name)}</span>
                  {#if inboxFolder.unseen > 0}
                    <span class="wm-folder-count tabular">{inboxFolder.unseen}</span>
                  {/if}
                </button>
              </div>
            {/if}

            <div class="wm-folder-row">
              <button
                type="button"
                class="wm-folder-btn"
                class:is-active={isStarredSidebarActive}
                onclick={() => void selectStarredView()}
              >
                <i class="ri-star-line" aria-hidden="true"></i>
                <span class="wm-folder-name">{isEn ? 'Starred' : 'Berbintang'}</span>
              </button>
            </div>

            {#each secondarySystemFolders as f (f.name)}
              <div class="wm-folder-row">
                <button
                  type="button"
                  class="wm-folder-btn"
                  class:is-active={wm.activeFolder === f.name}
                  onclick={() => void selectRealFolder(f.name)}
                >
                  <i class={systemFolderIcon(f.role)} aria-hidden="true"></i>
                  <span class="wm-folder-name">{systemFolderLabel(f.role, f.name)}</span>
                  {#if f.unseen > 0}
                    <span class="wm-folder-count tabular">{f.unseen}</span>
                  {/if}
                </button>
              </div>
            {/each}

            <div class="wm-folder-section">
              <div class="wm-folder-head">
                <span>FOLDER</span>
                <button
                  type="button"
                  class="btn btn--ghost btn--icon btn--xs"
                  onclick={() => void handleCreateFolder()}
                  aria-label={isEn ? 'Create folder' : 'Buat folder baru'}
                  title={isEn ? 'Create folder' : 'Buat folder baru'}
                >
                  <i class="ri-add-line" aria-hidden="true"></i>
                </button>
              </div>

              {#if customFolders.length === 0}
                <span class="text-xs text-subtle">
                  {isEn ? 'No custom folders yet.' : 'Belum ada folder tambahan.'}
                </span>
              {:else}
                {#each customFolders as f (f.name)}
                  <div class="wm-folder-row">
                    <button
                      type="button"
                      class="wm-folder-btn"
                      class:is-active={wm.activeFolder === f.name}
                      onclick={() => void selectRealFolder(f.name)}
                    >
                      <i class="ri-folder-3-line" aria-hidden="true"></i>
                      <span class="wm-folder-name">{f.name}</span>
                      {#if f.unseen > 0}
                        <span class="wm-folder-count tabular">{f.unseen}</span>
                      {/if}
                    </button>
                    <button
                      type="button"
                      class="btn btn--ghost btn--icon btn--xs wm-folder-del"
                      onclick={() => void handleDeleteFolder(f.name)}
                      aria-label={isEn ? `Delete folder ${f.name}` : `Hapus folder ${f.name}`}
                      title={isEn ? 'Delete folder' : 'Hapus folder'}
                    >
                      <i class="ri-delete-bin-line" aria-hidden="true"></i>
                    </button>
                  </div>
                {/each}
              {/if}
            </div>
          </div>

          <div class="wm-sidebar-utils">
            <button
              type="button"
              class="wm-folder-btn"
              onclick={() => {
                drawerOpen = false;
                wm.openSettings();
              }}
            >
              <i class="ri-settings-3-line" aria-hidden="true"></i>
              <span class="wm-folder-name">{isEn ? 'Settings' : 'Pengaturan'}</span>
            </button>

            <div class="wm-quota-card">
              <div class="wm-quota-head">
                <span>{isEn ? 'Mailbox quota' : 'Kuota mailbox'}</span>
                {#if wm.quotaBytes > 0}
                  <span class="tabular">{wm.quotaPercent}%</span>
                {/if}
              </div>
              <div
                class="wm-quota-track"
                role="progressbar"
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={wm.quotaBytes > 0 ? Math.round(wm.quotaPercent) : 0}
                aria-label={isEn ? 'Mailbox storage usage' : 'Pemakaian ruang mailbox'}
              >
                <div
                  class="wm-quota-fill"
                  class:is-warning={wm.quotaLevel === 'warning'}
                  class:is-danger={wm.quotaLevel === 'danger'}
                  style="--w: {wm.quotaBytes > 0 ? wm.quotaPercent : 0}%"
                ></div>
              </div>
              <span class="wm-quota-label tabular">{wm.quotaLabel}</span>
            </div>

            <div class="wm-sidebar-foot">
              <span class="wm-live-pill">
                <span
                  class="wm-live-dot"
                  class:is-live={wm.liveStatus === 'live'}
                  class:is-reconnecting={wm.liveStatus === 'reconnecting'}
                  class:is-error={wm.liveStatus === 'error'}
                  aria-hidden="true"
                ></span>
                <span>{liveStatusText}</span>
              </span>
              <span class="text-xs text-subtle tabular">{wm.total}</span>
            </div>
          </div>
        </aside>

        <!-- Panel tengah: judul folder, filter pills, aksi massal, & daftar pesan -->
        <section class="wm-list-pane" aria-label={isEn ? 'Message list' : 'Daftar pesan'}>
          <div class="wm-list-head">
            <div class="wm-list-title-row">
              <h1 class="wm-list-heading">{activeHeading}</h1>
              {#if activeUnreadCount > 0}
                <span class="badge badge--info badge--pill tabular">
                  {activeUnreadCount} {isEn ? 'unread' : 'belum dibaca'}
                </span>
              {/if}
            </div>

            <div class="wm-filter-tabs" role="tablist" aria-label={isEn ? 'Filter messages' : 'Filter pesan'}>
              <button
                type="button"
                role="tab"
                aria-selected={wm.filterTab === 'all'}
                class="wm-filter-chip"
                class:is-active={wm.filterTab === 'all'}
                onclick={() => void wm.setFilterTab('all')}
              >
                {isEn ? 'All' : 'Semua'}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={wm.filterTab === 'unread'}
                class="wm-filter-chip"
                class:is-active={wm.filterTab === 'unread'}
                onclick={() => void wm.setFilterTab('unread')}
              >
                {isEn ? 'Unread' : 'Belum dibaca'}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={wm.filterTab === 'starred'}
                class="wm-filter-chip"
                class:is-active={wm.filterTab === 'starred'}
                onclick={() => void wm.setFilterTab('starred')}
              >
                {isEn ? 'Starred' : 'Berbintang'}
              </button>
            </div>
          </div>

          {#if wm.selectedUids.length > 0}
            <div class="wm-bulk-bar" role="toolbar" aria-label={isEn ? 'Bulk actions' : 'Aksi massal'}>
              <input
                type="checkbox"
                checked={allSelected}
                onchange={() => wm.toggleSelectAll()}
                aria-label={isEn ? 'Select all messages' : 'Pilih semua pesan'}
              />
              <span class="wm-bulk-count tabular">
                {wm.selectedUids.length} {isEn ? 'selected' : 'dipilih'}
              </span>
              <button
                type="button"
                class="btn btn--ghost btn--icon btn--xs"
                onclick={() => void wm.setSeen(wm.selectedUids, true)}
                aria-label={isEn ? 'Mark as read' : 'Tandai sudah dibaca'}
                title={isEn ? 'Mark as read' : 'Tandai sudah dibaca'}
              >
                <i class="ri-mail-open-line" aria-hidden="true"></i>
              </button>
              <button
                type="button"
                class="btn btn--ghost btn--icon btn--xs"
                onclick={() => void wm.setSeen(wm.selectedUids, false)}
                aria-label={isEn ? 'Mark as unread' : 'Tandai belum dibaca'}
                title={isEn ? 'Mark as unread' : 'Tandai belum dibaca'}
              >
                <i class="ri-mail-unread-line" aria-hidden="true"></i>
              </button>
              {#if wm.archiveFolderName && wm.activeFolder !== wm.archiveFolderName}
                <button
                  type="button"
                  class="btn btn--ghost btn--icon btn--xs"
                  onclick={() => void wm.moveUids(wm.selectedUids, wm.archiveFolderName)}
                  aria-label={isEn ? 'Archive selected' : 'Arsipkan terpilih'}
                  title={isEn ? 'Archive' : 'Arsipkan'}
                >
                  <i class="ri-archive-line" aria-hidden="true"></i>
                </button>
              {/if}
              <button
                type="button"
                class="btn btn--ghost btn--icon btn--xs"
                onclick={() => void handleDeleteMessage([...wm.selectedUids])}
                aria-label={isEn ? 'Delete selected' : 'Hapus terpilih'}
                title={isEn ? 'Delete' : 'Hapus'}
              >
                <i class="ri-delete-bin-6-line" aria-hidden="true"></i>
              </button>
              <button
                type="button"
                class="btn btn--ghost btn--icon btn--xs"
                onclick={() => wm.clearSelection()}
                aria-label={isEn ? 'Clear selection' : 'Batal pilih'}
                title={isEn ? 'Clear selection' : 'Batal pilih'}
              >
                <i class="ri-close-line" aria-hidden="true"></i>
              </button>
            </div>
          {/if}

          <div class="wm-list-scroll">
            {#if wm.loadingList && wm.items.length === 0}
              <div class="state state--loading">
                <span class="spinner" aria-hidden="true"></span>
                <p class="state__desc">{isEn ? 'Loading messages…' : 'Memuat daftar pesan…'}</p>
              </div>
            {:else if wm.listError}
              <div class="state state--error">
                <i class="ri-error-warning-line state__icon" aria-hidden="true"></i>
                <p class="state__title">
                  {#if wm.listErrorCode === 'imap_not_installed' || wm.listErrorCode === 'imap_stopped'}
                    {isEn ? 'Mail server is not ready' : 'Layanan Mail Server belum siap'}
                  {:else}
                    {isEn ? 'Failed to load messages' : 'Gagal memuat pesan'}
                  {/if}
                </p>
                <p class="state__desc">{wm.listError}</p>
                <div class="state__actions">
                  <button
                    type="button"
                    class="btn btn--secondary btn--sm"
                    onclick={() => void wm.refresh()}
                  >
                    {isEn ? 'Retry' : 'Coba Lagi'}
                  </button>
                </div>
              </div>
            {:else if wm.items.length === 0}
              <div class="empty-state">
                <i class="ri-mail-open-line state__icon" aria-hidden="true"></i>
                <p class="empty-state__title">{isEn ? 'Folder is empty' : 'Tidak ada pesan'}</p>
                <p class="state__desc">
                  {wm.search || wm.filterTab !== 'all'
                    ? (isEn ? 'No messages match the current filter.' : 'Tidak ada email yang cocok dengan filter saat ini.')
                    : (isEn ? 'No messages in this folder yet.' : 'Belum ada pesan di folder ini.')}
                </p>
              </div>
            {:else}
              {#each wm.items as item (item.uid)}
                {@const sender = senderLabel(item)}
                <div
                  class="wm-msg-row"
                  class:is-unread={!item.seen}
                  class:is-active={wm.activeUid === item.uid}
                >
                  <div class="wm-row-checks">
                    <input
                      type="checkbox"
                      checked={selectedSet.has(item.uid)}
                      onchange={() => wm.toggleSelect(item.uid)}
                      aria-label={isEn
                        ? `Select message ${item.subject || 'without subject'}`
                        : `Pilih pesan ${item.subject || 'tanpa subjek'}`}
                    />
                  </div>

                  <span class="wm-sender-avatar" class:is-accent={!item.seen} aria-hidden="true">
                    {getInitials(sender)}
                  </span>

                  <button type="button" class="wm-row-main" onclick={() => void wm.openMessage(item.uid)}>
                    <span class="wm-msg-sender-line">
                      {#if !item.seen}
                        <span class="wm-unread-dot" aria-label={isEn ? 'Unread' : 'Belum dibaca'}></span>
                      {/if}
                      <span class="wm-msg-sender">{sender}</span>
                    </span>
                    <span class="wm-msg-subject-line">
                      <span class="wm-msg-subject">{item.subject || (isEn ? '(No subject)' : '(Tanpa subjek)')}</span>
                    </span>
                    <span class="wm-msg-sub-meta">
                      {#if item.answered}
                        <i class="ri-reply-line" title={isEn ? 'Replied' : 'Sudah dibalas'} aria-hidden="true"></i>
                      {/if}
                      {#if item.has_attachment}
                        <i class="ri-attachment-2" title={isEn ? 'Has attachment' : 'Ada lampiran'} aria-hidden="true"></i>
                      {/if}
                      <span class="tabular">{formatBytes(item.size)}</span>
                    </span>
                  </button>

                  <div class="wm-msg-meta">
                    <span class="tabular">{item.date ? formatRelative(item.date) : ''}</span>
                    <button
                      type="button"
                      class="wm-star-btn"
                      class:is-starred={item.flagged}
                      onclick={() => void wm.toggleFlagged(item.uid)}
                      aria-label={item.flagged
                        ? (isEn ? 'Remove star' : 'Hapus bintang')
                        : (isEn ? 'Add star' : 'Beri bintang')}
                      title={item.flagged
                        ? (isEn ? 'Remove star' : 'Hapus bintang')
                        : (isEn ? 'Add star' : 'Beri bintang')}
                    >
                      <i class={item.flagged ? 'ri-star-fill' : 'ri-star-line'} aria-hidden="true"></i>
                    </button>
                  </div>
                </div>
              {/each}

              {#if wm.nextCursor > 0}
                <div class="wm-list-foot">
                  <button
                    type="button"
                    class="btn btn--secondary btn--sm"
                    onclick={() => void wm.loadMessages(false)}
                    disabled={wm.loadingMore}
                  >
                    {#if wm.loadingMore}
                      <span class="spinner" aria-hidden="true"></span>
                      <span>{isEn ? 'Loading…' : 'Memuat…'}</span>
                    {:else}
                      <span>{isEn ? 'Load more' : 'Muat lebih banyak'}</span>
                    {/if}
                  </button>
                </div>
              {/if}
            {/if}
          </div>
        </section>

        <!-- Panel kanan: pembaca pesan dengan iframe sandbox MailFrame -->
        <section class="wm-reader-pane" aria-label={isEn ? 'Message reader' : 'Pembaca pesan'}>
          {#if wm.loadingMessage && !activeMsg}
            <div class="wm-reader-empty">
              <span class="spinner" aria-label={isEn ? 'Loading message' : 'Memuat isi pesan'}></span>
            </div>
          {:else if wm.messageError}
            <div class="wm-reader-empty">
              <div class="state state--error">
                <i class="ri-error-warning-line state__icon" aria-hidden="true"></i>
                <p class="state__title">{isEn ? 'Unable to open message' : 'Tidak dapat membuka pesan'}</p>
                <p class="state__desc">{wm.messageError}</p>
                <div class="state__actions">
                  <button
                    type="button"
                    class="btn btn--secondary btn--sm wm-back-btn"
                    onclick={() => wm.closeMessage()}
                  >
                    {isEn ? 'Back to list' : 'Kembali ke daftar'}
                  </button>
                </div>
              </div>
            </div>
          {:else if !activeMsg}
            <div class="wm-reader-empty">
              <div class="empty-state">
                <i class="ri-mail-line state__icon" aria-hidden="true"></i>
                <p class="empty-state__title">
                  {isEn ? 'Select a message to read' : 'Pilih pesan untuk dibaca'}
                </p>
                <p class="state__desc">
                  {isEn
                    ? 'Stay fast with keyboard shortcuts while reading your inbox.'
                    : 'Gunakan pintasan keyboard agar navigasi kotak masuk lebih cepat.'}
                </p>
                <div class="wm-kbd-hints">
                  <span class="wm-kbd-hint"><kbd>c</kbd> {isEn ? 'compose' : 'tulis'}</span>
                  <span class="wm-kbd-hint"><kbd>/</kbd> {isEn ? 'search' : 'cari'}</span>
                  <span class="wm-kbd-hint"><kbd>j</kbd>/<kbd>k</kbd> {isEn ? 'next/prev' : 'berikut/sebelum'}</span>
                </div>
              </div>
            </div>
          {:else}
            <div class="wm-reader-toolbar" role="toolbar" aria-label={isEn ? 'Message actions' : 'Aksi pesan'}>
              <button
                type="button"
                class="btn btn--ghost btn--icon btn--sm wm-back-btn"
                onclick={() => wm.closeMessage()}
                aria-label={isEn ? 'Back to message list' : 'Kembali ke daftar pesan'}
                title={isEn ? 'Back' : 'Kembali'}
              >
                <i class="ri-arrow-left-line" aria-hidden="true"></i>
              </button>

              {#if activeMsg.draft || wm.activeFolder === wm.draftsFolderName}
                <button
                  type="button"
                  class="btn btn--primary btn--sm"
                  onclick={() => wm.openCompose('draft', activeMsg)}
                >
                  <i class="ri-edit-line" aria-hidden="true"></i>
                  <span>{isEn ? 'Continue Draft' : 'Lanjutkan Draf'}</span>
                </button>
              {:else}
                <button
                  type="button"
                  class="btn btn--secondary btn--sm"
                  onclick={() => wm.openCompose('reply', activeMsg)}
                >
                  <i class="ri-reply-line" aria-hidden="true"></i>
                  <span>{isEn ? 'Reply' : 'Balas'}</span>
                </button>
                <button
                  type="button"
                  class="btn btn--ghost btn--sm"
                  onclick={() => wm.openCompose('reply-all', activeMsg)}
                >
                  <i class="ri-reply-all-line" aria-hidden="true"></i>
                  <span>{isEn ? 'Reply All' : 'Balas Semua'}</span>
                </button>
                <button
                  type="button"
                  class="btn btn--ghost btn--sm"
                  onclick={() => wm.openCompose('forward', activeMsg)}
                >
                  <i class="ri-share-forward-line" aria-hidden="true"></i>
                  <span>{isEn ? 'Forward' : 'Teruskan'}</span>
                </button>
              {/if}

              <button
                type="button"
                class="btn btn--ghost btn--icon btn--sm"
                onclick={() => void wm.setSeen([activeMsg.uid], !activeMsg.seen)}
                aria-label={activeMsg.seen
                  ? (isEn ? 'Mark as unread' : 'Tandai belum dibaca')
                  : (isEn ? 'Mark as read' : 'Tandai sudah dibaca')}
                title={activeMsg.seen
                  ? (isEn ? 'Mark as unread' : 'Tandai belum dibaca')
                  : (isEn ? 'Mark as read' : 'Tandai sudah dibaca')}
              >
                <i class={activeMsg.seen ? 'ri-mail-unread-line' : 'ri-mail-open-line'} aria-hidden="true"></i>
              </button>

              <button
                type="button"
                class="btn btn--ghost btn--icon btn--sm"
                onclick={() => void wm.toggleFlagged(activeMsg.uid)}
                aria-label={activeMsg.flagged
                  ? (isEn ? 'Remove star' : 'Hapus bintang')
                  : (isEn ? 'Add star' : 'Beri bintang')}
                title={activeMsg.flagged
                  ? (isEn ? 'Remove star' : 'Hapus bintang')
                  : (isEn ? 'Add star' : 'Beri bintang')}
              >
                <i class={activeMsg.flagged ? 'ri-star-fill' : 'ri-star-line'} aria-hidden="true"></i>
              </button>

              {#if selectableFolders.length > 0}
                <select
                  class="select wm-move-select"
                  aria-label={isEn ? 'Move to folder' : 'Pindah ke folder'}
                  onchange={handleMoveSelect}
                >
                  <option value="">{isEn ? 'Move to…' : 'Pindah folder…'}</option>
                  {#each selectableFolders as f (f.name)}
                    <option value={f.name}>{f.role ? systemFolderLabel(f.role, f.name) : f.name}</option>
                  {/each}
                </select>
              {/if}

              <button
                type="button"
                class="btn btn--ghost btn--icon btn--sm"
                onclick={() => void handleDeleteMessage([activeMsg.uid])}
                aria-label={isEn ? 'Delete message' : 'Hapus pesan'}
                title={isEn ? 'Delete' : 'Hapus'}
              >
                <i class="ri-delete-bin-6-line" aria-hidden="true"></i>
              </button>

              <span class="wm-toolbar-spacer"></span>

              {#if activeMsg.html}
                <button
                  type="button"
                  class="btn btn--ghost btn--icon btn--sm"
                  onclick={() => (lightPaper = !lightPaper)}
                  aria-label={lightPaper
                    ? (isEn ? 'Follow active theme paper' : 'Gunakan kertas ikuti tema')
                    : (isEn ? 'Use light reading paper' : 'Gunakan kertas terang')}
                  title={lightPaper
                    ? (isEn ? 'Theme paper' : 'Kertas tema')
                    : (isEn ? 'Light paper' : 'Kertas terang')}
                >
                  <i class={lightPaper ? 'ri-moon-line' : 'ri-sun-line'} aria-hidden="true"></i>
                </button>
                <button
                  type="button"
                  class="btn btn--ghost btn--xs"
                  onclick={() => (forcePlain = !forcePlain)}
                >
                  {forcePlain ? 'HTML' : (isEn ? 'Plain text' : 'Teks polos')}
                </button>
              {/if}
            </div>

            <header class="wm-reader-head">
              <h2 class="wm-reader-subject">{activeMsg.subject || (isEn ? '(No subject)' : '(Tanpa subjek)')}</h2>
              <div class="wm-reader-meta">
                <div class="wm-reader-sender-row">
                  <span class="wm-sender-avatar is-accent" aria-hidden="true">
                    {getInitials(senderLabel(activeMsg))}
                  </span>
                  <div class="wm-reader-addrs">
                    <strong>{formatAddressList(activeMsg.from) || (isEn ? '(No sender)' : '(Tanpa pengirim)')}</strong>
                    <span>
                      {isEn ? 'To' : 'Kepada'}: {formatAddressList(activeMsg.to) || '-'}
                      {#if activeMsg.cc.length > 0}
                        {' · '}Cc: {formatAddressList(activeMsg.cc)}
                      {/if}
                    </span>
                  </div>
                </div>
                <span class="tabular">{activeMsg.date ? formatDateTime(activeMsg.date) : ''}</span>
              </div>
            </header>

            {#if showImageBanner}
              <div class="alert alert--info wm-reader-banner" role="status">
                <span>
                  {isEn
                    ? `${activeMsg.remote_blocked} external image(s) blocked for your privacy.`
                    : `Gambar eksternal diblokir (${activeMsg.remote_blocked}) untuk melindungi privasi Anda.`}
                </span>
                <button
                  type="button"
                  class="btn btn--secondary btn--xs"
                  onclick={() => void wm.openMessage(activeMsg.uid, { loadImages: true, markSeen: false })}
                >
                  {isEn ? 'Show images' : 'Tampilkan gambar'}
                </button>
              </div>
            {/if}

            {#if visibleAttachments.length > 0}
              <div class="wm-attachments-bar" aria-label={isEn ? 'Attachments' : 'Daftar lampiran'}>
                {#each visibleAttachments as att (att.part_id)}
                  {@const dlUrl = webmailAttachmentUrl(activeMsg.uid, att.part_id, wm.activeFolder, false)}
                  <a class="wm-att-chip" href={dlUrl} download={att.filename}>
                    <i class="ri-attachment-2" aria-hidden="true"></i>
                    <span>{att.filename}</span>
                    <span class="text-muted tabular">({formatBytes(att.size)})</span>
                  </a>
                  {#if isSafeRaster(att.content_type)}
                    <a
                      class="btn btn--ghost btn--icon btn--xs"
                      href={webmailAttachmentUrl(activeMsg.uid, att.part_id, wm.activeFolder, true)}
                      target="_blank"
                      rel="noopener noreferrer"
                      aria-label={isEn ? `Preview ${att.filename}` : `Pratinjau ${att.filename}`}
                      title={isEn ? 'Preview image' : 'Pratinjau gambar'}
                    >
                      <i class="ri-eye-line" aria-hidden="true"></i>
                    </a>
                  {/if}
                {/each}
              </div>
            {/if}

            <div class="wm-reader-body">
              {#if activeMsg.html && !forcePlain}
                <WebmailFrame html={activeMsg.html} {lightPaper} theme={wm.theme} proxyPath="/webmail/api/img" />
              {:else}
                <pre class="wm-plain-body">{#each plainSegments as seg}{#if seg.kind === 'link'}<a href={seg.href} target="_blank" rel="noopener noreferrer">{seg.text}</a>{:else}{seg.text}{/if}{/each}{#if activeMsg.text_truncated}

{isEn ? '[Message truncated because it exceeds 1 MB]' : '[Isi pesan dipotong karena melebihi 1 MB]'}{/if}</pre>
              {/if}
            </div>
          {/if}
        </section>
      </div>
    </div>

    <WebmailComposeModal {wm} />
    <WebmailSettingsModal {wm} />
  {/if}

  <ToastHost />
  <ConfirmHost />
</div>
