<script lang="ts">
  import { onDestroy } from 'svelte';
  import Modal from '../../lib/components/ui/Modal.svelte';
  import { mailserverApi } from '../../lib/mailserver/client';
  import type { MailAlias, MailDomain, MailMailbox } from '../../lib/mailserver/types';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { toast } from '../../lib/stores/toast.svelte';
  import { copyText, safeExternalUrl } from '../../lib/utils/browser';
  import { formatBytes } from '../../lib/utils/format';
  import '../../styles/pages/mailserver/mailboxes.css';

  interface Props {
    domains: MailDomain[];
    availableSiteDomains: string[];
    selectedDomainId: number;
    stackInstalled?: boolean;
    stackReady?: boolean;
    onSelectDomain: (id: number) => void;
    onDomainsChanged: () => void;
    onOpenStackTab?: () => void;
  }

  let {
    domains,
    availableSiteDomains,
    selectedDomainId,
    stackInstalled = true,
    stackReady = true,
    onSelectDomain,
    onDomainsChanged,
    onOpenStackTab,
  }: Props = $props();

  const QUOTA_PRESETS = [
    { label: '250 MB', mb: 250 },
    { label: '1 GB', mb: 1024 },
    { label: '5 GB', mb: 5120 },
    { label: 'Tak Terbatas (0)', mb: 0 },
  ] as const;

  // Batas validasi diselaraskan dengan internal/mailserver/validate.go
  const LOCAL_PART_RE = /^[a-z0-9][a-z0-9._+-]{0,63}$/;
  const BASIC_EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
  const MAX_QUOTA_MB = 1_048_576;
  const UTF8_ENCODER = new TextEncoder();

  // Kumpulan karakter aman untuk generator password (tanpa *, :, kutip, backslash, atau spasi)
  const PW_UPPER = 'ABCDEFGHJKLMNPQRSTUVWXYZ';
  const PW_LOWER = 'abcdefghijkmnopqrstuvwxyz';
  const PW_DIGIT = '23456789';
  const PW_SYMBOL = '!@#$%^&()-_=+.,?';
  const PW_ALL = `${PW_UPPER}${PW_LOWER}${PW_DIGIT}${PW_SYMBOL}`;

  // State aktivasi cepat domain situs panel
  let quickSiteDomain = $state('');
  let activatingDomain = $state(false);

  // State data daftar mailbox & alias
  let mailboxes = $state<MailMailbox[]>([]);
  let aliases = $state<MailAlias[]>([]);
  let loadingList = $state(false);
  let listError = $state('');
  let lastLoadedDomainId = $state(0);
  let listAbort: AbortController | null = null;
  let listSeq = 0;
  let destroyed = false;

  // State form Buat Akun Email (gaya cPanel)
  let createLocalPart = $state('');
  let createDisplayName = $state('');
  let createPassword = $state('');
  let createShowPassword = $state(false);
  let createQuotaMB = $state<number | null>(1024);
  let creatingMailbox = $state(false);
  let createErrors = $state<{
    localPart?: string;
    displayName?: string;
    password?: string;
    quotaMB?: string;
  }>({});

  // State aksi SSO per baris mailbox
  let openingSSOId = $state<number | null>(null);

  // State modal Edit Mailbox
  let editTarget = $state<MailMailbox | null>(null);
  let editDisplayName = $state('');
  let editQuotaMB = $state<number | null>(0);
  let editActive = $state(true);
  let editPassword = $state('');
  let editShowPassword = $state(false);
  let savingEdit = $state(false);
  let editErrors = $state<{
    displayName?: string;
    quotaMB?: string;
    password?: string;
  }>({});

  // State modal Hapus Mailbox dengan opsi purge Maildir
  let deleteTarget = $state<MailMailbox | null>(null);
  let purgeFiles = $state(false);
  let deletingMailbox = $state(false);

  // State form Alias & Forwarder
  let aliasSourceLocal = $state('');
  let aliasDestination = $state('');
  let creatingAlias = $state(false);
  let deletingAliasId = $state<number | null>(null);
  let aliasErrors = $state<{ source?: string; destination?: string }>({});

  // Status indikator tombol salin & sinkronisasi cepat DNS Cloudflare dari banner
  let copiedKey = $state('');
  let copyTimer: ReturnType<typeof setTimeout> | null = null;
  let syncingCloudflare = $state(false);
  let cfBannerWarnings = $state<string[]>([]);

  const selectedDomain = $derived(domains.find((d) => d.id === selectedDomainId) ?? null);
  const existingDomainSet = $derived(new Set(domains.map((d) => d.domain.toLowerCase())));
  const unconfiguredSiteDomains = $derived(
    availableSiteDomains.filter((d) => !existingDomainSet.has(d.toLowerCase()))
  );

  // URL akses portal webmail untuk banner informasi
  const webmailDomainUrl = $derived.by(() => {
    if (!selectedDomain) return null;
    const host = selectedDomain.webmail_hostname || `webmail.${selectedDomain.domain}`;
    return safeExternalUrl(selectedDomain.webmail_url || `https://${host}/webmail/`);
  });

  const webmailFallbackUrl = $derived(
    typeof window !== 'undefined' ? `${window.location.origin}/webmail/` : '/webmail/'
  );

  // Jaga pilihan dropdown aktivasi cepat domain situs tetap valid
  $effect(() => {
    if (unconfiguredSiteDomains.length === 0) {
      quickSiteDomain = '';
      return;
    }
    if (!quickSiteDomain || !unconfiguredSiteDomains.includes(quickSiteDomain)) {
      quickSiteDomain = unconfiguredSiteDomains[0];
    }
  });

  // Muat ulang mailbox & alias dan bersihkan state lama setiap kali domain terpilih berubah
  $effect(() => {
    const dom = selectedDomain;
    if (!dom) {
      listAbort?.abort();
      listAbort = null;
      listSeq++;
      lastLoadedDomainId = 0;
      mailboxes = [];
      aliases = [];
      listError = '';
      loadingList = false;
      return;
    }

    if (dom.id !== lastLoadedDomainId) {
      lastLoadedDomainId = dom.id;
      mailboxes = [];
      aliases = [];
      listError = '';
      createErrors = {};
      aliasErrors = {};
      cfBannerWarnings = [];
      void fetchMailboxes(dom.id);
    }
  });

  onDestroy(() => {
    destroyed = true;
    listAbort?.abort();
    listAbort = null;
    if (copyTimer) clearTimeout(copyTimer);
  });

  function extractError(err: unknown, fallback: string): string {
    if (err && typeof err === 'object' && 'message' in err) {
      const msg = String((err as { message?: unknown }).message ?? '').trim();
      if (msg) return msg;
    }
    return fallback;
  }

  // Ambil indeks acak kriptografis tanpa bias modulo
  function randomInt(max: number): number {
    const limit = Math.floor(0x1_0000_0000 / max) * max;
    const buf = new Uint32Array(1);
    let val = 0;
    do {
      crypto.getRandomValues(buf);
      val = buf[0];
    } while (val >= limit);
    return val % max;
  }

  function generateStrongPassword(length = 16): string {
    const chars: string[] = [];
    for (let i = 0; i < 2; i++) {
      chars.push(PW_UPPER[randomInt(PW_UPPER.length)]);
      chars.push(PW_LOWER[randomInt(PW_LOWER.length)]);
      chars.push(PW_DIGIT[randomInt(PW_DIGIT.length)]);
      chars.push(PW_SYMBOL[randomInt(PW_SYMBOL.length)]);
    }
    while (chars.length < length) {
      chars.push(PW_ALL[randomInt(PW_ALL.length)]);
    }
    // Acak urutan karakter memakai Fisher-Yates dengan crypto.getRandomValues
    for (let i = chars.length - 1; i > 0; i--) {
      const j = randomInt(i + 1);
      [chars[i], chars[j]] = [chars[j], chars[i]];
    }
    return chars.join('');
  }

  function validateLocalPart(raw: string): string | null {
    const clean = raw.trim().toLowerCase();
    if (!clean) return 'Masukkan nama pengguna (bagian sebelum @).';
    if (/\s/.test(clean) || /[\x00-\x1f\x7f]/.test(clean)) {
      return 'Nama pengguna tidak boleh mengandung spasi atau karakter kontrol.';
    }
    if (clean.includes('*')) {
      return "Karakter '*' tidak diizinkan karena dicadangkan oleh Dovecot.";
    }
    if (clean.includes('..') || clean.endsWith('.') || !LOCAL_PART_RE.test(clean)) {
      return 'Gunakan huruf kecil, angka, titik, garis bawah, plus, atau tanda hubung (tanpa titik berurutan).';
    }
    return null;
  }

  function validatePasswordValue(pw: string, required: boolean): string | null {
    if (!pw) return required ? 'Kata sandi wajib diisi.' : null;
    if (/[\x00\r\n]/.test(pw)) {
      return 'Kata sandi tidak boleh mengandung karakter kontrol.';
    }
    const byteLen = UTF8_ENCODER.encode(pw).length;
    if (byteLen < 8) return 'Kata sandi minimal 8 byte (karakter).';
    if (byteLen > 72) return 'Kata sandi maksimal 72 byte sesuai batas bcrypt.';
    return null;
  }

  function validateQuotaValue(quota: number | null): string | null {
    if (quota === null || !Number.isInteger(quota) || quota < 0 || quota > MAX_QUOTA_MB) {
      return `Kuota harus bilangan bulat antara 0 hingga ${MAX_QUOTA_MB.toLocaleString('id-ID')} MB.`;
    }
    return null;
  }

  function validateEmailAddress(raw: string): string | null {
    const clean = raw.trim().toLowerCase();
    if (!clean) return 'Alamat email tujuan wajib diisi.';
    if (/\s/.test(clean) || /[\x00-\x1f\x7f]/.test(clean)) {
      return 'Alamat email tidak boleh mengandung spasi atau karakter kontrol.';
    }
    const parts = clean.split('@');
    if (parts.length !== 2 || !BASIC_EMAIL_RE.test(clean)) {
      return 'Masukkan alamat email tujuan yang valid (contoh: tim@domainlain.com).';
    }
    if (parts[0].includes('*') || parts[0].includes('..') || parts[0].endsWith('.')) {
      return 'Bagian lokal alamat email tujuan tidak valid.';
    }
    return null;
  }

  // Izinkan hanya path relatif aman ('/...' tanpa '//') atau URL HTTPS absolut untuk SSO
  function validateSSOUrl(raw: string): string | null {
    const trimmed = raw.trim();
    if (!trimmed || /[\x00-\x1f\x7f\\]/.test(trimmed)) return null;
    if (trimmed.startsWith('/')) {
      return trimmed.startsWith('//') ? null : trimmed;
    }
    try {
      const parsed = new URL(trimmed);
      return parsed.protocol === 'https:' ? parsed.href : null;
    } catch {
      return null;
    }
  }

  function quotaPercent(mb: MailMailbox): number {
    if (mb.quota_mb <= 0) return 0;
    const limitBytes = mb.quota_mb * 1024 * 1024;
    if (limitBytes <= 0) return 0;
    return Math.min(100, Math.max(0, Math.round((mb.used_bytes / limitBytes) * 100)));
  }

  function quotaBarClass(pct: number): string {
    if (pct >= 90) return 'is-danger';
    if (pct >= 75) return 'is-warning';
    return '';
  }

  function formatQuotaLimit(quotaMB: number): string {
    if (quotaMB <= 0) return 'Tak Terbatas';
    if (quotaMB >= 1024 && quotaMB % 1024 === 0) return `${quotaMB / 1024} GB`;
    return `${quotaMB} MB`;
  }

  async function fetchMailboxes(domainId: number) {
    listAbort?.abort();
    const controller = new AbortController();
    listAbort = controller;
    const reqId = ++listSeq;

    loadingList = true;
    listError = '';

    try {
      const res = await mailserverApi.listMailboxes(domainId, controller.signal);
      if (destroyed || controller.signal.aborted || reqId !== listSeq) return;
      mailboxes = res.mailboxes ?? [];
      aliases = res.aliases ?? [];
    } catch (err) {
      if (destroyed || controller.signal.aborted || reqId !== listSeq) return;
      listError = extractError(err, 'Gagal memuat daftar akun email dan alias domain.');
    } finally {
      if (!destroyed && reqId === listSeq) {
        loadingList = false;
      }
    }
  }

  async function handleCopy(key: string, value: string, label: string) {
    if (!value) return;
    try {
      await copyText(value);
      if (destroyed) return;
      copiedKey = key;
      if (copyTimer) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => {
        if (!destroyed && copiedKey === key) copiedKey = '';
      }, 2000);
      toast.success(`${label} disalin ke clipboard.`);
    } catch {
      if (!destroyed) toast.error('Tidak dapat menyalin teks ke clipboard.');
    }
  }

  function handleGenerateCreatePassword() {
    createPassword = generateStrongPassword(16);
    createShowPassword = true;
    createErrors = { ...createErrors, password: undefined };
  }

  function handleGenerateEditPassword() {
    editPassword = generateStrongPassword(16);
    editShowPassword = true;
    editErrors = { ...editErrors, password: undefined };
  }

  async function handleQuickActivateDomain() {
    const targetDomain = quickSiteDomain.trim().toLowerCase();
    if (!targetDomain || activatingDomain) return;

    activatingDomain = true;
    try {
      const res = await mailserverApi.createDomain({
        domain: targetDomain,
        webmail_enabled: true,
      });
      if (destroyed) return;
      cfBannerWarnings = res.warnings ?? [];
      if (res.cf_sync) {
        toast.success(
          `Domain ${res.domain.domain} aktif & ${res.cf_sync.created + res.cf_sync.updated} record DNS disinkronkan ke Cloudflare.`
        );
      } else {
        toast.success(
          `Domain ${res.domain.domain} aktif. Jalankan Sinkronkan DNS Cloudflare atau buka /webmail/ langsung.`
        );
      }
      onDomainsChanged();
      onSelectDomain(res.domain.id);
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal mengaktifkan domain dari situs panel.'));
      }
    } finally {
      if (!destroyed) activatingDomain = false;
    }
  }

  async function handleQuickSyncCloudflare() {
    const target = selectedDomain;
    if (!target || syncingCloudflare) return;
    syncingCloudflare = true;
    try {
      const res = await mailserverApi.syncCloudflare(target.id);
      if (destroyed || selectedDomainId !== target.id) return;
      cfBannerWarnings = res.result.warnings ?? [];
      toast.success(
        `DNS ${res.result.zone_name} tersinkron: ${res.result.created} dibuat, ${res.result.updated} diperbarui.`
      );
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menyinkronkan DNS ke Cloudflare.'));
      }
    } finally {
      if (!destroyed) syncingCloudflare = false;
    }
  }

  async function handleCreateMailbox() {
    const targetDomain = selectedDomain;
    if (!targetDomain || creatingMailbox) return;

    const errs: typeof createErrors = {};
    const localErr = validateLocalPart(createLocalPart);
    if (localErr) errs.localPart = localErr;

    const displayClean = createDisplayName.trim();
    if (/[\x00\r\n]/.test(displayClean) || displayClean.length > 120) {
      errs.displayName = 'Nama pengirim maksimal 120 karakter tanpa karakter kontrol.';
    }

    const pwErr = validatePasswordValue(createPassword, true);
    if (pwErr) errs.password = pwErr;

    const quotaErr = validateQuotaValue(createQuotaMB);
    if (quotaErr) errs.quotaMB = quotaErr;

    createErrors = errs;
    if (Object.keys(errs).length > 0 || createQuotaMB === null) return;

    creatingMailbox = true;
    const targetDomainId = targetDomain.id;
    const localPartClean = createLocalPart.trim().toLowerCase();

    try {
      const res = await mailserverApi.createMailbox(targetDomainId, {
        local_part: localPartClean,
        password: createPassword,
        display_name: displayClean || undefined,
        quota_mb: createQuotaMB,
      });
      if (destroyed) return;
      toast.success(`Akun email ${res.mailbox.email} berhasil dibuat.`);
      if (selectedDomainId === targetDomainId) {
        createLocalPart = '';
        createDisplayName = '';
        createPassword = '';
        createShowPassword = false;
        createErrors = {};
        void fetchMailboxes(targetDomainId);
      }
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal membuat akun email baru.'));
      }
    } finally {
      if (!destroyed) creatingMailbox = false;
    }
  }

  async function handleOpenSSO(mb: MailMailbox) {
    if (openingSSOId !== null) return;
    const mbDomain = domains.find((d) => d.id === mb.domain_id) ?? selectedDomain;
    if (!mbDomain || !mbDomain.webmail_enabled) {
      toast.error('Portal webmail belum diaktifkan untuk domain ini.');
      return;
    }

    openingSSOId = mb.id;
    try {
      const res = await mailserverApi.createMailboxSSO(mb.id);
      if (destroyed) return;
      // Gunakan sso_url hanya bila webmail & TLS aktif agar terhindar dari galat SSL sebelum sertifikat terbit
      const rawUrl =
        mbDomain.webmail_enabled && mbDomain.tls_enabled ? res.sso_url : res.fallback_url;
      const targetUrl = validateSSOUrl(rawUrl);
      if (!targetUrl) {
        toast.error('URL sesi SSO webmail tidak valid atau tidak aman.');
        return;
      }
      const win = window.open(targetUrl, '_blank', 'noopener,noreferrer');
      if (!win) {
        toast.warning('Tab baru diblokir browser. Izinkan pop-up untuk membuka Webmail SSO.');
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal membuka sesi Webmail SSO.'));
      }
    } finally {
      if (!destroyed) openingSSOId = null;
    }
  }

  function openEditModal(mb: MailMailbox) {
    editTarget = mb;
    editDisplayName = mb.display_name;
    editQuotaMB = mb.quota_mb;
    editActive = mb.active;
    editPassword = '';
    editShowPassword = false;
    editErrors = {};
  }

  async function handleSaveEdit() {
    const target = editTarget;
    if (!target || savingEdit) return;

    const errs: typeof editErrors = {};
    const displayClean = editDisplayName.trim();
    if (/[\x00\r\n]/.test(displayClean) || displayClean.length > 120) {
      errs.displayName = 'Nama pengirim maksimal 120 karakter tanpa karakter kontrol.';
    }

    const quotaErr = validateQuotaValue(editQuotaMB);
    if (quotaErr) errs.quotaMB = quotaErr;

    const pwErr = validatePasswordValue(editPassword, false);
    if (pwErr) errs.password = pwErr;

    editErrors = errs;
    if (Object.keys(errs).length > 0 || editQuotaMB === null) return;

    savingEdit = true;
    const targetDomainId = target.domain_id;

    try {
      const payload: {
        display_name: string;
        quota_mb: number;
        active: boolean;
        password?: string;
      } = {
        display_name: displayClean,
        quota_mb: editQuotaMB,
        active: editActive,
      };
      if (editPassword) {
        payload.password = editPassword;
      }
      const res = await mailserverApi.updateMailbox(target.id, payload);
      if (destroyed) return;
      editTarget = null;
      toast.success(`Akun email ${res.mailbox.email} berhasil diperbarui.`);
      if (selectedDomainId === targetDomainId) {
        void fetchMailboxes(targetDomainId);
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal memperbarui akun email.'));
      }
    } finally {
      if (!destroyed) savingEdit = false;
    }
  }

  function openDeleteModal(mb: MailMailbox) {
    deleteTarget = mb;
    purgeFiles = false;
  }

  async function handleConfirmDeleteMailbox() {
    const target = deleteTarget;
    if (!target || deletingMailbox) return;

    deletingMailbox = true;
    const targetDomainId = target.domain_id;
    const shouldPurge = purgeFiles;

    try {
      await mailserverApi.deleteMailbox(target.id, shouldPurge);
      if (destroyed) return;
      deleteTarget = null;
      toast.success(
        shouldPurge
          ? `Akun ${target.email} beserta berkas email fisik telah dihapus.`
          : `Akun ${target.email} berhasil dihapus.`
      );
      if (selectedDomainId === targetDomainId) {
        void fetchMailboxes(targetDomainId);
      }
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menghapus akun email.'));
      }
    } finally {
      if (!destroyed) deletingMailbox = false;
    }
  }

  async function handleCreateAlias() {
    const targetDomain = selectedDomain;
    if (!targetDomain || creatingAlias) return;

    const errs: typeof aliasErrors = {};
    const srcErr = validateLocalPart(aliasSourceLocal);
    if (srcErr) errs.source = srcErr;

    const dstErr = validateEmailAddress(aliasDestination);
    if (dstErr) errs.destination = dstErr;

    aliasErrors = errs;
    if (Object.keys(errs).length > 0) return;

    creatingAlias = true;
    const targetDomainId = targetDomain.id;

    try {
      const res = await mailserverApi.createAlias(targetDomainId, {
        source_local: aliasSourceLocal.trim().toLowerCase(),
        destination_email: aliasDestination.trim().toLowerCase(),
      });
      if (destroyed) return;
      toast.success(`Alias ${res.alias.source_email} → ${res.alias.destination_email} ditambahkan.`);
      if (selectedDomainId === targetDomainId) {
        aliasSourceLocal = '';
        aliasDestination = '';
        aliasErrors = {};
        void fetchMailboxes(targetDomainId);
      }
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menambahkan alias email.'));
      }
    } finally {
      if (!destroyed) creatingAlias = false;
    }
  }

  async function handleDeleteAlias(alias: MailAlias) {
    if (deletingAliasId !== null) return;
    const confirmed = await confirmDialog({
      title: `Hapus alias ${alias.source_email}?`,
      message: `Pesan ke ${alias.source_email} tidak lagi diteruskan ke ${alias.destination_email}.`,
      confirmText: 'Hapus Alias',
      tone: 'danger',
    });
    if (!confirmed || destroyed) return;

    deletingAliasId = alias.id;
    const targetDomainId = alias.domain_id;

    try {
      await mailserverApi.deleteAlias(alias.id);
      if (destroyed) return;
      toast.success(`Alias ${alias.source_email} dihapus.`);
      if (selectedDomainId === targetDomainId) {
        void fetchMailboxes(targetDomainId);
      }
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menghapus alias email.'));
      }
    } finally {
      if (!destroyed) deletingAliasId = null;
    }
  }
