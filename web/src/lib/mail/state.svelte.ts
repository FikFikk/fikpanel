// State store terpusat halaman Webmail berbasis Svelte 5 runes:
// - $state.raw untuk daftar pesan besar agar nol overhead deep-proxy
// - Optimistic UI untuk aksi flag/pindah/hapus dengan rollback otomatis bila gagal
// - AbortController terpisah untuk folder, list, refresh head, buka pesan, dan prefetch
// - Cache LRU pesan di memori (tidak pernah ditulis ke localStorage/sessionStorage)
// - Koneksi SSE otomatis per akun aktif untuk pembaruan realtime
import { toast } from '../stores/toast.svelte';
import { mailApi } from './client';
import type {
  MailAccount,
  MailEnvelope,
  MailFolder,
  MailLiveStatus,
  MailMessage,
} from './types';

// Hanya ID akun terakhir (non-sensitif) yang disimpan di sessionStorage
const LAST_ACCOUNT_KEY = 'fikpanel:mail:lastAccount';
const MAX_CLIENT_CACHE = 40;

type MailFlagPatch = Partial<Pick<MailMessage, 'seen' | 'flagged'>>;

function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError';
}

function errMsg(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function readLastAccountId(): number {
  try {
    return Number(sessionStorage.getItem(LAST_ACCOUNT_KEY) || '0');
  } catch {
    return 0;
  }
}

function writeLastAccountId(accountId: number) {
  try {
    sessionStorage.setItem(LAST_ACCOUNT_KEY, String(accountId));
  } catch {
    // Abaikan bila penyimpanan sesi diblokir oleh kebijakan browser
  }
}

function clearLastAccountId() {
  try {
    sessionStorage.removeItem(LAST_ACCOUNT_KEY);
  } catch {
    // Abaikan bila penyimpanan sesi diblokir oleh kebijakan browser
  }
}

export class MailState {
  // Akun & folder
  accounts = $state.raw<MailAccount[]>([]);
  activeAccountId = $state<number | null>(null);
  folders = $state.raw<MailFolder[]>([]);
  activeFolder = $state('INBOX');

  // Daftar pesan & filter
  items = $state.raw<MailEnvelope[]>([]);
  total = $state(0);
  nextCursor = $state(0);
  search = $state('');
  deepSearch = $state(false);
  unreadOnly = $state(false);

  // Seleksi & pembaca
  selectedUids = $state<number[]>([]);
  activeUid = $state<number | null>(null);
  activeMessage = $state<MailMessage | null>(null);
  remoteImagesLoaded = $state(false);

  // Status proses & koneksi realtime
  booting = $state(true);
  loadingFolders = $state(false);
  loadingList = $state(false);
  loadingMore = $state(false);
  loadingMessage = $state(false);
  listError = $state('');
  messageError = $state('');
  liveStatus = $state<MailLiveStatus>('idle');

  // Turunan
  activeAccount = $derived(this.accounts.find((a) => a.id === this.activeAccountId) ?? null);
  currentFolderMeta = $derived(this.folders.find((f) => f.name === this.activeFolder) ?? null);
  archiveFolderName = $derived(this.folders.find((f) => f.role === 'archive' && !f.no_select)?.name ?? '');
  trashFolderName = $derived(this.folders.find((f) => f.role === 'trash' && !f.no_select)?.name ?? '');
  draftsFolderName = $derived(this.folders.find((f) => f.role === 'drafts' && !f.no_select)?.name ?? '');

  // Cache pesan klien (LRU ringan di memori) dan pengendali request paralel
  private msgCache = new Map<string, MailMessage>();
  private foldersCtl: AbortController | null = null;
  private listCtl: AbortController | null = null;
  private headCtl: AbortController | null = null;
  private openCtl: AbortController | null = null;
  private prefetchTimer: ReturnType<typeof setTimeout> | undefined;
  private prefetchCtl: AbortController | null = null;
  private es: EventSource | null = null;
  private destroyed = false;
  private listVersion = 0;
  private pendingMutations = 0;
  private pendingHeadRefresh = false;

  private cacheKey(accountId: number, folder: string, uid: number, withImages: boolean): string {
    return `${accountId}|${folder}|${uid}|${withImages ? '1' : '0'}`;
  }

  private putCache(key: string, msg: MailMessage) {
    if (this.msgCache.has(key)) this.msgCache.delete(key);
    this.msgCache.set(key, msg);
    if (this.msgCache.size > MAX_CLIENT_CACHE) {
      const oldest = this.msgCache.keys().next().value;
      if (oldest) this.msgCache.delete(oldest);
    }
  }

  private clearAccountCache(accountId: number) {
    const prefix = `${accountId}|`;
    for (const k of this.msgCache.keys()) {
      if (k.startsWith(prefix)) this.msgCache.delete(k);
    }
  }

  private pruneAccountCaches(validIds: Set<number>) {
    for (const k of this.msgCache.keys()) {
      const sep = k.indexOf('|');
      const accId = Number(sep >= 0 ? k.slice(0, sep) : k);
      if (!validIds.has(accId)) this.msgCache.delete(k);
    }
  }

  private deleteMessageCache(accountId: number, folder: string, uids: number[]) {
    for (const uid of uids) {
      this.msgCache.delete(this.cacheKey(accountId, folder, uid, false));
      this.msgCache.delete(this.cacheKey(accountId, folder, uid, true));
    }
  }

  // Perbarui flag pada semua varian cache (tanpa/dengan gambar) dan simpan nilai field sebelumnya untuk rollback
  private patchMessageCache(
    accountId: number,
    folder: string,
    uids: number[],
    patch: MailFlagPatch,
  ): Array<[string, MailFlagPatch]> {
    const snapshots: Array<[string, MailFlagPatch]> = [];
    for (const uid of uids) {
      for (const withImages of [false, true]) {
        const key = this.cacheKey(accountId, folder, uid, withImages);
        const existing = this.msgCache.get(key);
        if (!existing) continue;
        const prevPatch: MailFlagPatch = {};
        if (patch.seen !== undefined) prevPatch.seen = existing.seen;
        if (patch.flagged !== undefined) prevPatch.flagged = existing.flagged;
        snapshots.push([key, prevPatch]);
        this.msgCache.set(key, { ...existing, ...patch });
      }
    }
    return snapshots;
  }

  private restoreCacheEntries(entries: Array<[string, MailFlagPatch]>) {
    // Gabungkan kembali hanya field yang diubah agar mutasi konkuren pada field lain tidak tertimpa
    for (const [key, prevPatch] of entries) {
      const current = this.msgCache.get(key);
      if (!current) continue;
      this.msgCache.set(key, { ...current, ...prevPatch });
    }
  }

  private endMutation() {
    this.pendingMutations = Math.max(0, this.pendingMutations - 1);
    if (this.pendingMutations === 0 && this.pendingHeadRefresh) {
      this.pendingHeadRefresh = false;
      if (
        !this.destroyed &&
        this.activeFolder.toUpperCase() === 'INBOX' &&
        !this.search.trim() &&
        !this.loadingList &&
        !this.loadingMore
      ) {
        void this.refreshHead();
      }
    }
  }

  private cancelPrefetch() {
    clearTimeout(this.prefetchTimer);
    this.prefetchTimer = undefined;
    this.prefetchCtl?.abort();
    this.prefetchCtl = null;
  }

  private abortPendingRequests() {
    this.foldersCtl?.abort();
    this.foldersCtl = null;
    this.listCtl?.abort();
    this.listCtl = null;
    this.headCtl?.abort();
    this.headCtl = null;
    this.openCtl?.abort();
    this.openCtl = null;
    this.cancelPrefetch();
  }

  // Inisialisasi saat halaman dibuka
  async init() {
    this.booting = true;
    try {
      const res = await mailApi.listAccounts();
      if (this.destroyed) return;
      this.accounts = res.accounts ?? [];
      if (this.accounts.length === 0) {
        this.activeAccountId = null;
        clearLastAccountId();
        return;
      }
      const saved = readLastAccountId();
      const target = this.accounts.find((a) => a.id === saved) ?? this.accounts[0];
      await this.selectAccount(target.id);
    } catch (err) {
      if (!isAbortError(err)) toast.error(errMsg(err, 'Gagal memuat daftar akun email'));
    } finally {
      this.booting = false;
    }
  }

  // Bersihkan seluruh koneksi, request aktif, cache, dan timer saat meninggalkan halaman
  destroy() {
    this.destroyed = true;
    this.pendingHeadRefresh = false;
    this.abortPendingRequests();
    this.disconnectEvents();
    this.msgCache.clear();
  }

  async reloadAccounts(preferId?: number) {
    const res = await mailApi.listAccounts();
    if (this.destroyed) return;
    this.accounts = res.accounts ?? [];
    this.pruneAccountCaches(new Set(this.accounts.map((a) => a.id)));
    if (this.accounts.length === 0) {
      this.abortPendingRequests();
      this.disconnectEvents();
      this.msgCache.clear();
      clearLastAccountId();
      this.activeAccountId = null;
      this.folders = [];
      this.items = [];
      this.total = 0;
      this.nextCursor = 0;
      this.selectedUids = [];
      this.activeUid = null;
      this.activeMessage = null;
      this.remoteImagesLoaded = false;
      this.listError = '';
      this.messageError = '';
      this.loadingFolders = false;
      this.loadingList = false;
      this.loadingMore = false;
      this.loadingMessage = false;
      return;
    }
    const want = preferId ?? this.activeAccountId;
    const match = this.accounts.find((a) => a.id === want) ?? this.accounts[0];
    this.clearAccountCache(match.id);
    // Paksa muat ulang agar perubahan konfigurasi/kredensial akun aktif ikut berlaku
    await this.selectAccount(match.id, true);
  }

  async selectAccount(accountId: number, force = false) {
    if (this.destroyed) return;
    if (!force && this.activeAccountId === accountId && this.folders.length > 0) return;

    const prevId = this.activeAccountId;
    this.listVersion++;
    this.pendingHeadRefresh = false;
    this.abortPendingRequests();
    this.disconnectEvents();
    if (prevId !== null && prevId !== accountId) {
      this.clearAccountCache(prevId);
    }

    this.activeAccountId = accountId;
    writeLastAccountId(accountId);
    this.activeFolder = 'INBOX';
    this.search = '';
    this.deepSearch = false;
    this.unreadOnly = false;
    this.selectedUids = [];
    this.activeUid = null;
    this.activeMessage = null;
    this.remoteImagesLoaded = false;
    this.items = [];
    this.total = 0;
    this.nextCursor = 0;
    this.folders = [];
    this.listError = '';
    this.messageError = '';
    this.loadingFolders = false;
    this.loadingList = false;
    this.loadingMore = false;
    this.loadingMessage = false;

    this.connectEvents(accountId);
    await Promise.all([this.loadFolders(), this.loadMessages(true)]);
  }

  async loadFolders() {
    const id = this.activeAccountId;
    if (!id || this.destroyed) return;

    this.foldersCtl?.abort();
    const ctl = new AbortController();
    this.foldersCtl = ctl;
    this.loadingFolders = true;

    try {
      const res = await mailApi.listFolders(id, ctl.signal);
      if (this.destroyed || ctl.signal.aborted || this.activeAccountId !== id) return;
      this.folders = res.folders ?? [];
      if (this.folders.length > 0 && !this.folders.some((f) => f.name === this.activeFolder)) {
        const inbox = this.folders.find((f) => f.role === 'inbox' && !f.no_select)
          ?? this.folders.find((f) => !f.no_select);
        if (inbox && inbox.name !== this.activeFolder) {
          this.activeFolder = inbox.name;
          this.selectedUids = [];
          this.items = [];
          this.total = 0;
          this.nextCursor = 0;
          this.listError = '';
          this.openCtl?.abort();
          this.openCtl = null;
          this.cancelPrefetch();
          this.activeUid = null;
          this.activeMessage = null;
          this.messageError = '';
          this.remoteImagesLoaded = false;
          this.loadingMessage = false;
          void this.loadMessages(true);
        }
      }
    } catch (err) {
      if (!isAbortError(err) && !this.destroyed && this.activeAccountId === id) {
        toast.error(errMsg(err, 'Gagal memuat daftar folder'));
      }
    } finally {
      if (this.foldersCtl === ctl) {
        this.loadingFolders = false;
        this.foldersCtl = null;
      }
    }
  }

  async selectFolder(folder: string) {
    if (folder === this.activeFolder && !this.listError) return;
    this.listVersion++;
    this.pendingHeadRefresh = false;
    this.headCtl?.abort();
    this.headCtl = null;
    this.openCtl?.abort();
    this.openCtl = null;
    this.cancelPrefetch();

    this.activeFolder = folder;
    this.selectedUids = [];
    this.activeUid = null;
    this.activeMessage = null;
    this.remoteImagesLoaded = false;
    this.items = [];
    this.total = 0;
    this.nextCursor = 0;
    this.listError = '';
    this.messageError = '';
    this.loadingMessage = false;
    await this.loadMessages(true);
  }

  async applyFilter(opts: { search?: string; deep?: boolean; unreadOnly?: boolean }) {
    this.listVersion++;
    if (opts.search !== undefined) this.search = opts.search;
    if (opts.deep !== undefined) this.deepSearch = opts.deep;
    if (opts.unreadOnly !== undefined) this.unreadOnly = opts.unreadOnly;
    if (this.search.trim()) this.pendingHeadRefresh = false;
    this.nextCursor = 0;
    this.selectedUids = [];
    await this.loadMessages(true);
  }

  async loadMessages(reset: boolean) {
    const id = this.activeAccountId;
    if (!id || this.destroyed) return;
    if (!reset && (this.loadingList || this.loadingMore || this.nextCursor === 0)) return;

    this.headCtl?.abort();
    this.headCtl = null;
    this.listCtl?.abort();
    const ctl = new AbortController();
    this.listCtl = ctl;
    const folder = this.activeFolder;

    if (reset) {
      this.listVersion++;
      this.loadingList = true;
      this.loadingMore = false;
      this.listError = '';
    } else {
      this.loadingMore = true;
    }

    try {
      const page = await mailApi.listMessages(
        id,
        {
          folder,
          before: reset ? 0 : this.nextCursor,
          limit: 50,
          q: this.search.trim() || undefined,
          deep: this.deepSearch,
          unread: this.unreadOnly,
        },
        ctl.signal,
      );
      if (this.destroyed || ctl.signal.aborted || this.activeAccountId !== id || this.activeFolder !== folder) return;
      this.total = page.total;
      this.nextCursor = page.next_cursor;
      if (reset) {
        this.items = page.items ?? [];
      } else {
        // Deduplikasi UID saat halaman berikutnya digabungkan
        const seen = new Set(this.items.map((x) => x.uid));
        const merged = [...this.items];
        for (const it of page.items ?? []) {
          if (!seen.has(it.uid)) merged.push(it);
        }
        this.items = merged;
      }
    } catch (err) {
      if (isAbortError(err) || this.destroyed || this.activeAccountId !== id || this.activeFolder !== folder) return;
      const msg = errMsg(err, 'Gagal memuat daftar pesan');
      this.listError = msg;
      if (!reset) toast.error(msg);
    } finally {
      if (this.listCtl === ctl) {
        this.loadingList = false;
        this.loadingMore = false;
        this.listCtl = null;
      }
    }
  }

  async refresh() {
    await Promise.all([this.loadFolders(), this.loadMessages(true)]);
  }

  async openMessage(uid: number, opts?: { loadImages?: boolean; markSeen?: boolean }) {
    const id = this.activeAccountId;
    if (!id || this.destroyed) return;
    const folder = this.activeFolder;
    const wantImages = opts?.loadImages ?? (this.activeAccount?.remote_images === 'always');
    const wantSeen = opts?.markSeen ?? true;

    // Batalkan request pesan/prefetch sebelumnya lebih awal agar cache hit tidak tertimpa respons lama
    this.openCtl?.abort();
    this.openCtl = null;
    this.cancelPrefetch();

    this.activeUid = uid;
    this.remoteImagesLoaded = wantImages;
    this.messageError = '';

    // Tampilkan instan dari cache bila ada setelah diselaraskan dengan flag baris daftar terbaru
    const key = this.cacheKey(id, folder, uid, wantImages);
    const cached = this.msgCache.get(key);
    if (cached) {
      const row = this.items.find((x) => x.uid === uid);
      const reconciled: MailMessage = row
        ? { ...cached, seen: row.seen, flagged: row.flagged }
        : cached;
      this.putCache(key, reconciled);
      this.loadingMessage = false;
      if (wantSeen && !reconciled.seen) {
        const prevCache = this.patchMessageCache(id, folder, [uid], { seen: true });
        this.activeMessage = { ...reconciled, seen: true };
        this.markLocalSeen([uid], true);
        void mailApi.setFlags(id, folder, [uid], ['seen'], []).catch(() => {
          this.restoreCacheEntries(prevCache);
          if (!this.destroyed && this.activeAccountId === id && this.activeFolder === folder) {
            this.markLocalSeen([uid], false);
          }
        });
      } else {
        this.activeMessage = reconciled;
      }
      this.schedulePrefetch(uid);
      return;
    }

    const ctl = new AbortController();
    this.openCtl = ctl;
    this.loadingMessage = true;

    try {
      const msg = await mailApi.getMessage(id, uid, { folder, seen: wantSeen, images: wantImages }, ctl.signal);
      if (this.destroyed || ctl.signal.aborted || this.activeAccountId !== id || this.activeFolder !== folder) return;
      // Selaraskan status flag dengan baris terbaru bila pengguna mengubah flag saat request berlangsung
      const row = this.items.find((x) => x.uid === uid);
      const synced: MailMessage = {
        ...msg,
        seen: wantSeen ? true : (row ? row.seen : msg.seen),
        flagged: row ? row.flagged : msg.flagged,
      };
      this.putCache(key, synced);
      if (wantSeen) {
        this.patchMessageCache(id, folder, [uid], { seen: true });
        this.markLocalSeen([uid], true);
      }
      this.activeMessage = synced;
      this.schedulePrefetch(uid);
    } catch (err) {
      if (isAbortError(err) || this.destroyed || this.activeAccountId !== id || this.activeFolder !== folder) return;
      if (this.activeUid === uid) {
        this.activeMessage = null;
        this.messageError = errMsg(err, 'Gagal membuka isi email');
      }
    } finally {
      if (this.openCtl === ctl) {
        this.loadingMessage = false;
        this.openCtl = null;
      }
    }
  }

  // Prefetch pesan berikutnya di latar belakang tanpa mengubah status baca
  private schedulePrefetch(currentUid: number) {
    this.cancelPrefetch();
    const id = this.activeAccountId;
    if (!id || this.destroyed) return;
    const idx = this.items.findIndex((x) => x.uid === currentUid);
    const neighbor = idx >= 0 ? this.items[idx + 1] : undefined;
    if (!neighbor) return;

    const folder = this.activeFolder;
    const wantImages = this.activeAccount?.remote_images === 'always';
    const key = this.cacheKey(id, folder, neighbor.uid, wantImages);
    if (this.msgCache.has(key)) return;

    this.prefetchTimer = setTimeout(() => {
      if (this.destroyed || this.activeAccountId !== id || this.activeFolder !== folder) return;
      const ctl = new AbortController();
      this.prefetchCtl = ctl;
      mailApi
        .getMessage(id, neighbor.uid, { folder, seen: false, images: wantImages }, ctl.signal)
        .then((msg) => {
          if (this.destroyed || ctl.signal.aborted || this.activeAccountId !== id || this.activeFolder !== folder) return;
          this.putCache(key, msg);
        })
        .catch(() => {
          // Kegagalan prefetch latar belakang diabaikan
        })
        .finally(() => {
          if (this.prefetchCtl === ctl) this.prefetchCtl = null;
        });
    }, 150);
  }

  closeMessage() {
    this.openCtl?.abort();
    this.openCtl = null;
    this.cancelPrefetch();
    this.loadingMessage = false;
    this.remoteImagesLoaded = false;
    this.activeUid = null;
    this.activeMessage = null;
    this.messageError = '';
  }

  openRelative(delta: 1 | -1) {
    if (this.items.length === 0) return;
    if (this.activeUid === null) {
      void this.openMessage(this.items[0].uid);
      return;
    }
    const idx = this.items.findIndex((x) => x.uid === this.activeUid);
    const nextIdx = Math.max(0, Math.min(this.items.length - 1, idx + delta));
    if (nextIdx !== idx && this.items[nextIdx]) {
      void this.openMessage(this.items[nextIdx].uid);
    }
  }

  // Seleksi massal
  toggleSelect(uid: number) {
    if (this.selectedUids.includes(uid)) {
      this.selectedUids = this.selectedUids.filter((u) => u !== uid);
    } else {
      this.selectedUids = [...this.selectedUids, uid];
    }
  }

  toggleSelectAll() {
    if (this.selectedUids.length === this.items.length && this.items.length > 0) {
      this.selectedUids = [];
    } else {
      this.selectedUids = this.items.map((x) => x.uid);
    }
  }

  clearSelection() {
    this.selectedUids = [];
  }

  private markLocalSeen(uids: number[], seen: boolean) {
    const set = new Set(uids);
    let deltaUnseen = 0;
    this.items = this.items.map((it) => {
      if (!set.has(it.uid) || it.seen === seen) return it;
      deltaUnseen += seen ? -1 : 1;
      return { ...it, seen };
    });
    if (this.activeMessage && set.has(this.activeMessage.uid) && this.activeMessage.seen !== seen) {
      this.activeMessage = { ...this.activeMessage, seen };
    }
    if (deltaUnseen !== 0) {
      this.folders = this.folders.map((f) =>
        f.name === this.activeFolder ? { ...f, unseen: Math.max(0, f.unseen + deltaUnseen) } : f,
      );
    }
  }

  // Terapkan rollback flag seen per UID tanpa menimpa perubahan konkuren pada baris lain
  private revertLocalSeen(prevSeenByUid: Map<number, boolean>, folder: string) {
    let deltaUnseen = 0;
    this.items = this.items.map((it) => {
      const prev = prevSeenByUid.get(it.uid);
      if (prev === undefined || it.seen === prev) return it;
      deltaUnseen += prev ? -1 : 1;
      return { ...it, seen: prev };
    });
    if (this.activeMessage) {
      const prev = prevSeenByUid.get(this.activeMessage.uid);
      if (prev !== undefined && this.activeMessage.seen !== prev) {
        this.activeMessage = { ...this.activeMessage, seen: prev };
      }
    }
    if (deltaUnseen !== 0) {
      this.folders = this.folders.map((f) =>
        f.name === folder ? { ...f, unseen: Math.max(0, f.unseen + deltaUnseen) } : f,
      );
    }
  }

  // Aksi flag optimistik + rollback
  async setSeen(uids: number[], seen: boolean) {
    const id = this.activeAccountId;
    const uniqueUids = [...new Set(uids)];
    if (!id || uniqueUids.length === 0) return;
    const folder = this.activeFolder;
    const set = new Set(uniqueUids);

    const prevSeenByUid = new Map<number, boolean>();
    for (const it of this.items) {
      if (set.has(it.uid)) prevSeenByUid.set(it.uid, it.seen);
    }
    if (this.activeMessage && set.has(this.activeMessage.uid)) {
      prevSeenByUid.set(this.activeMessage.uid, this.activeMessage.seen);
    }

    const prevCache = this.patchMessageCache(id, folder, uniqueUids, { seen });
    this.markLocalSeen(uniqueUids, seen);
    this.pendingMutations++;
    try {
      await mailApi.setFlags(id, folder, uniqueUids, seen ? ['seen'] : [], seen ? [] : ['seen']);
    } catch (err) {
      this.restoreCacheEntries(prevCache);
      if (!this.destroyed && this.activeAccountId === id && this.activeFolder === folder) {
        this.revertLocalSeen(prevSeenByUid, folder);
      }
      if (!this.destroyed) toast.error(errMsg(err, 'Gagal memperbarui status baca'));
    } finally {
      this.endMutation();
    }
  }

  async toggleFlagged(uid: number) {
    const id = this.activeAccountId;
    if (!id) return;
    const folder = this.activeFolder;
    const target = this.items.find((x) => x.uid === uid) ?? (this.activeMessage?.uid === uid ? this.activeMessage : null);
    if (!target) return;

    const prevFlagged = target.flagged;
    const next = !prevFlagged;
    const prevCache = this.patchMessageCache(id, folder, [uid], { flagged: next });

    this.items = this.items.map((it) => (it.uid === uid ? { ...it, flagged: next } : it));
    if (this.activeMessage?.uid === uid) this.activeMessage = { ...this.activeMessage, flagged: next };
    this.pendingMutations++;
    try {
      await mailApi.setFlags(id, folder, [uid], next ? ['flagged'] : [], next ? [] : ['flagged']);
    } catch (err) {
      this.restoreCacheEntries(prevCache);
      if (!this.destroyed && this.activeAccountId === id && this.activeFolder === folder) {
        this.items = this.items.map((it) => (it.uid === uid ? { ...it, flagged: prevFlagged } : it));
        if (this.activeMessage?.uid === uid) {
          this.activeMessage = { ...this.activeMessage, flagged: prevFlagged };
        }
      }
      if (!this.destroyed) toast.error(errMsg(err, 'Gagal memperbarui tanda bintang'));
    } finally {
      this.endMutation();
    }
  }

  // Hapus daftar UID secara optimistik dari UI dan kembalikan snapshot untuk rollback yang aman terhadap aksi konkuren
  private removeUidsOptimistic(uids: number[]): {
    listVersion: number;
    removed: Array<{ idx: number; item: MailEnvelope }>;
    totalDelta: number;
    prevSelected: number[];
    closedUid: number | null;
    closedMsg: MailMessage | null;
  } {
    const set = new Set(uids);
    const removed: Array<{ idx: number; item: MailEnvelope }> = [];
    this.items.forEach((item, idx) => {
      if (set.has(item.uid)) removed.push({ idx, item });
    });
    const prevSelected = this.selectedUids.filter((u) => set.has(u));

    let closedUid: number | null = null;
    let closedMsg: MailMessage | null = null;
    if (this.activeUid !== null && set.has(this.activeUid)) {
      closedUid = this.activeUid;
      closedMsg = this.activeMessage;
      this.openCtl?.abort();
      this.openCtl = null;
      this.cancelPrefetch();
      this.loadingMessage = false;
      this.remoteImagesLoaded = false;
      this.activeUid = null;
      this.activeMessage = null;
      this.messageError = '';
    }

    const totalDelta = Math.min(this.total, uids.length);
    this.items = this.items.filter((x) => !set.has(x.uid));
    this.total = this.total - totalDelta;
    this.selectedUids = this.selectedUids.filter((u) => !set.has(u));
    return { listVersion: this.listVersion, removed, totalDelta, prevSelected, closedUid, closedMsg };
  }

  private restoreRemovedUids(snapshot: {
    listVersion: number;
    removed: Array<{ idx: number; item: MailEnvelope }>;
    totalDelta: number;
    prevSelected: number[];
    closedUid: number | null;
    closedMsg: MailMessage | null;
  }) {
    // Jangan pulihkan daftar/total/seleksi bila daftar sudah dimuat ulang atau filter telah berubah
    if (this.listVersion !== snapshot.listVersion) return;
    const existing = new Set(this.items.map((x) => x.uid));
    const merged = [...this.items];
    for (const entry of snapshot.removed) {
      if (existing.has(entry.item.uid)) continue;
      merged.splice(Math.min(entry.idx, merged.length), 0, entry.item);
      existing.add(entry.item.uid);
    }
    this.items = merged;
    this.total += snapshot.totalDelta;
    if (snapshot.prevSelected.length > 0) {
      const sel = new Set(this.selectedUids);
      for (const uid of snapshot.prevSelected) sel.add(uid);
      this.selectedUids = [...sel];
    }
    if (snapshot.closedUid !== null && this.activeUid === null) {
      this.activeUid = snapshot.closedUid;
      this.activeMessage = snapshot.closedMsg;
    }
  }

  // Pindah pesan optimistik + rollback
  async moveUids(uids: number[], targetFolder: string) {
    const id = this.activeAccountId;
    const uniqueUids = [...new Set(uids)];
    const folder = this.activeFolder;
    if (!id || uniqueUids.length === 0 || !targetFolder || targetFolder === folder) return;

    const snapshot = this.removeUidsOptimistic(uniqueUids);
    this.pendingMutations++;
    try {
      await mailApi.moveMessages(id, folder, uniqueUids, targetFolder);
      this.deleteMessageCache(id, folder, uniqueUids);
      if (!this.destroyed) {
        toast.success(`${uniqueUids.length} pesan dipindahkan ke ${targetFolder}`);
        if (this.activeAccountId === id) void this.loadFolders();
      }
    } catch (err) {
      if (!this.destroyed && this.activeAccountId === id && this.activeFolder === folder) {
        this.restoreRemovedUids(snapshot);
      }
      if (!this.destroyed) toast.error(errMsg(err, 'Gagal memindahkan pesan'));
    } finally {
      this.endMutation();
    }
  }

  // Hapus pesan optimistik + rollback
  async deleteUids(uids: number[], permanent: boolean) {
    const id = this.activeAccountId;
    const uniqueUids = [...new Set(uids)];
    const folder = this.activeFolder;
    if (!id || uniqueUids.length === 0) return;

    const snapshot = this.removeUidsOptimistic(uniqueUids);
    this.pendingMutations++;
    try {
      await mailApi.deleteMessages(id, folder, uniqueUids, permanent);
      this.deleteMessageCache(id, folder, uniqueUids);
      if (!this.destroyed) {
        toast.success(
          permanent ? `${uniqueUids.length} pesan dihapus permanen` : `${uniqueUids.length} pesan dipindahkan ke Sampah`,
        );
        if (this.activeAccountId === id) void this.loadFolders();
      }
    } catch (err) {
      if (!this.destroyed && this.activeAccountId === id && this.activeFolder === folder) {
        this.restoreRemovedUids(snapshot);
      }
      if (!this.destroyed) toast.error(errMsg(err, 'Gagal menghapus pesan'));
    } finally {
      this.endMutation();
    }
  }

  // SSE realtime dari Watcher IDLE backend
  private connectEvents(accountId: number) {
    this.disconnectEvents();
    if (this.destroyed) return;
    this.liveStatus = 'reconnecting';
    let es: EventSource;
    try {
      es = new EventSource(mailApi.eventsUrl(accountId), { withCredentials: true });
    } catch {
      this.liveStatus = 'error';
      return;
    }
    this.es = es;

    es.addEventListener('ready', () => {
      if (this.es === es && !this.destroyed) this.liveStatus = 'live';
    });
    es.addEventListener('mailbox', () => {
      if (this.es !== es || this.destroyed || this.activeAccountId !== accountId) return;
      void this.loadFolders();
      // Hanya segarkan daftar otomatis bila sedang di halaman awal INBOX tanpa pencarian/load aktif
      if (this.activeFolder.toUpperCase() === 'INBOX' && !this.search.trim() && !this.loadingList && !this.loadingMore) {
        void this.refreshHead();
      }
    });
    es.addEventListener('error', () => {
      if (this.es !== es || this.destroyed) return;
      this.liveStatus = es.readyState === EventSource.CLOSED ? 'error' : 'reconnecting';
    });
    // Hentikan reconnect otomatis saat server mengirim error fatal (auth/blokir/validasi)
    es.addEventListener('fatal', () => {
      if (this.es !== es || this.destroyed) return;
      this.liveStatus = 'error';
      es.close();
      this.es = null;
    });
  }

  private disconnectEvents() {
    this.headCtl?.abort();
    this.headCtl = null;
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.liveStatus = 'idle';
  }

  // Gabungkan pesan baru di bagian atas tanpa menghapus posisi scroll atau pesan yang sedang dibuka
  private async refreshHead() {
    const id = this.activeAccountId;
    if (!id || this.destroyed) return;
    // Tunda penyegaran kepala daftar selama mutasi optimistik masih berjalan
    if (this.pendingMutations > 0) {
      this.pendingHeadRefresh = true;
      return;
    }
    const folder = this.activeFolder;
    const unread = this.unreadOnly;
    const ver = this.listVersion;

    this.headCtl?.abort();
    const ctl = new AbortController();
    this.headCtl = ctl;

    try {
      const page = await mailApi.listMessages(
        id,
        {
          folder,
          limit: 50,
          unread,
        },
        ctl.signal,
      );
      if (
        this.destroyed ||
        ctl.signal.aborted ||
        this.activeAccountId !== id ||
        this.activeFolder !== folder ||
        this.unreadOnly !== unread ||
        this.search.trim() !== '' ||
        this.listVersion !== ver
      ) {
        return;
      }
      // Periksa ulang mutasi optimistik yang mungkin dimulai selama request berlangsung
      if (this.pendingMutations > 0) {
        this.pendingHeadRefresh = true;
        return;
      }
      this.total = page.total;
      const head = page.items ?? [];
      if (this.items.length <= 50) {
        this.items = head;
        this.nextCursor = page.next_cursor;
        return;
      }
      const headUids = new Set(head.map((x) => x.uid));
      this.items = [...head, ...this.items.filter((x) => !headUids.has(x.uid))];
    } catch {
      // Abaikan kesalahan sinkronisasi latar belakang; pengguna tetap bisa klik Segarkan
    } finally {
      if (this.headCtl === ctl) this.headCtl = null;
    }
  }
}
