<script lang="ts">
  import { onDestroy } from 'svelte';
  import Modal from '../../lib/components/ui/Modal.svelte';
  import { mailserverApi } from '../../lib/mailserver/client';
  import type {
    CloudflareSyncResult,
    DMARCAlignment,
    DMARCPolicy,
    DNSRecordSpec,
    HealthCheckItem,
    HealthReport,
    MailDomain,
    SPFPolicy,
  } from '../../lib/mailserver/types';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { toast } from '../../lib/stores/toast.svelte';
  import { copyText, safeExternalUrl } from '../../lib/utils/browser';
  import { formatDate, formatDateTime } from '../../lib/utils/format';
  import '../../styles/pages/mailserver/domains.css';

  interface Props {
    domains: MailDomain[];
    availableSiteDomains: string[];
    selectedDomainId: number;
    onSelectDomain: (id: number) => void;
    onDomainsChanged: () => void;
  }

  let {
    domains,
    availableSiteDomains,
    selectedDomainId,
    onSelectDomain,
    onDomainsChanged,
  }: Props = $props();

  const DMARC_STAGES: Array<{
    value: DMARCPolicy;
    step: string;
    title: string;
    badge: string;
    badgeClass: string;
    desc: string;
  }> = [
    {
      value: 'none',
      step: 'Tahap 1',
      title: 'Pantau (p=none)',
      badge: 'Aman Awal',
      badgeClass: 'badge--warning',
      desc: 'Tidak menolak email. Kumpulkan laporan agregat DMARC untuk memetakan semua sumber pengirim sah.',
    },
    {
      value: 'quarantine',
      step: 'Tahap 2',
      title: 'Karantina (p=quarantine)',
      badge: 'Transisi',
      badgeClass: 'badge--info',
      desc: 'Email yang gagal SPF/DKIM diarahkan ke folder Spam. Disarankan mulai bertahap dengan pct 10–25%.',
    },
    {
      value: 'reject',
      step: 'Tahap 3',
      title: 'Tolak Ketat (p=reject)',
      badge: 'Maksimal',
      badgeClass: 'badge--success',
      desc: 'Email spoofing yang gagal verifikasi langsung ditolak penerima untuk perlindungan domain penuh.',
    },
  ];

  // Pola validasi domain include SPF (selaras dengan internal/mailserver/validate.go)
  const SPF_INCLUDE_RE =
    /^[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?(?:\.[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?)+$/i;
  const BASIC_EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
  const BASIC_DOMAIN_RE = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}$/i;

  // State modal tambah domain
  let addModalOpen = $state(false);
  let addSitePreset = $state('');
  let addDomain = $state('');
  let addMailHost = $state('');
  let addWebmailHost = $state('');
  let addMailHostTouched = $state(false);
  let addWebmailHostTouched = $state(false);
  let addWebmailEnabled = $state(true);
  let addingDomain = $state(false);
  let addErrors = $state<{ domain?: string; mailHost?: string; webmailHost?: string }>({});
  let createWarnings = $state<string[]>([]);

  // State modal hapus domain
  let deleteTarget = $state<MailDomain | null>(null);
  let purgeMaildir = $state(false);
  let deletingDomain = $state(false);

  // State data DNS & skor kesehatan deliverability
  let dnsRecords = $state<DNSRecordSpec[]>([]);
  let dnsHealth = $state<HealthReport | null>(null);
  let dnsLoading = $state(false);
  let dnsCheckingLive = $state(false);
  let dnsError = $state('');
  let dnsAbort: AbortController | null = null;
  let dnsSeq = 0;
  let destroyed = false;

  // State aksi toolbar DNS
  let syncingCF = $state(false);
  let cfSyncResult = $state<CloudflareSyncResult | null>(null);
  let syncingVhost = $state(false);
  let issuingTLS = $state(false);
  let rotatingDKIM = $state(false);
  let copiedKey = $state('');
  let copyTimer: ReturnType<typeof setTimeout> | null = null;

  // State wizard kebijakan SPF & DMARC
  let hydratedDomainId = $state(0);
  let policyDirty = $state(false);
  let savingPolicy = $state(false);
  let spfPolicy = $state<SPFPolicy>('~all');
  let spfIncludesText = $state('');
  let dmarcPolicy = $state<DMARCPolicy>('none');
  let dmarcPct = $state(100);
  let dmarcAdkim = $state<DMARCAlignment>('r');
  let dmarcAspf = $state<DMARCAlignment>('r');
  let dmarcRua = $state('');
  let dmarcRuf = $state('');
  let catchAllTarget = $state('');
  let webmailEnabled = $state(true);
  let policyErrors = $state<{
    spfIncludes?: string;
    dmarcPct?: string;
    dmarcRua?: string;
    dmarcRuf?: string;
    catchAll?: string;
  }>({});

  const selectedDomain = $derived(domains.find((d) => d.id === selectedDomainId) ?? null);
  const existingDomainSet = $derived(new Set(domains.map((d) => d.domain.toLowerCase())));

  // Hitung server IP acuan dari laporan kesehatan DNS atau record A mail
  const referenceServerIP = $derived.by(() => {
    if (dnsHealth?.server_ip) return dnsHealth.server_ip;
    const mailARec = dnsRecords.find(
      (r) =>
        r.type.toUpperCase() === 'A' &&
        selectedDomain &&
        r.fqdn.toLowerCase() === selectedDomain.mail_hostname.toLowerCase()
    );
    return mailARec?.value ?? '';
  });

  // Parsing daftar include SPF dan deteksi entri tidak valid secara langsung
  const parsedIncludes = $derived.by(() => {
    const valid: string[] = [];
    const invalid: string[] = [];
    const seen = new Set<string>();
    for (const raw of spfIncludesText.split(',')) {
      const clean = raw.trim().toLowerCase().replace(/\.$/, '');
      if (!clean) continue;
      if (
        clean.includes('..') ||
        clean.length > 253 ||
        clean === 'localhost' ||
        clean.endsWith('.localhost') ||
        !SPF_INCLUDE_RE.test(clean)
      ) {
        invalid.push(raw.trim());
        continue;
      }
      if (!seen.has(clean)) {
        seen.add(clean);
        valid.push(clean);
      }
    }
    return { valid, invalid };
  });

  // Pratinjau string TXT SPF real-time (identik dengan BuildSPFValue di backend)
  const spfPreview = $derived.by(() => {
    const parts = ['v=spf1', 'mx', 'a'];
    const ip = referenceServerIP.trim();
    if (ip) {
      parts.push(ip.includes(':') ? `ip6:${ip}` : `ip4:${ip}`);
    }
    for (const inc of parsedIncludes.valid) {
      parts.push(`include:${inc}`);
    }
    const pol = spfPolicy === '-all' || spfPolicy === '?all' ? spfPolicy : '~all';
    parts.push(pol);
    return parts.join(' ');
  });

  // Estimasi jumlah DNS lookup SPF (mx + a + include unik; batas RFC 7208 adalah 10)
  const spfLookupCount = $derived(2 + parsedIncludes.valid.length);

  // Pratinjau string TXT DMARC real-time (identik dengan BuildDMARCValue di backend)
  const dmarcPreview = $derived.by(() => {
    const pol =
      dmarcPolicy === 'quarantine' || dmarcPolicy === 'reject' ? dmarcPolicy : 'none';
    const adkim = dmarcAdkim === 's' ? 's' : 'r';
    const aspf = dmarcAspf === 's' ? 's' : 'r';
    const pctNum = Math.min(100, Math.max(1, Number.isFinite(dmarcPct) ? Math.round(dmarcPct) : 100));
    const parts = ['v=DMARC1', `p=${pol}`, `adkim=${adkim}`, `aspf=${aspf}`, `pct=${pctNum}`];
    const rua = normalizeMailtoPreview(dmarcRua);
    const ruf = normalizeMailtoPreview(dmarcRuf);
    if (rua) parts.push(`rua=${rua}`);
    if (ruf) parts.push(`ruf=${ruf}`);
    return parts.join('; ');
  });

  // Muat ulang DNS & sinkronkan form kebijakan setiap kali domain terpilih berubah
  $effect(() => {
    const dom = selectedDomain;
    if (!dom) {
      dnsAbort?.abort();
      dnsAbort = null;
      dnsRecords = [];
      dnsHealth = null;
      dnsError = '';
      hydratedDomainId = 0;
      cfSyncResult = null;
      return;
    }

    if (dom.id !== hydratedDomainId) {
      hydratedDomainId = dom.id;
      hydratePolicyForm(dom);
      // Kosongkan data DNS & hasil sinkronisasi domain sebelumnya agar tidak tampil sekilas saat berpindah
      dnsRecords = [];
      dnsHealth = null;
      dnsError = '';
      cfSyncResult = null;
      void fetchDomainDNS(dom.id, false);
    } else if (!policyDirty) {
      hydratePolicyForm(dom);
    }
  });

  onDestroy(() => {
    destroyed = true;
    dnsAbort?.abort();
    if (copyTimer) clearTimeout(copyTimer);
  });

  function extractError(err: unknown, fallback: string): string {
    if (err && typeof err === 'object' && 'message' in err) {
      const msg = String((err as { message?: unknown }).message ?? '').trim();
      if (msg) return msg;
    }
    return fallback;
  }

  function normalizeMailtoPreview(raw: string): string {
    const trimmed = raw.trim();
    if (!trimmed) return '';
    const addr = trimmed.toLowerCase().startsWith('mailto:') ? trimmed.slice(7).trim() : trimmed;
    if (!BASIC_EMAIL_RE.test(addr)) return '';
    return `mailto:${addr.toLowerCase()}`;
  }

  function hydratePolicyForm(dom: MailDomain) {
    spfPolicy = dom.spf_policy || '~all';
    spfIncludesText = dom.spf_includes || '';
    dmarcPolicy = dom.dmarc_policy || 'none';
    dmarcPct = dom.dmarc_pct >= 1 && dom.dmarc_pct <= 100 ? dom.dmarc_pct : 100;
    dmarcAdkim = dom.dmarc_adkim === 's' ? 's' : 'r';
    dmarcAspf = dom.dmarc_aspf === 's' ? 's' : 'r';
    dmarcRua = dom.dmarc_rua || '';
    dmarcRuf = dom.dmarc_ruf || '';
    catchAllTarget = dom.catch_all_target || '';
    webmailEnabled = dom.webmail_enabled;
    policyDirty = false;
    policyErrors = {};
  }

  async function fetchDomainDNS(domainId: number, checkPort25: boolean) {
    dnsAbort?.abort();
    const controller = new AbortController();
    dnsAbort = controller;
    const reqId = ++dnsSeq;

    if (checkPort25) dnsCheckingLive = true;
    else dnsLoading = true;
    dnsError = '';

    try {
      const res = await mailserverApi.getDomainDNS(domainId, checkPort25, controller.signal);
      if (reqId !== dnsSeq || controller.signal.aborted) return;
      dnsRecords = res.records ?? [];
      dnsHealth = res.health ?? null;
      if (checkPort25) {
        toast.success(`Pemeriksaan DNS live selesai (Skor ${res.health.score}/100, Grade ${res.health.grade}).`);
      }
    } catch (err) {
      if (controller.signal.aborted || reqId !== dnsSeq) return;
      dnsError = extractError(err, 'Gagal memeriksa record DNS dan kesehatan deliverability domain.');
    } finally {
      if (reqId === dnsSeq) {
        dnsLoading = false;
        dnsCheckingLive = false;
      }
    }
  }

  function dmarcBadgeClass(policy: string): string {
    if (policy === 'reject') return 'badge--success';
    if (policy === 'quarantine') return 'badge--info';
    return 'badge--warning';
  }

  function scoreRingClass(score: number): string {
    if (score >= 80) return 'is-good';
    if (score >= 50) return 'is-warn';
    return 'is-bad';
  }

  function checkItemClass(status: string): string {
    if (status === 'pass') return 'is-pass';
    if (status === 'warn') return 'is-warn';
    if (status === 'fail') return 'is-fail';
    return '';
  }

  function checkItemIcon(status: string): string {
    if (status === 'pass') return 'ri-checkbox-circle-line';
    if (status === 'warn') return 'ri-error-warning-line';
    if (status === 'fail') return 'ri-close-circle-line';
    return 'ri-information-line';
  }

  function checkBadgeClass(status: string): string {
    if (status === 'pass') return 'badge--success';
    if (status === 'warn') return 'badge--warning';
    if (status === 'fail') return 'badge--danger';
    return 'badge--neutral';
  }

  function checkStatusLabel(item: HealthCheckItem): string {
    if (item.status === 'pass') return 'Lulus';
    if (item.status === 'warn') return 'Perlu Cek';
    if (item.status === 'fail') return 'Gagal';
    if (item.status === 'skip') return 'Dilewati';
    return 'Info';
  }

  function isMailARecord(rec: DNSRecordSpec): boolean {
    if (!selectedDomain) return false;
    return (
      rec.type.toUpperCase() === 'A' &&
      rec.fqdn.toLowerCase() === selectedDomain.mail_hostname.toLowerCase()
    );
  }

  function getWebmailHref(dom: MailDomain): string | null {
    if (!dom.webmail_enabled) return null;
    const raw = dom.webmail_url || (dom.webmail_hostname ? `https://${dom.webmail_hostname}/webmail/` : '');
    return raw ? safeExternalUrl(raw) : null;
  }

  async function handleCopy(key: string, value: string, label: string) {
    try {
      await copyText(value);
      copiedKey = key;
      if (copyTimer) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => {
        if (copiedKey === key) copiedKey = '';
      }, 2000);
      toast.success(`${label} disalin ke clipboard.`);
    } catch {
      toast.error('Tidak dapat menyalin teks ke clipboard.');
    }
  }

  // Handler modal Tambah Domain Mail
  function openAddModal() {
    addSitePreset = '';
    addDomain = '';
    addMailHost = '';
    addWebmailHost = '';
    addMailHostTouched = false;
    addWebmailHostTouched = false;
    addWebmailEnabled = true;
    addErrors = {};
    addModalOpen = true;
  }

  function applyDomainDefaults(raw: string) {
    const clean = raw.trim().toLowerCase().replace(/\.$/, '');
    if (!clean) {
      if (!addMailHostTouched) addMailHost = '';
      if (!addWebmailHostTouched) addWebmailHost = '';
      return;
    }
    if (!addMailHostTouched) addMailHost = `mail.${clean}`;
    if (!addWebmailHostTouched) addWebmailHost = `webmail.${clean}`;
  }

  function handlePresetSelect() {
    if (!addSitePreset) return;
    addDomain = addSitePreset;
    addMailHostTouched = false;
    addWebmailHostTouched = false;
    applyDomainDefaults(addSitePreset);
    addErrors = {};
  }

  async function handleCreateDomain() {
    if (addingDomain) return;
    const domainVal = addDomain.trim().toLowerCase().replace(/\.$/, '');
    const mailVal = addMailHost.trim().toLowerCase().replace(/\.$/, '');
    const webmailVal = addWebmailHost.trim().toLowerCase().replace(/\.$/, '');
    const errs: typeof addErrors = {};

    if (!domainVal || !BASIC_DOMAIN_RE.test(domainVal)) {
      errs.domain = 'Masukkan nama domain yang valid (contoh: contoh.com).';
    }
    if (mailVal && !BASIC_DOMAIN_RE.test(mailVal)) {
      errs.mailHost = 'Format mail hostname tidak valid (contoh: mail.contoh.com).';
    }
    if (addWebmailEnabled && webmailVal && !BASIC_DOMAIN_RE.test(webmailVal)) {
      errs.webmailHost = 'Format webmail hostname tidak valid (contoh: webmail.contoh.com).';
    }
    addErrors = errs;
    if (Object.keys(errs).length > 0) return;

    addingDomain = true;
    try {
      const res = await mailserverApi.createDomain({
        domain: domainVal,
        mail_hostname: mailVal || undefined,
        webmail_hostname: webmailVal || undefined,
        webmail_enabled: addWebmailEnabled,
      });
      createWarnings = res.warnings ?? [];
      addModalOpen = false;
      toast.success(`Domain email ${res.domain.domain} berhasil ditambahkan.`);
      onDomainsChanged();
      onSelectDomain(res.domain.id);
    } catch (err) {
      toast.error(extractError(err, 'Gagal menambahkan domain email.'));
    } finally {
      addingDomain = false;
    }
  }

  // Handler modal Hapus Domain Mail dengan opsi purge Maildir
  function openDeleteModal(dom: MailDomain) {
    deleteTarget = dom;
    purgeMaildir = false;
  }

  async function handleConfirmDeleteDomain() {
    if (!deleteTarget || deletingDomain) return;
    const target = deleteTarget;
    deletingDomain = true;
    try {
      await mailserverApi.deleteDomain(target.id, purgeMaildir);
      deleteTarget = null;
      toast.success(
        purgeMaildir
          ? `Domain ${target.domain} beserta file Maildir fisik telah dihapus.`
          : `Domain ${target.domain} telah dihapus.`
      );
      if (selectedDomainId === target.id) {
        const next = domains.find((d) => d.id !== target.id);
        onSelectDomain(next?.id ?? 0);
      }
      onDomainsChanged();
    } catch (err) {
      toast.error(extractError(err, 'Gagal menghapus domain email.'));
    } finally {
      deletingDomain = false;
    }
  }

  // Handler toolbar aksi DNS / Cloudflare / Webmail Vhost / TLS / DKIM
  async function handleSyncCloudflare() {
    const target = selectedDomain;
    if (!target || syncingCF) return;
    syncingCF = true;
    cfSyncResult = null;
    try {
      const res = await mailserverApi.syncCloudflare(target.id);
      if (destroyed) return;
      toast.success(
        `Sinkronisasi Cloudflare selesai (${res.result.created} dibuat, ${res.result.updated} diperbarui).`
      );
      if (selectedDomainId === target.id) {
        cfSyncResult = res.result;
        void fetchDomainDNS(target.id, false);
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menyinkronkan record DNS ke Cloudflare.'));
      }
    } finally {
      if (!destroyed) syncingCF = false;
    }
  }

  async function handleSyncWebmailVhost() {
    const target = selectedDomain;
    if (!target || syncingVhost) return;
    syncingVhost = true;
    try {
      const res = await mailserverApi.syncWebmailVhost(target.id);
      if (destroyed) return;
      toast.success(`Vhost webmail aktif: ${res.webmail_url || target.webmail_hostname}`);
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menyinkronkan vhost Nginx webmail.'));
      }
    } finally {
      if (!destroyed) syncingVhost = false;
    }
  }

  async function handleIssueTLS() {
    const target = selectedDomain;
    if (!target || issuingTLS) return;
    issuingTLS = true;
    try {
      const res = await mailserverApi.issueTLS(target.id);
      if (destroyed) return;
      toast.success(
        `Sertifikat TLS mail & webmail terbit (berlaku hingga ${formatDate(res.expires_at)}).`
      );
      onDomainsChanged();
      if (selectedDomainId === target.id) {
        void fetchDomainDNS(target.id, false);
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menerbitkan sertifikat TLS mail & webmail.'));
      }
    } finally {
      if (!destroyed) issuingTLS = false;
    }
  }

  async function handleRotateDKIM() {
    const target = selectedDomain;
    if (!target || rotatingDKIM) return;
    const confirmed = await confirmDialog({
      title: `Rotasi Kunci DKIM untuk ${target.domain}?`,
      message:
        'FikPanel menerapkan rotasi selector zero-downtime: pasangan kunci dan selector DKIM baru akan dibuat sementara kunci lama tetap tersedia agar email di antrean tidak gagal verifikasi. Setelah rotasi, sinkronkan record TXT DKIM baru ke DNS/Cloudflare.',
      confirmText: 'Rotasi Kunci DKIM',
    });
    if (!confirmed || destroyed) return;

    rotatingDKIM = true;
    try {
      const res = await mailserverApi.rotateDKIM(target.id);
      if (destroyed) return;
      toast.success(`Kunci DKIM berhasil dirotasi ke selector "${res.domain.dkim_selector}".`);
      onDomainsChanged();
      if (selectedDomainId === target.id) {
        void fetchDomainDNS(target.id, false);
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal merotasi kunci DKIM.'));
      }
    } finally {
      if (!destroyed) rotatingDKIM = false;
    }
  }

  // Handler simpan kebijakan SPF & DMARC
  function validatePolicyForm(): boolean {
    const errs: typeof policyErrors = {};
    if (parsedIncludes.invalid.length > 0) {
      errs.spfIncludes = `Domain include tidak valid: ${parsedIncludes.invalid.join(', ')}`;
    }
    if (!Number.isInteger(dmarcPct) || dmarcPct < 1 || dmarcPct > 100) {
      errs.dmarcPct = 'Persentase rollout (pct) harus antara 1 sampai 100.';
    }
    const ruaRaw = dmarcRua.trim();
    if (ruaRaw && !normalizeMailtoPreview(ruaRaw)) {
      errs.dmarcRua = 'Masukkan alamat email laporan agregat yang valid (contoh: dmarc@domain.com).';
    }
    const rufRaw = dmarcRuf.trim();
    if (rufRaw && !normalizeMailtoPreview(rufRaw)) {
      errs.dmarcRuf = 'Masukkan alamat email laporan forensik yang valid.';
    }
    const catchRaw = catchAllTarget.trim();
    if (catchRaw && !BASIC_EMAIL_RE.test(catchRaw)) {
      errs.catchAll = 'Masukkan alamat email tujuan catch-all yang valid.';
    }
    policyErrors = errs;
    return Object.keys(errs).length === 0;
  }

  async function handleSavePolicy() {
    const target = selectedDomain;
    if (!target || savingPolicy) return;
    if (!validatePolicyForm()) return;

    savingPolicy = true;
    try {
      const res = await mailserverApi.updateDomainPolicy(target.id, {
        spf_policy: spfPolicy,
        spf_includes: parsedIncludes.valid,
        dmarc_policy: dmarcPolicy,
        dmarc_pct: Math.round(dmarcPct),
        dmarc_adkim: dmarcAdkim,
        dmarc_aspf: dmarcAspf,
        dmarc_rua: dmarcRua.trim(),
        dmarc_ruf: dmarcRuf.trim(),
        catch_all_target: catchAllTarget.trim(),
        webmail_enabled: webmailEnabled,
      });
      if (destroyed) return;
      toast.success(
        `Kebijakan SPF & DMARC ${res.domain.domain} disimpan (p=${res.domain.dmarc_policy}, pct=${res.domain.dmarc_pct}%).`
      );
      if (selectedDomainId === target.id) {
        dnsRecords = res.records ?? dnsRecords;
        hydratePolicyForm(res.domain);
        void fetchDomainDNS(target.id, false);
      }
      onDomainsChanged();
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menyimpan kebijakan SPF & DMARC.'));
      }
    } finally {
      if (!destroyed) savingPolicy = false;
    }
  }
