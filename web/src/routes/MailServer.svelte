<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import { ApiError } from '../lib/api';
  import PageHeader from '../lib/components/ui/PageHeader.svelte';
  import { mailserverApi } from '../lib/mailserver/client';
  import type { MailDomain, StackStatus } from '../lib/mailserver/types';
  import { t } from '../lib/stores/i18n.svelte';
  import { toast } from '../lib/stores/toast.svelte';
  import DmarcAnalyticsTab from './mailserver/DmarcAnalyticsTab.svelte';
  import DomainsDNSTab from './mailserver/DomainsDNSTab.svelte';
  import MailboxesTab from './mailserver/MailboxesTab.svelte';
  import QueueLogsTab from './mailserver/QueueLogsTab.svelte';
  import StackOverviewTab from './mailserver/StackOverviewTab.svelte';
  import '../styles/pages/mailserver/shared.css';

  type AdminTabId = 'mailboxes' | 'domains' | 'dmarc' | 'stack' | 'queue';

  interface TabDef {
    id: AdminTabId;
    label: string;
    icon: string;
  }

  // Urutan lima tab administrasi Mail Server sesuai alur kerja harian admin
  const TABS: readonly TabDef[] = [
    { id: 'mailboxes', label: 'Akun Email & Alias', icon: 'ri-mail-line' },
    { id: 'domains', label: 'Domain & DNS (SPF/DKIM/DMARC)', icon: 'ri-global-line' },
    { id: 'dmarc', label: 'Analitik DMARC', icon: 'ri-bar-chart-box-line' },
    { id: 'stack', label: 'Ringkasan & Stack', icon: 'ri-server-line' },
    { id: 'queue', label: 'Antrean & Log', icon: 'ri-file-list-3-line' },
  ];

  // State tab aktif dan penjaga agar auto-pilih tab hanya berjalan satu kali saat muat awal
  let activeTab = $state<AdminTabId>('stack');
  let initialTabPicked = false;
  let userPickedTab = false;

  // State bersama yang dibagikan ke seluruh tab anak
  let status = $state<StackStatus | null>(null);
  let domains = $state<MailDomain[]>([]);
  let selectedDomainId = $state(0);
  let loading = $state(true);
  let initialized = $state(false);
  let forbidden = $state(false);
  let loadError = $state('');

  let loadAbort: AbortController | null = null;
  let loadSeq = 0;
  let destroyed = false;

  const availableSiteDomains = $derived(status?.available_site_domains ?? []);
  const totalMailboxes = $derived(
    domains.reduce((sum, dom) => sum + (Number(dom.mailbox_count) || 0), 0)
  );

  function extractError(err: unknown, fallback: string): string {
    if (err && typeof err === 'object' && 'message' in err) {
      const msg = String((err as { message?: unknown }).message ?? '').trim();
      if (msg) return msg;
    }
    return fallback;
  }

  function isAbortError(err: unknown): boolean {
    return err instanceof DOMException
      ? err.name === 'AbortError'
      : Boolean(err && typeof err === 'object' && (err as { name?: unknown }).name === 'AbortError');
  }

  function isForbiddenError(err: unknown): boolean {
    return err instanceof ApiError && err.status === 403;
  }

  function selectTab(tab: AdminTabId) {
    userPickedTab = true;
    activeTab = tab;
  }

  function handleSelectDomain(id: number) {
    selectedDomainId = id;
  }

  // Muat status stack dan daftar domain mail secara paralel dengan perlindungan race condition
  async function loadAll(showErrorToast = false) {
    loadAbort?.abort();
    const controller = new AbortController();
    loadAbort = controller;
    const reqId = ++loadSeq;

    loading = true;
    loadError = '';

    try {
      const [statusRes, domainsRes] = await Promise.allSettled([
        mailserverApi.getStatus(false, controller.signal),
        mailserverApi.listDomains(controller.signal),
      ]);

      if (destroyed || controller.signal.aborted || reqId !== loadSeq) return;

      // Tangani 403 (role viewer) lebih dulu agar banner khusus langsung tampil tanpa shell rusak
      const statusErr = statusRes.status === 'rejected' ? statusRes.reason : null;
      const domainsErr = domainsRes.status === 'rejected' ? domainsRes.reason : null;
      if (isForbiddenError(statusErr) || isForbiddenError(domainsErr)) {
        forbidden = true;
        loadError = '';
        initialized = true;
        return;
      }

      forbidden = false;
      const errors: string[] = [];

      if (statusRes.status === 'fulfilled') {
        status = statusRes.value;
      } else if (statusErr && !isAbortError(statusErr)) {
        errors.push(extractError(statusErr, 'Gagal memuat status stack Mail Server.'));
      }

      if (domainsRes.status === 'fulfilled') {
        const nextDomains = domainsRes.value.domains ?? [];
        domains = nextDomains;
        // Pertahankan domain terpilih selama masih tersedia; jika tidak, fallback ke domain pertama
        if (!nextDomains.some((dom) => dom.id === selectedDomainId)) {
          selectedDomainId = nextDomains[0]?.id ?? 0;
        }
      } else if (domainsErr && !isAbortError(domainsErr)) {
        errors.push(extractError(domainsErr, 'Gagal memuat daftar domain mail.'));
      }

      if (errors.length > 0) {
        loadError = errors.join(' ');
        if (showErrorToast) {
          toast.error(loadError);
        }
      }

      // Pilih tab awal secara cerdas satu kali saja saat status dan domain berhasil dimuat tanpa menimpa pilihan manual
      if (!initialTabPicked && statusRes.status === 'fulfilled' && domainsRes.status === 'fulfilled') {
        initialTabPicked = true;
        if (!userPickedTab) {
          activeTab = status?.installed && domains.length > 0 ? 'mailboxes' : 'stack';
        }
      }

      initialized = true;
    } finally {
      if (!destroyed && reqId === loadSeq) {
        loading = false;
      }
    }
  }

  onMount(() => {
    void loadAll();
  });

  onDestroy(() => {
    destroyed = true;
    loadAbort?.abort();
    loadAbort = null;
  });