</script>

<div class="pg-mailserver-mailboxes">
  {#if !stackReady}
    <div class="alert alert--warning" role="alert">
      <i class="ri-server-line" aria-hidden="true"></i>
      <div>
        <strong>
          {stackInstalled ? 'Layanan Mail Server Belum Aktif' : 'Stack Mail Server Belum Terpasang'}
        </strong>
        <p>
          {stackInstalled
            ? 'Sebagian layanan Postfix/Dovecot/Rspamd sedang tidak aktif. Webmail tidak dapat memuat kotak masuk hingga Dovecot IMAP berjalan.'
            : 'Postfix, Dovecot, dan Rspamd belum terpasang di server ini. Anda tetap dapat menyiapkan domain dan akun email sekarang, tetapi Webmail baru bisa memuat kotak masuk setelah stack dipasang.'}
        </p>
      </div>
      {#if onOpenStackTab}
        <button
          type="button"
          class="btn btn--primary btn--sm"
          onclick={onOpenStackTab}
        >
          <i class="ri-download-cloud-2-line" aria-hidden="true"></i>
          <span>{stackInstalled ? 'Cek Status Stack' : 'Pasang Stack Mail Server'}</span>
        </button>
      {/if}
    </div>
  {/if}

  <!-- Toolbar pemilihan domain aktif -->
  <div class="mb-toolbar">
    <div class="mb-filter-group">
      <label class="field__label" for="mb-active-domain">Domain Email</label>
      <select
        id="mb-active-domain"
        class="select mb-domain-select"
        value={selectedDomainId}
        onchange={(e) => onSelectDomain(Number((e.currentTarget as HTMLSelectElement).value))}
        disabled={domains.length === 0}
      >
        {#if domains.length === 0}
          <option value={0}>Belum ada domain email</option>
        {:else}
          {#each domains as dom (dom.id)}
            <option value={dom.id}>{dom.domain}</option>
          {/each}
        {/if}
      </select>
    </div>

    {#if selectedDomain}
      <div class="mb-filter-group">
        <span class="badge badge--neutral">
          <i class="ri-mail-line" aria-hidden="true"></i>
          <span>{mailboxes.length} Akun</span>
        </span>
        <span class="badge badge--neutral">
          <i class="ri-arrow-right-up-line" aria-hidden="true"></i>
          <span>{aliases.length} Alias</span>
        </span>
        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={() => fetchMailboxes(selectedDomain.id)}
          disabled={loadingList}
        >
          {#if loadingList}
            <span class="spinner" aria-hidden="true"></span>
          {:else}
            <i class="ri-refresh-line" aria-hidden="true"></i>
          {/if}
          <span>Muat Ulang</span>
        </button>
      </div>
    {/if}
  </div>

  <!-- Kondisi kosong bila belum ada domain email sama sekali -->
  {#if domains.length === 0}
    <section class="mb-section-card">
      <div class="empty-state">
        <i class="ri-mail-add-line" aria-hidden="true"></i>
        <div class="empty-state__title">Belum ada domain email aktif</div>
        <p class="state__desc">
          Aktifkan langsung salah satu domain situs panel di bawah ini atau tambahkan domain baru melalui tab
          <strong>Domain &amp; DNS</strong>.
        </p>

        {#if unconfiguredSiteDomains.length > 0}
          <div class="mb-quick-activate">
            <div class="field mb-quick-activate__field">
              <label class="field__label" for="mb-empty-site-domain">Situs Panel Tersedia</label>
              <select
                id="mb-empty-site-domain"
                class="select"
                bind:value={quickSiteDomain}
                disabled={activatingDomain}
              >
                {#each unconfiguredSiteDomains as siteDom (siteDom)}
                  <option value={siteDom}>{siteDom}</option>
                {/each}
              </select>
            </div>
            <button
              type="button"
              class="btn btn--primary btn--sm"
              onclick={handleQuickActivateDomain}
              disabled={activatingDomain || !quickSiteDomain}
            >
              {#if activatingDomain}
                <span class="spinner" aria-hidden="true"></span>
                <span>Mengaktifkan...</span>
              {:else}
                <i class="ri-flashlight-line" aria-hidden="true"></i>
                <span>Aktifkan Domain dari Situs Panel</span>
              {/if}
            </button>
          </div>
        {/if}
      </div>
    </section>
  {:else if selectedDomain}
    <!-- Kartu Buat Akun Email (Gaya cPanel) -->
    <section class="mb-section-card" aria-label="Buat Akun Email">
      <div class="mb-section-head">
        <div>
          <h2 class="mb-section-title">Buat Akun Email (Gaya cPanel)</h2>
          <p class="field__hint">
            Cukup ketik nama pengguna — akhiran <code>@{selectedDomain.domain}</code> ditambahkan otomatis.
          </p>
        </div>
        <span class="badge {selectedDomain.active ? 'badge--success' : 'badge--warning'}">
          {selectedDomain.active ? 'Domain Aktif' : 'Domain Nonaktif'}
        </span>
      </div>

      {#if unconfiguredSiteDomains.length > 0}
        <div class="mb-quick-activate">
          <div class="field mb-quick-activate__field">
            <label class="field__label" for="mb-quick-site-domain">
              <span>Aktifkan Domain dari Situs Panel</span>
              <em>(1-klik)</em>
            </label>
            <select
              id="mb-quick-site-domain"
              class="select"
              bind:value={quickSiteDomain}
              disabled={activatingDomain}
            >
              {#each unconfiguredSiteDomains as siteDom (siteDom)}
                <option value={siteDom}>{siteDom}</option>
              {/each}
            </select>
          </div>
          <button
            type="button"
            class="btn btn--secondary btn--sm"
            onclick={handleQuickActivateDomain}
            disabled={activatingDomain || !quickSiteDomain}
          >
            {#if activatingDomain}
              <span class="spinner" aria-hidden="true"></span>
              <span>Mengaktifkan...</span>
            {:else}
              <i class="ri-add-circle-line" aria-hidden="true"></i>
              <span>Aktifkan Domain dari Situs Panel</span>
            {/if}
          </button>
        </div>
      {/if}

      <form
        class="mb-form-grid"
        onsubmit={(e) => {
          e.preventDefault();
          void handleCreateMailbox();
        }}
        novalidate
      >
        <div class="field">
          <label class="field__label" for="mb-create-local">Nama Pengguna Email</label>
          <div class="domain-suffix-group">
            <input
              id="mb-create-local"
              type="text"
              class="input domain-suffix-input"
              placeholder="info"
              autocomplete="off"
              bind:value={createLocalPart}
              oninput={() => (createErrors = { ...createErrors, localPart: undefined })}
              aria-invalid={createErrors.localPart ? 'true' : undefined}
              disabled={creatingMailbox}
            />
            <span class="domain-suffix-addon">@{selectedDomain.domain}</span>
          </div>
          {#if createErrors.localPart}
            <span class="field__error">{createErrors.localPart}</span>
          {/if}
        </div>

        <div class="field">
          <label class="field__label" for="mb-create-display">
            <span>Nama Pengirim</span>
            <em>(opsional)</em>
          </label>
          <input
            id="mb-create-display"
            type="text"
            class="input"
            placeholder="Tim Support"
            maxlength="120"
            bind:value={createDisplayName}
            oninput={() => (createErrors = { ...createErrors, displayName: undefined })}
            aria-invalid={createErrors.displayName ? 'true' : undefined}
            disabled={creatingMailbox}
          />
          {#if createErrors.displayName}
            <span class="field__error">{createErrors.displayName}</span>
          {/if}
        </div>

        <div class="field mb-form-full">
          <label class="field__label" for="mb-create-password">Kata Sandi</label>
          <div class="mb-password-row">
            <div class="mb-password-wrap">
              <input
                id="mb-create-password"
                type={createShowPassword ? 'text' : 'password'}
                class="input input--mono"
                placeholder="Minimal 8 karakter (maks 72 byte)"
                autocomplete="new-password"
                bind:value={createPassword}
                oninput={() => (createErrors = { ...createErrors, password: undefined })}
                aria-invalid={createErrors.password ? 'true' : undefined}
                disabled={creatingMailbox}
              />
              <button
                type="button"
                class="mb-pw-toggle"
                onclick={() => (createShowPassword = !createShowPassword)}
                aria-label={createShowPassword ? 'Sembunyikan kata sandi' : 'Tampilkan kata sandi'}
                title={createShowPassword ? 'Sembunyikan' : 'Tampilkan'}
              >
                <i
                  class={createShowPassword ? 'ri-eye-off-line' : 'ri-eye-line'}
                  aria-hidden="true"
                ></i>
              </button>
            </div>

            <div class="mb-password-actions">
              <button
                type="button"
                class="btn btn--secondary btn--sm"
                onclick={handleGenerateCreatePassword}
                disabled={creatingMailbox}
              >
                <i class="ri-key-2-line" aria-hidden="true"></i>
                <span>Buat Otomatis</span>
              </button>
              <button
                type="button"
                class="btn btn--secondary btn--sm"
                onclick={() => handleCopy('create-pw', createPassword, 'Kata sandi')}
                disabled={!createPassword}
              >
                <i
                  class={copiedKey === 'create-pw' ? 'ri-check-line' : 'ri-file-copy-line'}
                  aria-hidden="true"
                ></i>
                <span>{copiedKey === 'create-pw' ? 'Disalin' : 'Salin'}</span>
              </button>
            </div>
          </div>
          {#if createErrors.password}
            <span class="field__error">{createErrors.password}</span>
          {:else}
            <span class="field__hint">
              Generator memakai <code>crypto.getRandomValues</code> sepanjang 16 karakter aman tanpa
              <code>*</code>, <code>:</code>, atau tanda kutip.
            </span>
          {/if}
        </div>

        <div class="field mb-form-full">
          <label class="field__label" for="mb-create-quota">Kuota Penyimpanan (MB)</label>
          <div class="mb-quota-input-row">
            <input
              id="mb-create-quota"
              type="number"
              min="0"
              max={MAX_QUOTA_MB}
              step="1"
              class="input input--mono mb-quota-num"
              bind:value={createQuotaMB}
              oninput={() => (createErrors = { ...createErrors, quotaMB: undefined })}
              aria-invalid={createErrors.quotaMB ? 'true' : undefined}
              disabled={creatingMailbox}
            />
            <div class="mb-chip-row" role="group" aria-label="Preset kuota penyimpanan">
              {#each QUOTA_PRESETS as preset (preset.mb)}
                <button
                  type="button"
                  class="btn {createQuotaMB === preset.mb ? 'btn--primary' : 'btn--secondary'} btn--xs"
                  onclick={() => {
                    createQuotaMB = preset.mb;
                    createErrors = { ...createErrors, quotaMB: undefined };
                  }}
                  disabled={creatingMailbox}
                >
                  {preset.label}
                </button>
              {/each}
            </div>
          </div>
          {#if createErrors.quotaMB}
            <span class="field__error">{createErrors.quotaMB}</span>
          {/if}
        </div>

        <div class="mb-form-full mb-form-actions">
          <span class="field__hint">
            Kredensial dapat dibagikan langsung ke staf untuk login webmail atau klien IMAP/SMTP.
          </span>
          <button type="submit" class="btn btn--primary btn--sm" disabled={creatingMailbox}>
            {#if creatingMailbox}
              <span class="spinner" aria-hidden="true"></span>
              <span>Membuat Akun...</span>
            {:else}
              <i class="ri-user-add-line" aria-hidden="true"></i>
              <span>Buat Akun Email</span>
            {/if}
          </button>
        </div>
      </form>
    </section>

    <!-- Banner Informasi Akses Webmail -->
    <section class="mb-webmail-banner" aria-label="Info Akses Webmail">
      <div class="mb-webmail-info">
        <span class="mb-webmail-title">
          <i class="ri-mail-open-line" aria-hidden="true"></i>
          <span>Info Akses Webmail untuk {selectedDomain.domain}</span>
          {#if !selectedDomain.webmail_enabled}
            <span class="badge badge--warning">Webmail Nonaktif</span>
          {:else if !selectedDomain.tls_enabled}
            <span class="badge badge--info">SSO via Panel (/webmail/)</span>
          {/if}
        </span>

        <div class="mb-webmail-urls">
          {#if selectedDomain.webmail_enabled && webmailDomainUrl}
            <div class="mb-url-group">
              <a
                href={webmailDomainUrl}
                class={selectedDomain.tls_enabled ? 'btn btn--primary btn--xs' : 'mb-url-chip'}
                target="_blank"
                rel="noopener noreferrer"
                title="Subdomain webmail khusus (otomatis mengarahkan / ke /webmail/)"
              >
                <i class="ri-external-link-line" aria-hidden="true"></i>
                <span>{webmailDomainUrl}</span>
              </a>
              <button
                type="button"
                class="btn btn--ghost btn--xs"
                onclick={() => handleCopy('wm-url', webmailDomainUrl, 'URL Webmail domain')}
                aria-label="Salin URL Webmail domain"
                title="Salin URL Webmail domain"
              >
                <i
                  class={copiedKey === 'wm-url' ? 'ri-check-line' : 'ri-file-copy-line'}
                  aria-hidden="true"
                ></i>
              </button>
              <button
                type="button"
                class="btn btn--secondary btn--xs"
                onclick={handleQuickSyncCloudflare}
                disabled={syncingCloudflare}
                title="Sinkronkan DNS & Public Hostname Cloudflare Tunnel untuk subdomain webmail"
              >
                {#if syncingCloudflare}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Menyinkronkan...</span>
                {:else}
                  <i class="ri-cloud-line" aria-hidden="true"></i>
                  <span>Sync DNS Cloudflare</span>
                {/if}
              </button>
            </div>
          {/if}

          <!-- Jalur /webmail/ di origin panel selalu siap dibuka langsung tanpa menunggu propagasi DNS/TLS -->
          <div class="mb-url-group">
            <a
              href="/webmail/"
              class={selectedDomain.tls_enabled ? 'mb-url-chip' : 'btn btn--primary btn--xs'}
              target="_blank"
              rel="noopener noreferrer"
              title="Buka portal Webmail sekarang melalui origin panel"
            >
              <i class="ri-mail-open-line" aria-hidden="true"></i>
              <span>Buka Webmail (/webmail/)</span>
            </a>
            <button
              type="button"
              class="btn btn--ghost btn--xs"
              onclick={() => handleCopy('wm-fallback', webmailFallbackUrl, 'URL Webmail panel')}
              aria-label="Salin URL Webmail panel"
              title="Salin URL Webmail panel"
            >
              <i
                class={copiedKey === 'wm-fallback' ? 'ri-check-line' : 'ri-file-copy-line'}
                aria-hidden="true"
              ></i>
            </button>
          </div>
        </div>
      </div>

      {#if selectedDomain.webmail_enabled && !selectedDomain.tls_enabled}
        <span class="field__hint">
          Jika <code>{selectedDomain.webmail_hostname || `webmail.${selectedDomain.domain}`}</code>
          menampilkan NXDOMAIN, klik <strong>Sync DNS Cloudflare</strong> (atau tambahkan CNAME/A
          subdomain) — selama DNS belum aktif, klik <strong>Buka Webmail (/webmail/)</strong> di atas
          agar langsung terbuka.
        </span>
      {/if}

      {#if cfBannerWarnings.length > 0}
        <div class="alert alert--warning" role="status">
          <i class="ri-information-line" aria-hidden="true"></i>
          <div>
            {#each cfBannerWarnings as warn (warn)}
              <div>{warn}</div>
            {/each}
          </div>
        </div>
      {/if}
    </section>

    <!-- Daftar Akun Email (Mailbox Table) -->
    <section class="mb-section-card" aria-label="Daftar Akun Email">
      <div class="mb-section-head">
        <h2 class="mb-section-title">Daftar Akun Email ({mailboxes.length})</h2>
      </div>

      {#if listError}
        <div class="alert alert--danger" role="alert">
          <i class="ri-error-warning-line" aria-hidden="true"></i>
          <span>{listError}</span>
        </div>
      {/if}

      {#if loadingList && mailboxes.length === 0}
        <div class="state state--loading">
          <span class="spinner" aria-hidden="true"></span>
          <span class="state__desc">Memuat daftar akun email...</span>
        </div>
      {:else if !listError && mailboxes.length === 0}
        <div class="empty-state">
          <i class="ri-inbox-line" aria-hidden="true"></i>
          <div class="empty-state__title">Belum ada akun email untuk {selectedDomain.domain}</div>
          <p class="state__desc">
            Gunakan formulir Buat Akun Email di atas untuk menambahkan mailbox pertama.
          </p>
        </div>
      {:else if mailboxes.length > 0}
        <div class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>Akun Email</th>
                <th>Status</th>
                <th>Kuota Penyimpanan</th>
                <th>Aksi</th>
              </tr>
            </thead>
            <tbody>
              {#each mailboxes as mb (mb.id)}
                {@const pct = quotaPercent(mb)}
                {@const isUnlimited = mb.quota_mb <= 0}
                <tr>
                  <td>
                    <div class="mb-email-cell">
                      <span class="mb-email-addr">{mb.email}</span>
                      {#if mb.display_name}
                        <span class="mb-display-name">{mb.display_name}</span>
                      {/if}
                    </div>
                  </td>
                  <td>
                    <span class="badge {mb.active ? 'badge--success' : 'badge--neutral'}">
                      {mb.active ? 'Aktif' : 'Nonaktif'}
                    </span>
                  </td>
                  <td>
                    <div class="quota-cell">
                      <div class="quota-meta">
                        <span>{formatBytes(mb.used_bytes)} / {formatQuotaLimit(mb.quota_mb)}</span>
                        {#if !isUnlimited}
                          <span class={pct >= 90 ? 'mb-quota-text-danger' : ''}>{pct}%</span>
                        {/if}
                      </div>
                      <div
                        class="quota-bar"
                        role="progressbar"
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={isUnlimited ? 0 : pct}
                        aria-label="Pemakaian kuota {mb.email}"
                      >
                        <div
                          class="quota-bar__fill {isUnlimited ? '' : quotaBarClass(pct)}"
                          style="--w: {isUnlimited ? 0 : pct}%"
                        ></div>
                      </div>
                    </div>
                  </td>
                  <td>
                    <div class="mb-row-actions">
                      <button
                        type="button"
                        class="btn btn--primary btn--xs"
                        onclick={() => handleOpenSSO(mb)}
                        disabled={openingSSOId !== null || !mb.active || !selectedDomain.webmail_enabled}
                        title={!selectedDomain.webmail_enabled
                          ? 'Portal webmail nonaktif pada domain ini'
                          : !mb.active
                            ? 'Aktifkan akun terlebih dahulu untuk login Webmail'
                            : 'Login instan ke portal Webmail tanpa mengetik kata sandi'}
                      >
                        {#if openingSSOId === mb.id}
                          <span class="spinner" aria-hidden="true"></span>
                          <span>Membuka...</span>
                        {:else}
                          <i class="ri-mail-open-line" aria-hidden="true"></i>
                          <span>Buka Webmail</span>
                        {/if}
                      </button>

                      <button
                        type="button"
                        class="btn btn--secondary btn--xs"
                        onclick={() => openEditModal(mb)}
                      >
                        <i class="ri-edit-line" aria-hidden="true"></i>
                        <span>Edit</span>
                      </button>

                      <button
                        type="button"
                        class="btn btn--danger btn--xs"
                        onclick={() => openDeleteModal(mb)}
                      >
                        <i class="ri-delete-bin-line" aria-hidden="true"></i>
                        <span>Hapus</span>
                      </button>
                    </div>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>

    <!-- Bagian Alias & Forwarder -->
    <section class="mb-section-card" aria-label="Alias dan Forwarder Email">
      <div class="mb-section-head">
        <div>
          <h2 class="mb-section-title">Alias &amp; Forwarder ({aliases.length})</h2>
          <p class="field__hint">
            Teruskan email masuk dari satu alamat di <code>{selectedDomain.domain}</code> ke alamat lain tanpa mailbox terpisah.
          </p>
        </div>
      </div>

      <form
        class="mb-alias-form"
        onsubmit={(e) => {
          e.preventDefault();
          void handleCreateAlias();
        }}
        novalidate
      >
        <div class="field">
          <label class="field__label" for="mb-alias-source">Alamat Sumber</label>
          <div class="domain-suffix-group">
            <input
              id="mb-alias-source"
              type="text"
              class="input domain-suffix-input"
              placeholder="sales"
              autocomplete="off"
              bind:value={aliasSourceLocal}
              oninput={() => (aliasErrors = { ...aliasErrors, source: undefined })}
              aria-invalid={aliasErrors.source ? 'true' : undefined}
              disabled={creatingAlias}
            />
            <span class="domain-suffix-addon">@{selectedDomain.domain}</span>
          </div>
          {#if aliasErrors.source}
            <span class="field__error">{aliasErrors.source}</span>
          {/if}
        </div>

        <div class="mb-alias-arrow-col" aria-hidden="true">
          <i class="ri-arrow-right-line"></i>
        </div>

        <div class="field">
          <label class="field__label" for="mb-alias-dest">Alamat Tujuan</label>
          <input
            id="mb-alias-dest"
            type="email"
            class="input input--mono"
            placeholder="tujuan@domainlain.com"
            autocomplete="off"
            bind:value={aliasDestination}
            oninput={() => (aliasErrors = { ...aliasErrors, destination: undefined })}
            aria-invalid={aliasErrors.destination ? 'true' : undefined}
            disabled={creatingAlias}
          />
          {#if aliasErrors.destination}
            <span class="field__error">{aliasErrors.destination}</span>
          {/if}
        </div>

        <button type="submit" class="btn btn--primary btn--sm" disabled={creatingAlias}>
          {#if creatingAlias}
            <span class="spinner" aria-hidden="true"></span>
            <span>Menambah...</span>
          {:else}
            <i class="ri-add-line" aria-hidden="true"></i>
            <span>Tambah Alias</span>
          {/if}
        </button>
      </form>

      {#if loadingList && aliases.length === 0}
        <div class="state state--loading">
          <span class="spinner" aria-hidden="true"></span>
          <span class="state__desc">Memuat daftar alias dan forwarder...</span>
        </div>
      {:else if !loadingList && !listError && aliases.length === 0}
        <div class="empty-state">
          <i class="ri-share-forward-line" aria-hidden="true"></i>
          <div class="empty-state__title">Belum ada alias atau forwarder aktif</div>
          <p class="state__desc">
            Tambahkan pemetaan di atas untuk meneruskan email ke alamat internal maupun eksternal.
          </p>
        </div>
      {:else if aliases.length > 0}
        <div class="table-wrap">
          <table class="table table--dense">
            <thead>
              <tr>
                <th>Alur Penerusan</th>
                <th>Status</th>
                <th>Aksi</th>
              </tr>
            </thead>
            <tbody>
              {#each aliases as alias (alias.id)}
                <tr>
                  <td>
                    <span class="alias-flow">
                      <span>{alias.source_email}</span>
                      <i class="ri-arrow-right-line alias-arrow" aria-hidden="true"></i>
                      <span>{alias.destination_email}</span>
                    </span>
                  </td>
                  <td>
                    <span class="badge {alias.active ? 'badge--success' : 'badge--neutral'}">
                      {alias.active ? 'Aktif' : 'Nonaktif'}
                    </span>
                  </td>
                  <td>
                    <div class="mb-row-actions">
                      <button
                        type="button"
                        class="btn btn--danger btn--xs"
                        onclick={() => handleDeleteAlias(alias)}
                        disabled={deletingAliasId === alias.id}
                        aria-label="Hapus alias {alias.source_email}"
                        title="Hapus alias"
                      >
                        {#if deletingAliasId === alias.id}
                          <span class="spinner" aria-hidden="true"></span>
                        {:else}
                          <i class="ri-delete-bin-line" aria-hidden="true"></i>
                        {/if}
                        <span>Hapus</span>
                      </button>
                    </div>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}

      <div class="mb-catchall-note">
        <span>
          <i class="ri-route-line" aria-hidden="true"></i>
          Target <strong>Catch-All</strong> saat ini:
          {#if selectedDomain.catch_all_target}
            <code class="ms-mono-chip">{selectedDomain.catch_all_target}</code>
          {:else}
            <span class="badge badge--neutral">Tidak aktif</span>
          {/if}
        </span>
        <span>Ubah pengaturan Catch-All melalui tab <strong>Domain &amp; DNS</strong>.</span>
      </div>
    </section>
  {/if}
</div>

<!-- Modal Edit Akun Email (Ubah Nama, Sandi, Kuota, & Status) -->
<Modal
  open={Boolean(editTarget)}
  title={editTarget ? `Edit Akun ${editTarget.email}` : 'Edit Akun Email'}
  subtitle="Perbarui nama pengirim, kuota penyimpanan, status aktif, atau setel ulang kata sandi."
  size="md"
  onclose={() => {
    if (!savingEdit) editTarget = null;
  }}
>
  {#if editTarget}
    <form
      id="mb-edit-form"
      class="mb-stack"
      onsubmit={(e) => {
        e.preventDefault();
        void handleSaveEdit();
      }}
      novalidate
    >
      <div class="field">
        <label class="field__label" for="mb-edit-display">Nama Pengirim</label>
        <input
          id="mb-edit-display"
          type="text"
          class="input"
          placeholder="Nama pengirim opsional"
          maxlength="120"
          bind:value={editDisplayName}
          oninput={() => (editErrors = { ...editErrors, displayName: undefined })}
          aria-invalid={editErrors.displayName ? 'true' : undefined}
          disabled={savingEdit}
        />
        {#if editErrors.displayName}
          <span class="field__error">{editErrors.displayName}</span>
        {/if}
      </div>

      <div class="field">
        <label class="field__label" for="mb-edit-quota">Kuota Penyimpanan (MB)</label>
        <div class="mb-quota-input-row">
          <input
            id="mb-edit-quota"
            type="number"
            min="0"
            max={MAX_QUOTA_MB}
            step="1"
            class="input input--mono mb-quota-num"
            bind:value={editQuotaMB}
            oninput={() => (editErrors = { ...editErrors, quotaMB: undefined })}
            aria-invalid={editErrors.quotaMB ? 'true' : undefined}
            disabled={savingEdit}
          />
          <div class="mb-chip-row" role="group" aria-label="Preset kuota ubah akun">
            {#each QUOTA_PRESETS as preset (preset.mb)}
              <button
                type="button"
                class="btn {editQuotaMB === preset.mb ? 'btn--primary' : 'btn--secondary'} btn--xs"
                onclick={() => {
                  editQuotaMB = preset.mb;
                  editErrors = { ...editErrors, quotaMB: undefined };
                }}
                disabled={savingEdit}
              >
                {preset.label}
              </button>
            {/each}
          </div>
        </div>
        {#if editErrors.quotaMB}
          <span class="field__error">{editErrors.quotaMB}</span>
        {/if}
      </div>

      <div class="field">
        <label class="field__label" for="mb-edit-password">
          <span>Kata Sandi Baru</span>
          <em>(kosongkan bila tidak ingin mengubah)</em>
        </label>
        <div class="mb-password-row">
          <div class="mb-password-wrap">
            <input
              id="mb-edit-password"
              type={editShowPassword ? 'text' : 'password'}
              class="input input--mono"
              placeholder="Kosongkan untuk mempertahankan sandi lama"
              autocomplete="new-password"
              bind:value={editPassword}
              oninput={() => (editErrors = { ...editErrors, password: undefined })}
              aria-invalid={editErrors.password ? 'true' : undefined}
              disabled={savingEdit}
            />
            <button
              type="button"
              class="mb-pw-toggle"
              onclick={() => (editShowPassword = !editShowPassword)}
              aria-label={editShowPassword ? 'Sembunyikan kata sandi baru' : 'Tampilkan kata sandi baru'}
              title={editShowPassword ? 'Sembunyikan' : 'Tampilkan'}
            >
              <i
                class={editShowPassword ? 'ri-eye-off-line' : 'ri-eye-line'}
                aria-hidden="true"
              ></i>
            </button>
          </div>
          <div class="mb-password-actions">
            <button
              type="button"
              class="btn btn--secondary btn--sm"
              onclick={handleGenerateEditPassword}
              disabled={savingEdit}
            >
              <i class="ri-key-2-line" aria-hidden="true"></i>
              <span>Buat Otomatis</span>
            </button>
            <button
              type="button"
              class="btn btn--secondary btn--sm"
              onclick={() => handleCopy('edit-pw', editPassword, 'Kata sandi baru')}
              disabled={!editPassword}
            >
              <i
                class={copiedKey === 'edit-pw' ? 'ri-check-line' : 'ri-file-copy-line'}
                aria-hidden="true"
              ></i>
              <span>{copiedKey === 'edit-pw' ? 'Disalin' : 'Salin'}</span>
            </button>
          </div>
        </div>
        {#if editErrors.password}
          <span class="field__error">{editErrors.password}</span>
        {/if}
      </div>

      <label class="mb-check-row">
        <input type="checkbox" bind:checked={editActive} disabled={savingEdit} />
        <span class="mb-check-copy">
          <span class="mb-check-title">Akun email aktif</span>
          <span class="mb-check-desc">
            Menonaktifkan akun akan memblokir login IMAP/SMTP/Webmail tanpa menghapus email yang sudah tersimpan.
          </span>
        </span>
      </label>
    </form>
  {/if}

  {#snippet footer()}
    <button
      type="button"
      class="btn btn--ghost btn--sm"
      onclick={() => (editTarget = null)}
      disabled={savingEdit}
    >
      Batal
    </button>
    <button type="submit" form="mb-edit-form" class="btn btn--primary btn--sm" disabled={savingEdit}>
      {#if savingEdit}
        <span class="spinner" aria-hidden="true"></span>
        <span>Menyimpan...</span>
      {:else}
        <i class="ri-save-3-line" aria-hidden="true"></i>
        <span>Simpan Perubahan</span>
      {/if}
    </button>
  {/snippet}
</Modal>

<!-- Modal Konfirmasi Hapus Akun Email dengan opsi hapus Maildir fisik -->
<Modal
  open={Boolean(deleteTarget)}
  title={deleteTarget ? `Hapus Akun "${deleteTarget.email}"?` : 'Hapus Akun Email'}
  size="sm"
  onclose={() => {
    if (!deletingMailbox) deleteTarget = null;
  }}
>
  {#if deleteTarget}
    <div class="mb-stack">
      <div class="alert alert--danger" role="alert">
        <i class="ri-alarm-warning-line" aria-hidden="true"></i>
        <span>
          Akun <strong>{deleteTarget.email}</strong> akan dihapus dari konfigurasi Postfix dan Dovecot.
        </span>
      </div>

      <label class="mb-check-row is-danger">
        <input type="checkbox" bind:checked={purgeFiles} disabled={deletingMailbox} />
        <span class="mb-check-copy">
          <span class="mb-check-title">Hapus juga berkas email fisik (Maildir)</span>
          <span class="mb-check-desc">
            Tindakan permanen: seluruh pesan yang tersimpan pada disk server untuk akun ini akan ikut dihapus.
          </span>
        </span>
      </label>
    </div>
  {/if}

  {#snippet footer()}
    <button
      type="button"
      class="btn btn--ghost btn--sm"
      onclick={() => (deleteTarget = null)}
      disabled={deletingMailbox}
    >
      Batal
    </button>
    <button
      type="button"
      class="btn btn--danger btn--sm"
      onclick={handleConfirmDeleteMailbox}
      disabled={deletingMailbox}
    >
      {#if deletingMailbox}
        <span class="spinner" aria-hidden="true"></span>
        <span>Menghapus...</span>
      {:else}
        <i class="ri-delete-bin-line" aria-hidden="true"></i>
        <span>Hapus Akun Email</span>
      {/if}
    </button>
  {/snippet}
</Modal>