</script>

<div class="pg-mailserver-domains">
  <!-- Toolbar atas daftar domain -->
  <div class="dom-toolbar">
    <div>
      <h2 class="card__title">
        <i class="ri-global-line" aria-hidden="true"></i>
        <span>Domain Mail &amp; Konfigurasi DNS</span>
        <span class="badge badge--neutral">{domains.length} Domain</span>
      </h2>
    </div>

    <div class="dns-toolbar-actions">
      <button type="button" class="btn btn--primary btn--sm" onclick={openAddModal}>
        <i class="ri-add-line" aria-hidden="true"></i>
        <span>Tambah Domain Mail</span>
      </button>
    </div>
  </div>

  <!-- Peringatan pasca penambahan domain baru -->
  {#if createWarnings.length > 0}
    <div class="alert alert--warning" role="status">
      <i class="ri-alert-line" aria-hidden="true"></i>
      <div>
        <strong>Catatan setelah menambahkan domain:</strong>
        <ul class="health-suggestion-list">
          {#each createWarnings as w (w)}
            <li>{w}</li>
          {/each}
        </ul>
      </div>
      <button
        type="button"
        class="btn btn--ghost btn--xs"
        onclick={() => (createWarnings = [])}
        aria-label="Tutup peringatan"
        title="Tutup"
      >
        <i class="ri-close-line" aria-hidden="true"></i>
      </button>
    </div>
  {/if}

  <!-- Daftar domain email (strip pemilih domain) -->
  {#if domains.length === 0}
    <section class="card">
      <div class="empty-state">
        <i class="ri-mail-add-line" aria-hidden="true"></i>
        <div class="empty-state__title">Belum ada domain mail yang dikonfigurasi</div>
        <p class="state__desc">
          Tambahkan domain email pertama Anda secara cepat dari daftar situs panel atau masukkan domain secara manual.
        </p>
        <button type="button" class="btn btn--primary btn--sm" onclick={openAddModal}>
          <i class="ri-add-line" aria-hidden="true"></i>
          <span>Tambah Domain Mail</span>
        </button>
      </div>
    </section>
  {:else}
    <div class="dom-list" role="list" aria-label="Daftar domain mail">
      {#each domains as dom (dom.id)}
        {@const isSelected = dom.id === selectedDomainId}
        {@const webmailHref = getWebmailHref(dom)}
        <article class="dom-card {isSelected ? 'is-selected' : ''}" role="listitem">
          <div class="dom-card-head">
            <div class="dom-title-group">
              <div class="dom-name-row">
                <button
                  type="button"
                  class="dom-select-btn"
                  onclick={() => onSelectDomain(dom.id)}
                  aria-pressed={isSelected}
                >
                  <h3 class="dom-name">{dom.domain}</h3>
                </button>

                {#if dom.active}
                  <span class="badge badge--success">Aktif</span>
                {:else}
                  <span class="badge badge--neutral">Nonaktif</span>
                {/if}

                <span class="badge {dmarcBadgeClass(dom.dmarc_policy)}">
                  DMARC p={dom.dmarc_policy || 'none'}
                </span>

                <span class="badge {dom.tls_enabled ? 'badge--success' : 'badge--warning'}">
                  <i class={dom.tls_enabled ? 'ri-lock-line' : 'ri-lock-unlock-line'} aria-hidden="true"></i>
                  <span>{dom.tls_enabled ? 'TLS Aktif' : 'TLS Belum Terbit'}</span>
                </span>
              </div>

              <div class="dom-hosts">
                <span class="ms-mono-chip" title="Mail hostname SMTP/IMAP">
                  <i class="ri-mail-send-line" aria-hidden="true"></i>
                  <span>{dom.mail_hostname}</span>
                </span>

                {#if webmailHref}
                  <a
                    href={webmailHref}
                    class="dom-host-link"
                    target="_blank"
                    rel="noopener noreferrer"
                    title="Buka portal webmail mandiri"
                  >
                    <i class="ri-external-link-line" aria-hidden="true"></i>
                    <span>{webmailHref}</span>
                  </a>
                {:else}
                  <span>Portal webmail nonaktif</span>
                {/if}
              </div>
            </div>

            <div class="dom-stats-row">
              <span class="badge badge--neutral">
                <i class="ri-mail-line" aria-hidden="true"></i>
                <span>{dom.mailbox_count} Mailbox</span>
              </span>
              <span class="badge badge--neutral">
                <i class="ri-arrow-right-up-line" aria-hidden="true"></i>
                <span>{dom.alias_count} Alias</span>
              </span>
              <span class="ms-mono-chip" title="Selector DKIM aktif">
                <i class="ri-key-2-line" aria-hidden="true"></i>
                <span>{dom.dkim_selector}._domainkey</span>
              </span>
            </div>
          </div>

          <div class="dom-actions">
            <button
              type="button"
              class="btn {isSelected ? 'btn--primary' : 'btn--secondary'} btn--xs"
              onclick={() => onSelectDomain(dom.id)}
            >
              <i class="ri-shield-check-line" aria-hidden="true"></i>
              <span>{isSelected ? 'Sedang Dikelola' : 'Kelola DNS & DMARC'}</span>
            </button>

            {#if webmailHref}
              <a
                href={webmailHref}
                class="btn btn--secondary btn--xs"
                target="_blank"
                rel="noopener noreferrer"
              >
                <i class="ri-mail-open-line" aria-hidden="true"></i>
                <span>Buka Webmail</span>
              </a>
            {/if}

            <button
              type="button"
              class="btn btn--danger btn--xs"
              onclick={() => openDeleteModal(dom)}
            >
              <i class="ri-delete-bin-line" aria-hidden="true"></i>
              <span>Hapus</span>
            </button>
          </div>
        </article>
      {/each}
    </div>

    <!-- Panel detail domain terpilih: Kesehatan Deliverability, 6 Record DNS, & Wizard SPF/DMARC -->
    {#if selectedDomain}
      <div class="dns-panel">
        <!-- Kartu Skor Kesehatan Deliverability (0-100 + Grade A-F) -->
        <section class="card" aria-label="Skor Kesehatan Deliverability">
          <header class="card__head">
            <div class="card__title">
              <i class="ri-heart-pulse-line" aria-hidden="true"></i>
              <span>Skor Kesehatan Deliverability — {selectedDomain.domain}</span>
            </div>
            <button
              type="button"
              class="btn btn--secondary btn--sm"
              onclick={() => fetchDomainDNS(selectedDomain.id, true)}
              disabled={dnsLoading || dnsCheckingLive}
            >
              {#if dnsCheckingLive}
                <span class="spinner" aria-hidden="true"></span>
                <span>Memeriksa Live...</span>
              {:else}
                <i class="ri-radar-line" aria-hidden="true"></i>
                <span>Cek DNS Live</span>
              {/if}
            </button>
          </header>

          <div class="card__body dom-form-stack">
            {#if dnsError}
              <div class="alert alert--danger" role="alert">
                <i class="ri-error-warning-line" aria-hidden="true"></i>
                <span>{dnsError}</span>
              </div>
            {/if}

            {#if dnsLoading && !dnsHealth}
              <div class="state state--loading">
                <span class="spinner" aria-hidden="true"></span>
                <span class="state__desc">Memeriksa record DNS, PTR/rDNS, DNSBL, dan konfigurasi domain...</span>
              </div>
            {:else if dnsHealth}
              <div class="health-banner">
                <div
                  class="health-score-ring {scoreRingClass(dnsHealth.score)}"
                  aria-label="Skor deliverability {dnsHealth.score} dari 100, grade {dnsHealth.grade}"
                >
                  <span class="health-grade">{dnsHealth.grade}</span>
                  <span class="health-num">{dnsHealth.score}/100</span>
                </div>

                <div class="health-summary">
                  <div class="health-summary-head">
                    <h3 class="health-summary-title">
                      {dnsHealth.score >= 80
                        ? 'Deliverability Baik'
                        : dnsHealth.score >= 50
                          ? 'Deliverability Perlu Perbaikan'
                          : 'Deliverability Kritis'}
                    </h3>
                    <span class="badge {dnsHealth.spf_lookups > 10 ? 'badge--danger' : 'badge--neutral'}">
                      SPF Lookup: {dnsHealth.spf_lookups}/10
                    </span>
                  </div>
                  <div class="health-summary-meta">
                    <span class="ms-mono-chip">IP: {dnsHealth.server_ip || '—'}</span>
                    <span>Diperiksa: {formatDateTime(dnsHealth.checked_at)}</span>
                  </div>
                </div>
              </div>

              <!-- Grid badge hasil per pemeriksaan (A mail, A webmail, MX, SPF, DKIM, DMARC, rDNS/PTR, DNSBL, Port 25) -->
              <div class="health-checks-grid">
                {#each dnsHealth.checks as item (item.key)}
                  <div class="health-check-item {checkItemClass(item.status)}">
                    <i class={checkItemIcon(item.status)} aria-hidden="true"></i>
                    <div class="health-check-body">
                      <div class="health-check-head">
                        <span class="health-check-label">{item.label}</span>
                        <span class="badge {checkBadgeClass(item.status)}">
                          {checkStatusLabel(item)}
                          {#if item.max_points > 0}
                            ({item.points}/{item.max_points})
                          {/if}
                        </span>
                      </div>
                      <div class="health-check-detail">{item.detail}</div>
                      {#if item.observed}
                        <div class="dns-fqdn">Terbaca: {item.observed}</div>
                      {/if}
                    </div>
                  </div>
                {/each}
              </div>

              <!-- Daftar saran tindakan perbaikan dalam Bahasa Indonesia -->
              {#if dnsHealth.suggestions && dnsHealth.suggestions.length > 0}
                <div class="health-suggestions" role="status">
                  <div class="health-suggestions-title">
                    <i class="ri-lightbulb-line" aria-hidden="true"></i>
                    <span>Saran Perbaikan Deliverability</span>
                  </div>
                  <ul class="health-suggestion-list">
                    {#each dnsHealth.suggestions as suggestion (suggestion)}
                      <li>{suggestion}</li>
                    {/each}
                  </ul>
                </div>
              {/if}
            {/if}
          </div>
        </section>

        <!-- Tabel 6 Record DNS beserta toolbar aksi otomatisasi -->
        <section class="card" aria-label="Tabel Record DNS Email">
          <header class="card__head">
            <div class="card__title">
              <i class="ri-earth-line" aria-hidden="true"></i>
              <span>Record DNS Email ({dnsRecords.length})</span>
            </div>

            <div class="dns-toolbar-actions">
              <button
                type="button"
                class="btn btn--primary btn--sm"
                onclick={handleSyncCloudflare}
                disabled={syncingCF}
              >
                {#if syncingCF}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Menyinkronkan...</span>
                {:else}
                  <i class="ri-cloud-line" aria-hidden="true"></i>
                  <span>Sinkronkan Semua ke Cloudflare (1-Klik)</span>
                {/if}
              </button>

              <button
                type="button"
                class="btn btn--secondary btn--sm"
                onclick={handleSyncWebmailVhost}
                disabled={syncingVhost || !selectedDomain.webmail_enabled}
                title={selectedDomain.webmail_enabled
                  ? `Sinkronkan virtual host Nginx untuk ${selectedDomain.webmail_hostname}`
                  : 'Aktifkan portal webmail terlebih dahulu pada kebijakan domain'}
              >
                {#if syncingVhost}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Menyinkronkan Vhost...</span>
                {:else}
                  <i class="ri-window-line" aria-hidden="true"></i>
                  <span>Sinkronkan Vhost webmail</span>
                {/if}
              </button>

              <button
                type="button"
                class="btn btn--secondary btn--sm"
                onclick={handleIssueTLS}
                disabled={issuingTLS}
              >
                {#if issuingTLS}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Menerbitkan TLS...</span>
                {:else}
                  <i class="ri-shield-keyhole-line" aria-hidden="true"></i>
                  <span>Terbitkan TLS mail &amp; webmail</span>
                {/if}
              </button>

              <button
                type="button"
                class="btn btn--secondary btn--sm"
                onclick={handleRotateDKIM}
                disabled={rotatingDKIM}
              >
                {#if rotatingDKIM}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Merotasi...</span>
                {:else}
                  <i class="ri-refresh-line" aria-hidden="true"></i>
                  <span>Rotasi Kunci DKIM</span>
                {/if}
              </button>
            </div>
          </header>

          {#if cfSyncResult}
            <div class="card__body">
              <div class="alert alert--success" role="status">
                <i class="ri-checkbox-circle-line" aria-hidden="true"></i>
                <div>
                  <strong>
                    Sinkronisasi zona Cloudflare <code>{cfSyncResult.zone_name}</code> selesai:
                    {cfSyncResult.created} record dibuat, {cfSyncResult.updated} diperbarui.
                  </strong>
                  {#if cfSyncResult.items.length > 0}
                    <ul class="cf-sync-list">
                      {#each cfSyncResult.items as it (`${it.type}-${it.name}`)}
                        <li class="cf-sync-item">
                          <span class="badge badge--neutral">{it.type}</span>
                          <span>{it.name}</span>
                          <span
                            class="badge {it.action === 'created'
                              ? 'badge--success'
                              : it.action === 'updated'
                                ? 'badge--info'
                                : 'badge--neutral'}"
                          >
                            {it.action === 'created'
                              ? 'Dibuat'
                              : it.action === 'updated'
                                ? 'Diperbarui'
                                : 'Tetap'}
                          </span>
                          <span class="badge {it.proxied ? 'badge--info' : 'badge--neutral'}">
                            {it.proxied ? 'Proxied (Tunnel)' : 'Proxy: OFF'}
                          </span>
                        </li>
                      {/each}
                    </ul>
                  {/if}
                  {#if cfSyncResult.warnings && cfSyncResult.warnings.length > 0}
                    <div class="alert alert--warning" role="status">
                      <i class="ri-alert-line" aria-hidden="true"></i>
                      <div>
                        {#each cfSyncResult.warnings as warn (warn)}
                          <div>{warn}</div>
                        {/each}
                      </div>
                    </div>
                  {/if}
                </div>
                <button
                  type="button"
                  class="btn btn--ghost btn--xs"
                  onclick={() => (cfSyncResult = null)}
                  aria-label="Tutup ringkasan Cloudflare"
                  title="Tutup"
                >
                  <i class="ri-close-line" aria-hidden="true"></i>
                </button>
              </div>
            </div>
          {/if}

          <div class="table-wrap">
            <table class="table table--dense">
              <thead>
                <tr>
                  <th>Tipe</th>
                  <th>Nama / Host</th>
                  <th>Nilai / Konten</th>
                  <th>Proxy</th>
                  <th>Kegunaan</th>
                </tr>
              </thead>
              <tbody>
                {#if dnsLoading && dnsRecords.length === 0}
                  <tr>
                    <td colspan="5">Memuat daftar record DNS...</td>
                  </tr>
                {:else if dnsRecords.length === 0}
                  <tr>
                    <td colspan="5">Belum ada record DNS yang dimuat untuk domain ini.</td>
                  </tr>
                {:else}
                  {#each dnsRecords as rec (`${rec.type}-${rec.fqdn}-${rec.name}`)}
                    {@const copyId = `${rec.type}-${rec.fqdn}`}
                    {@const mailARec = isMailARecord(rec)}
                    <tr>
                      <td>
                        <span class="badge badge--info">{rec.type}</span>
                        {#if rec.type.toUpperCase() === 'MX' && rec.priority}
                          <div class="dns-fqdn">Prioritas {rec.priority}</div>
                        {/if}
                      </td>
                      <td>
                        <span class="ms-mono-chip">{rec.name}</span>
                        <div class="dns-fqdn">{rec.fqdn}</div>
                      </td>
                      <td>
                        <div class="dns-value-cell">
                          <code class="dns-value-code">{rec.value || '—'}</code>
                          <button
                            type="button"
                            class="btn btn--secondary btn--xs"
                            onclick={() => handleCopy(copyId, rec.value, `Record ${rec.type} ${rec.name}`)}
                            disabled={!rec.value}
                            aria-label="Salin nilai record {rec.type} {rec.name}"
                          >
                            <i class={copiedKey === copyId ? 'ri-check-line' : 'ri-file-copy-line'} aria-hidden="true"></i>
                            <span>{copiedKey === copyId ? 'Disalin' : 'Salin'}</span>
                          </button>
                        </div>
                        {#if rec.chunks && rec.chunks.length > 1}
                          <div class="dns-fqdn">
                            Record panjang ({rec.chunks.length} potongan 255 karakter bila registrar meminta pemisahan TXT).
                          </div>
                        {/if}
                      </td>
                      <td>
                        {#if mailARec}
                          <span class="badge badge--warning badge--pill">
                            <i class="ri-cloud-off-line" aria-hidden="true"></i>
                            <span>Proxy: OFF (DNS Only)</span>
                          </span>
                        {:else}
                          <span class="badge badge--neutral badge--pill">DNS Only</span>
                        {/if}
                      </td>
                      <td>{rec.purpose}</td>
                    </tr>
                  {/each}
                {/if}
              </tbody>
            </table>
          </div>
        </section>

        <!-- Wizard Kebijakan SPF & DMARC 3-Tahap -->
        <section class="card" aria-label="Wizard Kebijakan SPF dan DMARC">
          <header class="card__head">
            <div class="card__title">
              <i class="ri-shield-star-line" aria-hidden="true"></i>
              <span>Wizard Kebijakan SPF &amp; DMARC</span>
            </div>
            {#if policyDirty}
              <span class="badge badge--warning">Perubahan Belum Disimpan</span>
            {/if}
          </header>

          <form
            onsubmit={(e) => {
              e.preventDefault();
              handleSavePolicy();
            }}
            novalidate
          >
            <div class="card__body dom-form-stack">
              <!-- Pemilih 3 tahapan DMARC interaktif -->
              <div class="dmarc-stages" role="radiogroup" aria-label="Tahapan kebijakan DMARC">
                {#each DMARC_STAGES as stage (stage.value)}
                  {@const active = dmarcPolicy === stage.value}
                  <button
                    type="button"
                    class="dmarc-stage-btn {active ? 'is-active' : ''}"
                    role="radio"
                    aria-checked={active}
                    onclick={() => {
                      dmarcPolicy = stage.value;
                      policyDirty = true;
                    }}
                    disabled={savingPolicy}
                  >
                    <div class="dmarc-stage-top">
                      <span class="badge {stage.badgeClass}">{stage.step} · {stage.badge}</span>
                      {#if active}
                        <i class="ri-checkbox-circle-fill" aria-hidden="true"></i>
                      {/if}
                    </div>
                    <span class="dmarc-stage-title">{stage.title}</span>
                    <span class="dmarc-stage-desc">{stage.desc}</span>
                  </button>
                {/each}
              </div>

              <!-- Kontrol parameter DMARC, SPF, catch-all, dan status portal webmail -->
              <div class="policy-grid">
                <div class="field policy-grid-full">
                  <label class="field__label" for="ms-dmarc-pct">
                    <span>Persentase Penerapan DMARC (pct): {dmarcPct}%</span>
                    <em>(1–100%)</em>
                  </label>
                  <div class="pct-control-row">
                    <input
                      id="ms-dmarc-pct"
                      type="range"
                      class="pct-range"
                      min="1"
                      max="100"
                      step="1"
                      bind:value={dmarcPct}
                      oninput={() => {
                        policyDirty = true;
                        policyErrors = { ...policyErrors, dmarcPct: undefined };
                      }}
                      disabled={savingPolicy}
                    />
                    <input
                      type="number"
                      class="input input--mono pct-number"
                      min="1"
                      max="100"
                      aria-label="Nilai persentase DMARC"
                      bind:value={dmarcPct}
                      oninput={() => {
                        policyDirty = true;
                        policyErrors = { ...policyErrors, dmarcPct: undefined };
                      }}
                      disabled={savingPolicy}
                    />
                  </div>
                  {#if policyErrors.dmarcPct}
                    <span class="field__error">{policyErrors.dmarcPct}</span>
                  {/if}
                </div>

                <div class="field">
                  <label class="field__label" for="ms-dmarc-adkim">Alignment DKIM (adkim)</label>
                  <select
                    id="ms-dmarc-adkim"
                    class="select"
                    bind:value={dmarcAdkim}
                    onchange={() => (policyDirty = true)}
                    disabled={savingPolicy}
                  >
                    <option value="r">Relaxed (r) — Mengizinkan subdomain</option>
                    <option value="s">Strict (s) — Domain harus persis sama</option>
                  </select>
                </div>

                <div class="field">
                  <label class="field__label" for="ms-dmarc-aspf">Alignment SPF (aspf)</label>
                  <select
                    id="ms-dmarc-aspf"
                    class="select"
                    bind:value={dmarcAspf}
                    onchange={() => (policyDirty = true)}
                    disabled={savingPolicy}
                  >
                    <option value="r">Relaxed (r) — Mengizinkan subdomain</option>
                    <option value="s">Strict (s) — Domain harus persis sama</option>
                  </select>
                </div>

                <div class="field">
                  <label class="field__label" for="ms-dmarc-rua">
                    <span>Laporan Agregat (dmarc_rua)</span>
                    <em>(opsional)</em>
                  </label>
                  <input
                    id="ms-dmarc-rua"
                    type="text"
                    class="input input--mono"
                    placeholder="dmarc@{selectedDomain.domain}"
                    bind:value={dmarcRua}
                    oninput={() => {
                      policyDirty = true;
                      policyErrors = { ...policyErrors, dmarcRua: undefined };
                    }}
                    aria-invalid={policyErrors.dmarcRua ? 'true' : undefined}
                    disabled={savingPolicy}
                  />
                  {#if policyErrors.dmarcRua}
                    <span class="field__error">{policyErrors.dmarcRua}</span>
                  {/if}
                </div>

                <div class="field">
                  <label class="field__label" for="ms-dmarc-ruf">
                    <span>Laporan Forensik (dmarc_ruf)</span>
                    <em>(opsional)</em>
                  </label>
                  <input
                    id="ms-dmarc-ruf"
                    type="text"
                    class="input input--mono"
                    placeholder="forensik@{selectedDomain.domain}"
                    bind:value={dmarcRuf}
                    oninput={() => {
                      policyDirty = true;
                      policyErrors = { ...policyErrors, dmarcRuf: undefined };
                    }}
                    aria-invalid={policyErrors.dmarcRuf ? 'true' : undefined}
                    disabled={savingPolicy}
                  />
                  {#if policyErrors.dmarcRuf}
                    <span class="field__error">{policyErrors.dmarcRuf}</span>
                  {/if}
                </div>

                <div class="field">
                  <label class="field__label" for="ms-spf-policy">Kebijakan Akhiran SPF</label>
                  <select
                    id="ms-spf-policy"
                    class="select"
                    bind:value={spfPolicy}
                    onchange={() => (policyDirty = true)}
                    disabled={savingPolicy}
                  >
                    <option value="~all">~all — SoftFail (Direkomendasikan)</option>
                    <option value="-all">-all — HardFail (Tolak Ketat)</option>
                    <option value="?all">?all — Neutral (Uji Coba)</option>
                  </select>
                </div>

                <div class="field">
                  <label class="field__label" for="ms-catch-all">
                    <span>Alamat Catch-All</span>
                    <em>(opsional)</em>
                  </label>
                  <input
                    id="ms-catch-all"
                    type="email"
                    class="input input--mono"
                    placeholder="admin@{selectedDomain.domain}"
                    bind:value={catchAllTarget}
                    oninput={() => {
                      policyDirty = true;
                      policyErrors = { ...policyErrors, catchAll: undefined };
                    }}
                    aria-invalid={policyErrors.catchAll ? 'true' : undefined}
                    disabled={savingPolicy}
                  />
                  {#if policyErrors.catchAll}
                    <span class="field__error">{policyErrors.catchAll}</span>
                  {/if}
                </div>

                <div class="field policy-grid-full">
                  <label class="field__label" for="ms-spf-includes">
                    <span>Pengirim Eksternal SPF (include)</span>
                    <em>(pisahkan dengan koma)</em>
                  </label>
                  <input
                    id="ms-spf-includes"
                    type="text"
                    class="input input--mono"
                    placeholder="_spf.google.com, spf.protection.outlook.com"
                    bind:value={spfIncludesText}
                    oninput={() => {
                      policyDirty = true;
                      policyErrors = { ...policyErrors, spfIncludes: undefined };
                    }}
                    aria-invalid={policyErrors.spfIncludes ? 'true' : undefined}
                    disabled={savingPolicy}
                  />
                  {#if policyErrors.spfIncludes}
                    <span class="field__error">{policyErrors.spfIncludes}</span>
                  {/if}
                  {#if parsedIncludes.valid.length > 0}
                    <div class="include-chips">
                      {#each parsedIncludes.valid as inc (inc)}
                        <span class="ms-mono-chip">include:{inc}</span>
                      {/each}
                    </div>
                  {/if}
                  {#if spfLookupCount > 10}
                    <span class="field__error">
                      Peringatan: estimasi lookup DNS SPF mencapai {spfLookupCount}/10 (melebihi batas RFC 7208).
                    </span>
                  {/if}
                </div>

                <div class="policy-grid-full">
                  <label class="dom-check-row">
                    <input
                      type="checkbox"
                      bind:checked={webmailEnabled}
                      onchange={() => (policyDirty = true)}
                      disabled={savingPolicy}
                    />
                    <span class="dom-check-copy">
                      <span class="dom-check-title">
                        Aktifkan Portal Webmail Mandiri ({selectedDomain.webmail_hostname})
                      </span>
                      <span class="dom-check-desc">
                        Menyediakan akses login email terisolasi melalui https://{selectedDomain.webmail_hostname}/webmail/.
                      </span>
                    </span>
                  </label>
                </div>
              </div>

              <!-- Pratinjau real-time string TXT SPF dan DMARC sebelum disimpan -->
              <div class="policy-preview-grid" aria-label="Pratinjau langsung record SPF dan DMARC">
                <div class="policy-preview-box">
                  <div class="policy-preview-head">
                    <span>Pratinjau TXT SPF (<code>@</code>)</span>
                    <div class="dns-toolbar-actions">
                      <span class="badge {spfLookupCount > 10 ? 'badge--danger' : 'badge--neutral'}">
                        {spfLookupCount}/10 lookup
                      </span>
                      <button
                        type="button"
                        class="btn btn--secondary btn--xs"
                        onclick={() => handleCopy('preview-spf', spfPreview, 'Pratinjau SPF')}
                      >
                        <i class={copiedKey === 'preview-spf' ? 'ri-check-line' : 'ri-file-copy-line'} aria-hidden="true"></i>
                        <span>{copiedKey === 'preview-spf' ? 'Disalin' : 'Salin'}</span>
                      </button>
                    </div>
                  </div>
                  <pre class="policy-preview-code">{spfPreview}</pre>
                </div>

                <div class="policy-preview-box">
                  <div class="policy-preview-head">
                    <span>Pratinjau TXT DMARC (<code>_dmarc</code>)</span>
                    <button
                      type="button"
                      class="btn btn--secondary btn--xs"
                      onclick={() => handleCopy('preview-dmarc', dmarcPreview, 'Pratinjau DMARC')}
                    >
                      <i class={copiedKey === 'preview-dmarc' ? 'ri-check-line' : 'ri-file-copy-line'} aria-hidden="true"></i>
                      <span>{copiedKey === 'preview-dmarc' ? 'Disalin' : 'Salin'}</span>
                    </button>
                  </div>
                  <pre class="policy-preview-code">{dmarcPreview}</pre>
                </div>
              </div>
            </div>

            <footer class="card__foot">
              <button
                type="button"
                class="btn btn--ghost btn--sm"
                onclick={() => hydratePolicyForm(selectedDomain)}
                disabled={savingPolicy || !policyDirty}
              >
                Reset
              </button>
              <button type="submit" class="btn btn--primary btn--sm" disabled={savingPolicy}>
                {#if savingPolicy}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Menyimpan...</span>
                {:else}
                  <i class="ri-save-3-line" aria-hidden="true"></i>
                  <span>Simpan Kebijakan SPF &amp; DMARC</span>
                {/if}
              </button>
            </footer>
          </form>
        </section>
      </div>
    {/if}
  {/if}
</div>

<!-- Modal Tambah Domain Mail -->
<Modal
  open={addModalOpen}
  title="Tambah Domain Mail"
  subtitle="Aktifkan domain situs panel atau daftarkan domain baru untuk layanan email & webmail."
  size="md"
  onclose={() => {
    if (!addingDomain) addModalOpen = false;
  }}
>
  <form
    id="ms-add-domain-form"
    class="dom-form-stack"
    onsubmit={(e) => {
      e.preventDefault();
      handleCreateDomain();
    }}
    novalidate
  >
    {#if availableSiteDomains.length > 0}
      <div class="field">
        <label class="field__label" for="ms-site-preset">
          <span>Pilih dari Domain Situs Panel</span>
          <em>(1-klik)</em>
        </label>
        <select
          id="ms-site-preset"
          class="select"
          bind:value={addSitePreset}
          onchange={handlePresetSelect}
          disabled={addingDomain}
        >
          <option value="">— Pilih domain situs untuk mengisi otomatis —</option>
          {#each availableSiteDomains as siteDom (siteDom)}
            {@const exists = existingDomainSet.has(siteDom.toLowerCase())}
            <option value={siteDom} disabled={exists}>
              {siteDom}{exists ? ' (sudah ditambahkan)' : ''}
            </option>
          {/each}
        </select>
      </div>
    {/if}

    <div class="field">
      <label class="field__label" for="ms-add-domain">Nama Domain</label>
      <input
        id="ms-add-domain"
        type="text"
        class="input input--mono"
        placeholder="contoh.com"
        bind:value={addDomain}
        oninput={() => {
          applyDomainDefaults(addDomain);
          addErrors = { ...addErrors, domain: undefined };
        }}
        aria-invalid={addErrors.domain ? 'true' : undefined}
        disabled={addingDomain}
      />
      {#if addErrors.domain}
        <span class="field__error">{addErrors.domain}</span>
      {/if}
    </div>

    <div class="policy-grid">
      <div class="field">
        <label class="field__label" for="ms-add-mail-host">Mail Hostname</label>
        <input
          id="ms-add-mail-host"
          type="text"
          class="input input--mono"
          placeholder="mail.contoh.com"
          bind:value={addMailHost}
          oninput={() => {
            addMailHostTouched = true;
            addErrors = { ...addErrors, mailHost: undefined };
          }}
          aria-invalid={addErrors.mailHost ? 'true' : undefined}
          disabled={addingDomain}
        />
        {#if addErrors.mailHost}
          <span class="field__error">{addErrors.mailHost}</span>
        {/if}
      </div>

      <div class="field">
        <label class="field__label" for="ms-add-webmail-host">Webmail Hostname</label>
        <input
          id="ms-add-webmail-host"
          type="text"
          class="input input--mono"
          placeholder="webmail.contoh.com"
          bind:value={addWebmailHost}
          oninput={() => {
            addWebmailHostTouched = true;
            addErrors = { ...addErrors, webmailHost: undefined };
          }}
          aria-invalid={addErrors.webmailHost ? 'true' : undefined}
          disabled={addingDomain || !addWebmailEnabled}
        />
        {#if addErrors.webmailHost}
          <span class="field__error">{addErrors.webmailHost}</span>
        {/if}
      </div>
    </div>

    <label class="dom-check-row">
      <input type="checkbox" bind:checked={addWebmailEnabled} disabled={addingDomain} />
      <span class="dom-check-copy">
        <span class="dom-check-title">
          Aktifkan Portal Webmail Mandiri (https://{addWebmailHost || 'webmail.domain.com'})
        </span>
        <span class="dom-check-desc">
          Menyiapkan hostname webmail terpisah agar pengguna dapat login email tanpa akses ke panel admin.
        </span>
      </span>
    </label>
  </form>

  {#snippet footer()}
    <button
      type="button"
      class="btn btn--ghost btn--sm"
      onclick={() => (addModalOpen = false)}
      disabled={addingDomain}
    >
      Batal
    </button>
    <button
      type="submit"
      form="ms-add-domain-form"
      class="btn btn--primary btn--sm"
      disabled={addingDomain}
    >
      {#if addingDomain}
        <span class="spinner" aria-hidden="true"></span>
        <span>Menambahkan...</span>
      {:else}
        <i class="ri-add-line" aria-hidden="true"></i>
        <span>Tambah Domain</span>
      {/if}
    </button>
  {/snippet}
</Modal>

<!-- Modal Konfirmasi Hapus Domain Mail -->
<Modal
  open={Boolean(deleteTarget)}
  title={deleteTarget ? `Hapus Domain "${deleteTarget.domain}"?` : 'Hapus Domain Mail'}
  size="sm"
  onclose={() => {
    if (!deletingDomain) deleteTarget = null;
  }}
>
  {#if deleteTarget}
    <div class="dom-form-stack">
      <div class="alert alert--danger" role="alert">
        <i class="ri-alarm-warning-line" aria-hidden="true"></i>
        <span>
          Seluruh konfigurasi domain, {deleteTarget.mailbox_count} mailbox, dan {deleteTarget.alias_count} alias
          akan dihapus dari daftar Mail Server FikPanel.
        </span>
      </div>

      <label class="dom-check-row is-danger">
        <input type="checkbox" bind:checked={purgeMaildir} disabled={deletingDomain} />
        <span class="dom-check-copy">
          <span class="dom-check-title">Hapus juga file Maildir fisik</span>
          <span class="dom-check-desc">
            Tindakan permanen: seluruh isi email di disk server untuk domain {deleteTarget.domain} akan dihapus dan tidak dapat dipulihkan.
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
      disabled={deletingDomain}
    >
      Batal
    </button>
    <button
      type="button"
      class="btn btn--danger btn--sm"
      onclick={handleConfirmDeleteDomain}
      disabled={deletingDomain}
    >
      {#if deletingDomain}
        <span class="spinner" aria-hidden="true"></span>
        <span>Menghapus...</span>
      {:else}
        <i class="ri-delete-bin-line" aria-hidden="true"></i>
        <span>Hapus Domain</span>
      {/if}
    </button>
  {/snippet}
</Modal>
