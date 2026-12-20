// State store portal Webmail standalone berbasis Svelte 5 runes:
// - Terisolasi penuh dari sesi & API admin panel (hanya memakai /webmail/api/*)
// - Mendukung preferensi bahasa (ID/EN) & tema (dark/light) persisten di localStorage
// - Optimistic UI untuk flag/pindah/hapus dengan rollback otomatis & SSE realtime (stop saat event fatal)
import { toast } from '../stores/toast.svelte';
import { formatBytes } from '../utils/format';
import {
  buildEditDraft,
  buildEmptyDraft,
  buildForwardDraft,
  buildReplyDraft,
} from '../mail/compose';
import type { ComposeDraft, MailEnvelope, MailFolder, MailLiveStatus, MailMessage } from '../mail/types';
import {
  WEBMAIL_UNAUTHORIZED_EVENT,
  WebmailApiError,
  signatureToPlainText,
  webmailCreateFolder,
  webmailDelete,
  webmailDeleteFolder,
  webmailEventsUrl,
  webmailGetMessage,
  webmailListFolders,
  webmailListMessages,
  webmailLogin,
  webmailLogout,
  webmailMe,
  webmailMove,
  webmailSetFlags,
  webmailUpdateProfile,
  type WebmailMailbox,
  type WebmailProfileUpdateInput,
} from './client';

export type WebmailAuthStatus = 'loading' | 'unauthenticated' | 'authenticated';
export type WebmailLang = 'id' | 'en';
export type WebmailTheme = 'dark' | 'light';
export type WebmailFilterTab = 'all' | 'unread' | 'starred';

export interface WebmailComposeState {
  open: boolean;
  mode: ComposeDraft['mode'];
  draft: ComposeDraft | null;
}

const LANG_STORAGE_KEY = 'fp:webmail:lang';
const THEME_STORAGE_KEY = 'fp:theme';
const MAX_CLIENT_CACHE = 40;

type MailFlagPatch = Partial<Pick<MailMessage, 'seen' | 'flagged'>>;

function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === 'AbortError';
}