</script>

<div class="pg-mailserver">
  <PageHeader
    icon="ri-mail-settings-line"
    title={t('mailserver.title')}
    subtitle={t('mailserver.subtitle')}
  >
    {#snippet actions()}
      <a href="#/mail" class="btn btn--secondary btn--sm">
        <i class="ri-mail-line" aria-hidden="true"></i>
        <span>Buka Webmail Klien</span>
      </a>
      <a
        href="/webmail/"
        class="btn btn--secondary btn--sm"
        target="_blank"
        rel="noopener noreferrer"
      >
        <i class="ri-external-link-line" aria-hidden="true"></i>
        <span>Portal Webmail</span>
      </a>
      {#if !forbidden}
        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={() => void loadAll(true)}
          disabled={loading}
        >
          <i class="ri-refresh-line {loading ? 'spin' : ''}" aria-hidden="true"></i>
          <span>Segarkan</span>
        </button>
      {/if}
    {/snippet}
  </PageHeader>

  {#if !initialized && loading}
    <section class="card" aria-busy="true">
      <div class="state state--loading">
        <span class="spinner" aria-hidden="true"></span>
        <span class="state__desc">Memuat status stack dan domain Mail Server...</span>
      </div>
    </section>
  {:else if forbidden}
    <section class="card" role="alert" aria-label="Akses terbatas">
      <div class="card__body">
        <div class="alert alert--warning">
          <i class="ri-lock-2-line" aria-hidden="true"></i>
          <div>
            <strong>Akses Khusus Administrator</strong>
            <p>
              Halaman manajemen Mail Server &amp; Email hanya dapat diakses oleh akun dengan peran
              <strong>admin</strong>. Akun Anda saat ini (<strong>viewer</strong>) tidak memiliki
              izin untuk mengelola stack Postfix, Dovecot, Rspamd, domain mail, atau akun email.
            </p>
          </div>
        </div>
      </div>
    </section>
  {:else}
    {#if loadError}
      <div class="alert alert--danger" role="alert">
        <i class="ri-error-warning-line" aria-hidden="true"></i>
        <span>{loadError}</span>
        <button
          type="button"
          class="btn btn--secondary btn--xs"
          onclick={() => void loadAll(true)}
          disabled={loading}
        >
          <i class="ri-refresh-line" aria-hidden="true"></i>
          <span>Coba Lagi</span>
        </button>
      </div>
    {/if}

    {#if !loadError || status !== null || domains.length > 0}
      <!-- Navigasi 5 tab manajemen Mail Server -->
      <div class="ms-tabs-wrap">
        <div class="tabs" role="tablist" aria-label="Navigasi Mail Server">
          {#each TABS as tab (tab.id)}
            <button
              type="button"
              role="tab"
              id="ms-tab-{tab.id}"
              class="tabs__tab"
              class:is-active={activeTab === tab.id}
              aria-selected={activeTab === tab.id}
              aria-controls="ms-panel-{tab.id}"
              onclick={() => selectTab(tab.id)}
            >
              <i class={tab.icon} aria-hidden="true"></i>
              <span>{tab.label}</span>
              {#if tab.id === 'mailboxes' && totalMailboxes > 0}
                <span class="badge badge--neutral">{totalMailboxes}</span>
              {:else if tab.id === 'domains' && domains.length > 0}
                <span class="badge badge--neutral">{domains.length}</span>
              {:else if tab.id === 'stack' && status && !status.installed}
                <span class="badge badge--warning">Setup</span>
              {/if}
            </button>
          {/each}
        </div>
      </div>

      <!-- Konten tab aktif -->
      <div
        role="tabpanel"
        id="ms-panel-{activeTab}"
        aria-labelledby="ms-tab-{activeTab}"
      >
        {#if activeTab === 'mailboxes'}
          <MailboxesTab
            {domains}
            {availableSiteDomains}
            {selectedDomainId}
            stackInstalled={status?.installed ?? true}
            stackReady={status?.ready ?? true}
            onSelectDomain={handleSelectDomain}
            onDomainsChanged={() => void loadAll()}
            onOpenStackTab={() => selectTab('stack')}
          />
        {:else if activeTab === 'domains'}
          <DomainsDNSTab
            {domains}
            {availableSiteDomains}
            {selectedDomainId}
            onSelectDomain={handleSelectDomain}
            onDomainsChanged={() => void loadAll()}
          />
        {:else if activeTab === 'dmarc'}
          <DmarcAnalyticsTab
            {domains}
            {selectedDomainId}
            onSelectDomain={handleSelectDomain}
          />
        {:else if activeTab === 'stack'}
          <StackOverviewTab
            {status}
            {loading}
            onRefresh={() => void loadAll(true)}
          />
        {:else if activeTab === 'queue'}
          <QueueLogsTab />
        {/if}
      </div>
    {/if}
  {/if}
</div>