function errMsg(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

function errCode(err: unknown): string {
  return err instanceof WebmailApiError ? err.code : '';
}

function isServiceUnavailableError(err: unknown): boolean {
  if (!(err instanceof WebmailApiError)) return false;
  return (
    err.status === 503 ||
    err.code === 'imap_not_installed' ||
    err.code === 'imap_stopped' ||
    err.code === 'imap_unavailable'
  );
}

function readStoredLang(): WebmailLang {
  if (typeof window === 'undefined') return 'id';
  try {
    const val = localStorage.getItem(LANG_STORAGE_KEY);
    return val === 'en' ? 'en' : 'id';
  } catch {
    return 'id';
  }
}

function readStoredTheme(): WebmailTheme {
  if (typeof window === 'undefined') return 'dark';
  try {
    const val = localStorage.getItem(THEME_STORAGE_KEY);
    return val === 'light' ? 'light' : 'dark';
  } catch {
    return 'dark';
  }
}

function applyThemeToDOM(theme: WebmailTheme) {
  if (typeof document === 'undefined') return;
  document.documentElement.setAttribute('data-theme', theme);
}

// Normalisasi kebijakan gambar eksternal antara format lama (allow/block) dan UI (always/never/ask)
function shouldAutoLoadImages(policy?: string): boolean {
  return policy === 'always' || policy === 'allow';
}

export class WebmailState {
  // Status autentikasi & profil mailbox
  authStatus = $state<WebmailAuthStatus>('loading');
  mailbox = $state<WebmailMailbox | null>(null);
  sessionExpiredMsg = $state('');
  authError = $state('');
  authSubmitting = $state(false);

  // Preferensi antarmuka pengguna (persisten di localStorage)
  lang = $state<WebmailLang>(readStoredLang());
  theme = $state<WebmailTheme>(readStoredTheme());

  // Daftar folder & pesan
  folders = $state.raw<MailFolder[]>([]);
  activeFolder = $state('INBOX');
  items = $state.raw<MailEnvelope[]>([]);
  total = $state(0);
  nextCursor = $state(0);
  filterTab = $state<WebmailFilterTab>('all');
  search = $state('');
  deepSearch = $state(false);

  // Seleksi & pembaca email
  selectedUids = $state<number[]>([]);
  activeUid = $state<number | null>(null);
  activeMessage = $state<MailMessage | null>(null);
  remoteImagesLoaded = $state(false);

  // State modal tulis email & pengaturan profil
  compose = $state<WebmailComposeState>({ open: false, mode: 'new', draft: null });
  settingsOpen = $state(false);

  // Status loading, error & koneksi SSE
  loadingFolders = $state(false);
  loadingList = $state(false);
  loadingMore = $state(false);
  loadingMessage = $state(false);
  listError = $state('');
  listErrorCode = $state('');
  messageError = $state('');
  liveStatus = $state<MailLiveStatus>('idle');

  // Nilai turunan folder & kuota penyimpanan mailbox
  currentFolderMeta = $derived(this.folders.find((f) => f.name === this.activeFolder) ?? null);
  archiveFolderName = $derived(this.folders.find((f) => f.role === 'archive' && !f.no_select)?.name ?? '');
  trashFolderName = $derived(this.folders.find((f) => f.role === 'trash' && !f.no_select)?.name ?? '');
  draftsFolderName = $derived(this.folders.find((f) => f.role === 'drafts' && !f.no_select)?.name ?? '');

  quotaBytes = $derived(this.mailbox && this.mailbox.quota_mb > 0 ? this.mailbox.quota_mb * 1024 * 1024 : 0);
  quotaPercent = $derived.by(() => {
    if (!this.mailbox || this.quotaBytes <= 0) return 0;
    const raw = (Math.max(0, this.mailbox.used_bytes) / this.quotaBytes) * 100;
    return Math.min(100, Math.round(raw * 10) / 10);
  });
  quotaLevel = $derived<'normal' | 'warning' | 'danger'>(
    this.quotaPercent >= 90 ? 'danger' : this.quotaPercent >= 75 ? 'warning' : 'normal',
  );
  quotaLabel = $derived.by(() => {
    if (!this.mailbox) return '0 B';
    const used = formatBytes(Math.max(0, this.mailbox.used_bytes));
    if (this.mailbox.quota_mb <= 0) {
      return `${used} / ${this.t('Tanpa batas', 'Unlimited')}`;
    }
    return `${used} / ${formatBytes(this.quotaBytes)}`;
  });

  // Cache pesan di memori & pengendali request terpisah
  private msgCache = new Map<string, MailMessage>();
  private foldersCtl: AbortController | null = null;
  private listCtl: AbortController | null = null;
  private headCtl: AbortController | null = null;
  private openCtl: AbortController | null = null;
  private es: EventSource | null = null;
  private destroyed = false;
  private authEpoch = 0;
  private listVersion = 0;
  private pendingMutations = 0;
  private pendingHeadRefresh = false;
  private unauthorizedHandler = (ev: Event) => {
    const detail = (ev as CustomEvent<string>).detail;
    this.handleSessionExpired(
      detail || this.t('Sesi webmail telah berakhir. Silakan masuk kembali.', 'Your webmail session has expired. Please sign in again.'),
    );
  };

  constructor() {
    applyThemeToDOM(this.theme);
  }

  private t(idText: string, enText: string): string {
    return this.lang === 'en' ? enText : idText;
  }

  private cacheKey(folder: string, uid: number, withImages: boolean): string {
    return `${folder}|${uid}|${withImages ? '1' : '0'}`;
  }

  private putCache(key: string, msg: MailMessage) {
    if (this.msgCache.has(key)) this.msgCache.delete(key);
    this.msgCache.set(key, msg);
    if (this.msgCache.size > MAX_CLIENT_CACHE) {
      const oldest = this.msgCache.keys().next().value;
      if (oldest) this.msgCache.delete(oldest);
    }
  }

  private deleteMessageCache(folder: string, uids: number[]) {
    for (const uid of uids) {
      this.msgCache.delete(this.cacheKey(folder, uid, false));
      this.msgCache.delete(this.cacheKey(folder, uid, true));
    }
  }

  private patchMessageCache(
    folder: string,
    uids: number[],
    patch: MailFlagPatch,
  ): Array<[string, MailFlagPatch]> {
    const snapshots: Array<[string, MailFlagPatch]> = [];
    for (const uid of uids) {
      for (const withImages of [false, true]) {
        const key = this.cacheKey(folder, uid, withImages);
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
        this.authStatus === 'authenticated' &&
        this.activeFolder.toUpperCase() === 'INBOX' &&
        !this.search.trim() &&
        !this.loadingList &&
        !this.loadingMore
      ) {
        void this.refreshHead();
      }
    }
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
  }

  private resetMailboxState() {
    this.authEpoch++;
    this.listVersion++;
    this.pendingMutations = 0;
    this.pendingHeadRefresh = false;
    this.abortPendingRequests();
    this.disconnectEvents();
    this.msgCache.clear();
    this.folders = [];
    this.activeFolder = 'INBOX';
    this.items = [];
    this.total = 0;
    this.nextCursor = 0;
    this.filterTab = 'all';
    this.search = '';
    this.deepSearch = false;
    this.selectedUids = [];
    this.activeUid = null;
    this.activeMessage = null;
    this.remoteImagesLoaded = false;
    this.compose = { open: false, mode: 'new', draft: null };
    this.settingsOpen = false;
    this.listError = '';
    this.listErrorCode = '';
    this.messageError = '';
    this.loadingFolders = false;
    this.loadingList = false;
    this.loadingMore = false;
    this.loadingMessage = false;
  }

  private handleSessionExpired(message: string) {
    if (this.destroyed || this.authStatus !== 'authenticated') return;
    this.resetMailboxState();
    this.mailbox = null;
    this.authStatus = 'unauthenticated';
    this.sessionExpiredMsg = message;
  }

  // Preferensi bahasa & tema
  setLang(next: WebmailLang) {
    this.lang = next;
    try {
      localStorage.setItem(LANG_STORAGE_KEY, next);
    } catch {
      // Abaikan bila localStorage diblokir browser
    }
  }

  toggleLang() {
    this.setLang(this.lang === 'id' ? 'en' : 'id');
  }

  setTheme(next: WebmailTheme) {
    this.theme = next;
    applyThemeToDOM(next);
    try {
      localStorage.setItem(THEME_STORAGE_KEY, next);
    } catch {
      // Abaikan bila localStorage diblokir browser
    }
  }

  toggleTheme() {
    this.setTheme(this.theme === 'dark' ? 'light' : 'dark');
  }

  // Inisialisasi sesi aktif & deteksi pesan redirect SSO gagal
  async init() {
    applyThemeToDOM(this.theme);
    if (typeof window !== 'undefined') {
      window.addEventListener(WEBMAIL_UNAUTHORIZED_EVENT, this.unauthorizedHandler);
      const url = new URL(window.location.href);
      if (url.searchParams.get('error') === 'sso_expired') {
        this.sessionExpiredMsg = this.t(
          'Tautan masuk SSO sudah tidak berlaku atau telah digunakan. Silakan masuk dengan email dan password.',
          'The SSO sign-in link has expired or was already used. Please sign in with your email and password.',
        );
        url.searchParams.delete('error');
        window.history.replaceState({}, '', url.pathname + url.search + url.hash);
      }
    }

    this.authStatus = 'loading';
    const epoch = ++this.authEpoch;
    try {
      const res = await webmailMe();
      if (this.destroyed || this.authEpoch !== epoch) return;
      this.mailbox = res.mailbox;
      this.authStatus = 'authenticated';
      this.sessionExpiredMsg = '';
      this.connectEvents();
      await Promise.all([this.loadFolders(), this.loadMessages(true)]);
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch || isAbortError(err)) return;
      this.mailbox = null;
      this.authStatus = 'unauthenticated';
    }
  }

  destroy() {
    this.destroyed = true;
    this.authEpoch++;
    this.pendingMutations = 0;
    this.pendingHeadRefresh = false;
    if (typeof window !== 'undefined') {
      window.removeEventListener(WEBMAIL_UNAUTHORIZED_EVENT, this.unauthorizedHandler);
    }
    this.abortPendingRequests();
    this.disconnectEvents();
    this.msgCache.clear();
  }

  async login(email: string, password: string): Promise<boolean> {
    let epoch = ++this.authEpoch;
    this.authSubmitting = true;
    this.authError = '';
    try {
      const res = await webmailLogin(email.trim(), password);
      if (this.destroyed || this.authEpoch !== epoch) return false;
      this.resetMailboxState();
      epoch = this.authEpoch;
      this.mailbox = res.mailbox;
      this.authStatus = 'authenticated';
      this.sessionExpiredMsg = '';
      this.connectEvents();
      await Promise.all([this.loadFolders(), this.loadMessages(true)]);
      return !this.destroyed && this.authEpoch === epoch;
    } catch (err) {
      if (!this.destroyed && this.authEpoch === epoch) {
        this.authError = errMsg(
          err,
          this.t('Gagal masuk ke portal webmail.', 'Failed to sign in to webmail portal.'),
        );
      }
      return false;
    } finally {
      if (!this.destroyed && this.authEpoch === epoch) {
        this.authSubmitting = false;
      }
    }
  }

  async logout() {
    this.resetMailboxState();
    this.mailbox = null;
    this.authStatus = 'unauthenticated';
    this.authSubmitting = false;
    this.authError = '';
    this.sessionExpiredMsg = '';
    try {
      await webmailLogout();
    } catch {
      // Tetap bersihkan state lokal agar pengguna keluar dengan aman
    }
  }

  async refreshProfile() {
    if (this.authStatus !== 'authenticated' || this.destroyed) return;
    const epoch = this.authEpoch;
    try {
      const res = await webmailMe();
      if (!this.destroyed && this.authEpoch === epoch && this.authStatus === 'authenticated') {
        this.mailbox = res.mailbox;
      }
    } catch {
      // Abaikan kegagalan sinkronisasi kuota latar belakang
    }
  }

  async updateProfile(payload: WebmailProfileUpdateInput): Promise<{ ok: boolean; warning?: string; error?: string }> {
    const epoch = this.authEpoch;
    try {
      const res = await webmailUpdateProfile(payload);
      if (this.destroyed || this.authEpoch !== epoch) return { ok: false };
      const prevPolicy = this.mailbox?.external_images_policy;
      this.mailbox = res.mailbox;
      // Kosongkan cache & muat ulang pesan aktif agar kebijakan gambar eksternal baru langsung berlaku
      if (prevPolicy !== res.mailbox.external_images_policy) {
        this.msgCache.clear();
        if (this.activeUid !== null) {
          void this.openMessage(this.activeUid, { markSeen: false });
        }
      }
      if (res.warning) toast.warning(res.warning);
      else toast.success(this.t('Profil webmail berhasil diperbarui.', 'Webmail profile updated.'));
      return { ok: true, warning: res.warning };
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return { ok: false };
      const message = errMsg(err, this.t('Gagal memperbarui profil mailbox.', 'Failed to update mailbox profile.'));
      toast.error(message);
      return { ok: false, error: message };
    }
  }

  // Modal tulis email & pengaturan
  openCompose(mode: ComposeDraft['mode'] = 'new', sourceMsg?: MailMessage | null) {
    if (!this.mailbox) return;
    const plainSig = signatureToPlainText(this.mailbox.signature_html);
    let draft: ComposeDraft;
    switch (mode) {
      case 'reply':
        draft = sourceMsg
          ? buildReplyDraft(sourceMsg, this.activeFolder, this.mailbox.email, false, plainSig)
          : buildEmptyDraft(plainSig);
        break;
      case 'reply-all':
        draft = sourceMsg
          ? buildReplyDraft(sourceMsg, this.activeFolder, this.mailbox.email, true, plainSig)
          : buildEmptyDraft(plainSig);
        break;
      case 'forward':
        draft = sourceMsg
          ? buildForwardDraft(sourceMsg, this.activeFolder, plainSig)
          : buildEmptyDraft(plainSig);
        break;
      case 'draft':
        draft = sourceMsg
          ? buildEditDraft(sourceMsg, this.activeFolder)
          : buildEmptyDraft(plainSig);
        break;
      default:
        draft = buildEmptyDraft(plainSig);
        break;
    }
    this.compose = { open: true, mode, draft };
  }

  closeCompose() {
    this.compose = { open: false, mode: 'new', draft: null };
  }

  openSettings() {
    this.settingsOpen = true;
  }

  closeSettings() {
    this.settingsOpen = false;
  }

  // Folder IMAP
  async loadFolders() {
    if (this.authStatus !== 'authenticated' || this.destroyed) return;
    const epoch = this.authEpoch;
    this.foldersCtl?.abort();
    const ctl = new AbortController();
    this.foldersCtl = ctl;
    this.loadingFolders = true;

    try {
      const res = await webmailListFolders(ctl.signal);
      if (this.destroyed || this.authEpoch !== epoch || ctl.signal.aborted || this.authStatus !== 'authenticated') {
        return;
      }
      this.folders = res.folders ?? [];
      if (this.folders.length > 0 && !this.folders.some((f) => f.name === this.activeFolder)) {
        const inbox =
          this.folders.find((f) => f.role === 'inbox' && !f.no_select) ??
          this.folders.find((f) => !f.no_select);
        if (inbox && inbox.name !== this.activeFolder) {
          this.activeFolder = inbox.name;
          this.selectedUids = [];
          this.activeUid = null;
          this.activeMessage = null;
          this.items = [];
          this.total = 0;
          this.nextCursor = 0;
          void this.loadMessages(true);
        }
      }
    } catch (err) {
      if (!isAbortError(err) && !this.destroyed && this.authEpoch === epoch && this.authStatus === 'authenticated') {
        const message = errMsg(err, this.t('Gagal memuat daftar folder.', 'Failed to load folders.'));
        // Hindari spam toast duplikat saat layanan IMAP belum aktif karena panel daftar pesan sudah menampilkan diagnostiknya.
        if (isServiceUnavailableError(err)) {
          if (!this.listError) {
            this.listError = message;
            this.listErrorCode = errCode(err);
          }
        } else {
          toast.error(message);
        }
      }
    } finally {
      if (this.authEpoch === epoch && this.foldersCtl === ctl) {
        this.loadingFolders = false;
        this.foldersCtl = null;
      }
    }
  }

  async createFolder(name: string): Promise<boolean> {
    const trimmed = name.trim();
    if (!trimmed) return false;
    const epoch = this.authEpoch;
    try {
      await webmailCreateFolder(trimmed);
      if (this.destroyed || this.authEpoch !== epoch) return false;
      toast.success(this.t(`Folder "${trimmed}" dibuat.`, `Folder "${trimmed}" created.`));
      await this.loadFolders();
      return !this.destroyed && this.authEpoch === epoch;
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return false;
      toast.error(errMsg(err, this.t('Gagal membuat folder.', 'Failed to create folder.')));
      return false;
    }
  }

  async deleteFolder(name: string): Promise<boolean> {
    const epoch = this.authEpoch;
    try {
      await webmailDeleteFolder(name);
      if (this.destroyed || this.authEpoch !== epoch) return false;
      toast.success(this.t(`Folder "${name}" dihapus.`, `Folder "${name}" deleted.`));
      if (this.activeFolder === name) {
        await this.selectFolder('INBOX');
        if (this.destroyed || this.authEpoch !== epoch) return false;
      }
      await this.loadFolders();
      return !this.destroyed && this.authEpoch === epoch;
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return false;
      toast.error(errMsg(err, this.t('Gagal menghapus folder.', 'Failed to delete folder.')));
      return false;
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

    this.activeFolder = folder;
    this.selectedUids = [];
    this.activeUid = null;
    this.activeMessage = null;
    this.remoteImagesLoaded = false;
    this.items = [];
    this.total = 0;
    this.nextCursor = 0;
    this.listError = '';
    this.listErrorCode = '';
    this.messageError = '';
    this.loadingMessage = false;
    await this.loadMessages(true);
  }

  async setFilterTab(tab: WebmailFilterTab) {
    if (this.filterTab === tab) return;
    this.listVersion++;
    this.filterTab = tab;
    this.nextCursor = 0;
    this.selectedUids = [];
    await this.loadMessages(true);
  }

  async applySearch(query: string, deep = this.deepSearch) {
    this.listVersion++;
    this.search = query;
    this.deepSearch = deep;
    if (this.search.trim()) this.pendingHeadRefresh = false;
    this.nextCursor = 0;
    this.selectedUids = [];
    await this.loadMessages(true);
  }

  async loadMessages(reset: boolean) {
    if (this.authStatus !== 'authenticated' || this.destroyed) return;
    if (!reset && (this.loadingList || this.loadingMore || this.nextCursor === 0)) return;

    const epoch = this.authEpoch;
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
      this.listErrorCode = '';
    } else {
      this.loadingMore = true;
    }

    try {
      const page = await webmailListMessages(
        {
          folder,
          cursor: reset ? 0 : this.nextCursor,
          limit: 50,
          search: this.search.trim() || undefined,
          deep: this.deepSearch,
          unread: this.filterTab === 'unread',
          starred: this.filterTab === 'starred',
        },
        ctl.signal,
      );
      if (
        this.destroyed ||
        this.authEpoch !== epoch ||
        ctl.signal.aborted ||
        this.authStatus !== 'authenticated' ||
        this.activeFolder !== folder
      ) {
        return;
      }
      this.total = page.total;
      this.nextCursor = page.next_cursor;
      if (reset) {
        this.items = page.items ?? [];
      } else {
        const seen = new Set(this.items.map((x) => x.uid));
        const merged = [...this.items];
        for (const it of page.items ?? []) {
          if (!seen.has(it.uid)) merged.push(it);
        }
        this.items = merged;
      }
    } catch (err) {
      if (isAbortError(err) || this.destroyed || this.authEpoch !== epoch || this.activeFolder !== folder) return;
      const message = errMsg(err, this.t('Gagal memuat daftar pesan.', 'Failed to load messages.'));
      this.listError = message;
      this.listErrorCode = errCode(err);
      if (!reset) toast.error(message);
    } finally {
      if (this.authEpoch === epoch && this.listCtl === ctl) {
        this.loadingList = false;
        this.loadingMore = false;
        this.listCtl = null;
      }
    }
  }

  async refresh() {
    await Promise.all([this.loadFolders(), this.loadMessages(true), this.refreshProfile()]);
  }

  async openMessage(uid: number, opts?: { loadImages?: boolean; markSeen?: boolean }) {
    if (this.authStatus !== 'authenticated' || this.destroyed) return;
    const epoch = this.authEpoch;
    const folder = this.activeFolder;
    const wantImages = opts?.loadImages ?? shouldAutoLoadImages(this.mailbox?.external_images_policy);
    const wantSeen = opts?.markSeen ?? true;

    this.openCtl?.abort();
    this.openCtl = null;

    this.activeUid = uid;
    this.remoteImagesLoaded = wantImages;
    this.messageError = '';

    const key = this.cacheKey(folder, uid, wantImages);
    const cached = this.msgCache.get(key);
    if (cached) {
      const row = this.items.find((x) => x.uid === uid);
      const reconciled: MailMessage = row ? { ...cached, seen: row.seen, flagged: row.flagged } : cached;
      this.putCache(key, reconciled);
      this.loadingMessage = false;
      if (wantSeen && !reconciled.seen) {
        const prevCache = this.patchMessageCache(folder, [uid], { seen: true });
        this.activeMessage = { ...reconciled, seen: true };
        this.markLocalSeen([uid], true);
        void webmailSetFlags({ folder, uids: [uid], add: ['seen'], remove: [] }).catch(() => {
          if (this.destroyed || this.authEpoch !== epoch) return;
          this.restoreCacheEntries(prevCache);
          if (this.activeFolder === folder) {
            this.markLocalSeen([uid], false);
          }
        });
      } else {
        this.activeMessage = reconciled;
      }
      return;
    }

    const ctl = new AbortController();
    this.openCtl = ctl;
    this.loadingMessage = true;

    try {
      const msg = await webmailGetMessage(uid, folder, wantImages, { seen: wantSeen, signal: ctl.signal });
      if (
        this.destroyed ||
        this.authEpoch !== epoch ||
        ctl.signal.aborted ||
        this.authStatus !== 'authenticated' ||
        this.activeFolder !== folder
      ) {
        return;
      }
      const row = this.items.find((x) => x.uid === uid);
      const synced: MailMessage = {
        ...msg,
        seen: wantSeen ? true : (row ? row.seen : msg.seen),
        flagged: row ? row.flagged : msg.flagged,
      };
      this.putCache(key, synced);
      if (wantSeen) {
        this.patchMessageCache(folder, [uid], { seen: true });
        this.markLocalSeen([uid], true);
      }
      this.activeMessage = synced;
    } catch (err) {
      if (isAbortError(err) || this.destroyed || this.authEpoch !== epoch || this.activeFolder !== folder) return;
      if (this.activeUid === uid) {
        this.activeMessage = null;
        this.messageError = errMsg(err, this.t('Gagal membuka isi email.', 'Failed to open message.'));
      }
    } finally {
      if (this.authEpoch === epoch && this.openCtl === ctl) {
        this.loadingMessage = false;
        this.openCtl = null;
      }
    }
  }

  closeMessage() {
    this.openCtl?.abort();
    this.openCtl = null;
    this.loadingMessage = false;
    this.remoteImagesLoaded = false;
    this.activeUid = null;
    this.activeMessage = null;
    this.messageError = '';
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

  // Aksi flag optimistik dengan rollback otomatis
  async setSeen(uids: number[], seen: boolean) {
    const uniqueUids = [...new Set(uids)];
    if (this.authStatus !== 'authenticated' || uniqueUids.length === 0) return;
    const epoch = this.authEpoch;
    const folder = this.activeFolder;
    const set = new Set(uniqueUids);

    const prevSeenByUid = new Map<number, boolean>();
    for (const it of this.items) {
      if (set.has(it.uid)) prevSeenByUid.set(it.uid, it.seen);
    }
    if (this.activeMessage && set.has(this.activeMessage.uid)) {
      prevSeenByUid.set(this.activeMessage.uid, this.activeMessage.seen);
    }

    const prevCache = this.patchMessageCache(folder, uniqueUids, { seen });
    this.markLocalSeen(uniqueUids, seen);
    this.pendingMutations++;
    try {
      await webmailSetFlags({
        folder,
        uids: uniqueUids,
        add: seen ? ['seen'] : [],
        remove: seen ? [] : ['seen'],
      });
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return;
      this.restoreCacheEntries(prevCache);
      if (this.activeFolder === folder) {
        this.revertLocalSeen(prevSeenByUid, folder);
      }
      toast.error(errMsg(err, this.t('Gagal memperbarui status baca.', 'Failed to update read status.')));
    } finally {
      if (!this.destroyed && this.authEpoch === epoch) {
        this.endMutation();
      }
    }
  }

  async toggleFlagged(uid: number) {
    if (this.authStatus !== 'authenticated') return;
    const epoch = this.authEpoch;
    const folder = this.activeFolder;
    const target =
      this.items.find((x) => x.uid === uid) ?? (this.activeMessage?.uid === uid ? this.activeMessage : null);
    if (!target) return;

    const prevFlagged = target.flagged;
    const next = !prevFlagged;
    const prevCache = this.patchMessageCache(folder, [uid], { flagged: next });

    this.items = this.items.map((it) => (it.uid === uid ? { ...it, flagged: next } : it));
    if (this.activeMessage?.uid === uid) {
      this.activeMessage = { ...this.activeMessage, flagged: next };
    }
    this.pendingMutations++;
    try {
      await webmailSetFlags({
        folder,
        uids: [uid],
        add: next ? ['flagged'] : [],
        remove: next ? [] : ['flagged'],
      });
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return;
      this.restoreCacheEntries(prevCache);
      if (this.activeFolder === folder) {
        this.items = this.items.map((it) => (it.uid === uid ? { ...it, flagged: prevFlagged } : it));
        if (this.activeMessage?.uid === uid) {
          this.activeMessage = { ...this.activeMessage, flagged: prevFlagged };
        }
      }
      toast.error(errMsg(err, this.t('Gagal memperbarui tanda bintang.', 'Failed to update star status.')));
    } finally {
      if (!this.destroyed && this.authEpoch === epoch) {
        this.endMutation();
      }
    }
  }

  private removeUidsOptimistic(uids: number[]) {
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
      this.loadingMessage = false;
      this.remoteImagesLoaded = false;
      this.activeUid = null;
      this.activeMessage = null;
      this.messageError = '';
    }

    const totalDelta = Math.min(this.total, uids.length);
    this.items = this.items.filter((x) => !set.has(x.uid));
    this.total -= totalDelta;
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
    const uniqueUids = [...new Set(uids)];
    const folder = this.activeFolder;
    if (this.authStatus !== 'authenticated' || uniqueUids.length === 0 || !targetFolder || targetFolder === folder) {
      return;
    }

    const epoch = this.authEpoch;
    const snapshot = this.removeUidsOptimistic(uniqueUids);
    this.pendingMutations++;
    try {
      await webmailMove({ folder, uids: uniqueUids, target: targetFolder });
      if (this.destroyed || this.authEpoch !== epoch) return;
      this.deleteMessageCache(folder, uniqueUids);
      toast.success(
        this.t(
          `${uniqueUids.length} pesan dipindahkan ke ${targetFolder}`,
          `${uniqueUids.length} message(s) moved to ${targetFolder}`,
        ),
      );
      void this.loadFolders();
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return;
      if (this.activeFolder === folder) {
        this.restoreRemovedUids(snapshot);
      }
      toast.error(errMsg(err, this.t('Gagal memindahkan pesan.', 'Failed to move messages.')));
    } finally {
      if (!this.destroyed && this.authEpoch === epoch) {
        this.endMutation();
      }
    }
  }

  // Hapus pesan optimistik + rollback
  async deleteUids(uids: number[], permanent: boolean) {
    const uniqueUids = [...new Set(uids)];
    const folder = this.activeFolder;
    if (this.authStatus !== 'authenticated' || uniqueUids.length === 0) return;

    const epoch = this.authEpoch;
    const snapshot = this.removeUidsOptimistic(uniqueUids);
    this.pendingMutations++;
    try {
      await webmailDelete({ folder, uids: uniqueUids, permanent });
      if (this.destroyed || this.authEpoch !== epoch) return;
      this.deleteMessageCache(folder, uniqueUids);
      toast.success(
        permanent
          ? this.t(`${uniqueUids.length} pesan dihapus permanen`, `${uniqueUids.length} message(s) permanently deleted`)
          : this.t(`${uniqueUids.length} pesan dipindahkan ke Sampah`, `${uniqueUids.length} message(s) moved to Trash`),
      );
      void this.loadFolders();
      if (permanent) void this.refreshProfile();
    } catch (err) {
      if (this.destroyed || this.authEpoch !== epoch) return;
      if (this.activeFolder === folder) {
        this.restoreRemovedUids(snapshot);
      }
      toast.error(errMsg(err, this.t('Gagal menghapus pesan.', 'Failed to delete messages.')));
    } finally {
      if (!this.destroyed && this.authEpoch === epoch) {
        this.endMutation();
      }
    }
  }

  // Koneksi SSE realtime dari /webmail/api/events (berhenti total saat event fatal diterima)
  private connectEvents() {
    this.disconnectEvents();
    if (this.destroyed || this.authStatus !== 'authenticated') return;
    const epoch = this.authEpoch;
    this.liveStatus = 'reconnecting';

    let es: EventSource;
    try {
      es = new EventSource(webmailEventsUrl(), { withCredentials: true });
    } catch {
      this.liveStatus = 'error';
      return;
    }
    this.es = es;

    es.addEventListener('ready', () => {
      if (this.es === es && !this.destroyed && this.authEpoch === epoch) this.liveStatus = 'live';
    });
    es.addEventListener('mailbox', () => {
      if (this.es !== es || this.destroyed || this.authEpoch !== epoch || this.authStatus !== 'authenticated') return;
      void this.loadFolders();
      if (this.activeFolder.toUpperCase() === 'INBOX' && !this.search.trim() && !this.loadingList && !this.loadingMore) {
        void this.refreshHead();
      }
    });
    es.addEventListener('error', () => {
      if (this.es !== es || this.destroyed || this.authEpoch !== epoch) return;
      this.liveStatus = es.readyState === EventSource.CLOSED ? 'error' : 'reconnecting';
    });
    es.addEventListener('fatal', () => {
      if (this.es !== es || this.destroyed || this.authEpoch !== epoch) return;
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

  private async refreshHead() {
    if (this.authStatus !== 'authenticated' || this.destroyed) return;
    if (this.pendingMutations > 0) {
      this.pendingHeadRefresh = true;
      return;
    }
    const epoch = this.authEpoch;
    const folder = this.activeFolder;
    const filter = this.filterTab;
    const ver = this.listVersion;

    this.headCtl?.abort();
    const ctl = new AbortController();
    this.headCtl = ctl;

    try {
      const page = await webmailListMessages(
        {
          folder,
          limit: 50,
          unread: filter === 'unread',
          starred: filter === 'starred',
        },
        ctl.signal,
      );
      if (
        this.destroyed ||
        this.authEpoch !== epoch ||
        ctl.signal.aborted ||
        this.authStatus !== 'authenticated' ||
        this.activeFolder !== folder ||
        this.filterTab !== filter ||
        this.search.trim() !== '' ||
        this.listVersion !== ver
      ) {
        return;
      }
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
      // Abaikan gangguan sinkronisasi latar belakang
    } finally {
      if (this.authEpoch === epoch && this.headCtl === ctl) this.headCtl = null;
    }
  }
}
