<script lang="ts">
  import { onDestroy } from 'svelte';
  import { mailserverApi } from '../../lib/mailserver/client';
  import type {
    DMARCAnalyticsSummary,
    DMARCReport,
    DMARCSourceRecord,
    MailDomain,
  } from '../../lib/mailserver/types';
  import { toast } from '../../lib/stores/toast.svelte';
  import { formatDate, formatNumber } from '../../lib/utils/format';
  import '../../styles/pages/mailserver/dmarc.css';

  interface Props {
    domains: MailDomain[];
    selectedDomainId: number;
    onSelectDomain: (id: number) => void;
  }

  let { domains, selectedDomainId, onSelectDomain }: Props = $props();

  const MAX_DMARC_UPLOAD_BYTES = 5 * 1024 * 1024;
  const ALLOWED_EXTENSIONS = ['.xml', '.gz', '.zip'];

  interface AuthSummary {
    pass: number;
    fail: number;
    other: number;
  }

  interface EnrichedSourceRow {
    key: string;
    source_ip: string;
    header_from: string;
    spfLabel: string;
    spfTone: string;
    spfDomain: string;
    dkimLabel: string;
    dkimTone: string;
    dkimDomain: string;
    disposition: string;
    total_count: number;
    pass_count: number;
    fail_count: number;
  }

  let days = $state<7 | 30 | 90>(30);
  let summary = $state<DMARCAnalyticsSummary | null>(null);
  let reports = $state<DMARCReport[]>([]);
  let loading = $state(false);
  let error = $state('');
  let importingMailbox = $state(false);
  let importingFile = $state(false);
  let dragOver = $state(false);
  let fileInputEl = $state<HTMLInputElement | null>(null);
  let expandedReportIds = $state<number[]>([]);
  let lastQueryKey = $state('');
  let fetchAbort: AbortController | null = null;
  let fetchSeq = 0;
  let destroyed = false;

  const selectedDomain = $derived(domains.find((d) => d.id === selectedDomainId) ?? null);

  // Urutkan parsing records_json per ID laporan sekali saja agar tabel sumber & panel ekspansi tetap cepat
  const parsedReportRecordsMap = $derived.by(() => {
    const map = new Map<number, DMARCSourceRecord[]>();
    for (const rep of reports) {
      map.set(rep.id, parseRecordsJSON(rep.records_json));
    }
    return map;
  });

  // Perkaya ringkasan sumber pengirim dengan status hasil SPF dan DKIM dari records_json
  const enrichedSources = $derived.by<EnrichedSourceRow[]>(() => {
    if (!summary?.top_sources?.length) return [];

    const authMap = new Map<string, { spf: AuthSummary; dkim: AuthSummary }>();
    for (const rep of reports) {
      const records = parsedReportRecordsMap.get(rep.id) ?? [];
      for (const rec of records) {
        const key = `${(rec.source_ip || '').toLowerCase()}|${(rec.header_from || '').toLowerCase()}`;
        let entry = authMap.get(key);
        if (!entry) {
          entry = {
            spf: { pass: 0, fail: 0, other: 0 },
            dkim: { pass: 0, fail: 0, other: 0 },
          };
          authMap.set(key, entry);
        }
        const cnt = Math.max(0, Number(rec.count) || 0);
        tallyAuthResult(entry.spf, rec.spf_result, cnt);
        tallyAuthResult(entry.dkim, rec.dkim_result, cnt);
      }
    }

    return summary.top_sources.map((src) => {
      const key = `${(src.source_ip || '').toLowerCase()}|${(src.header_from || '').toLowerCase()}`;
      const auth = authMap.get(key);
      const spfInfo = formatAuthBadge(auth?.spf);
      const dkimInfo = formatAuthBadge(auth?.dkim);
      return {
        key,
        source_ip: src.source_ip || '—',
        header_from: src.header_from || '—',
        spfLabel: spfInfo.label,
        spfTone: spfInfo.tone,
        spfDomain: src.spf_domain || '',
        dkimLabel: dkimInfo.label,
        dkimTone: dkimInfo.tone,
        dkimDomain: src.dkim_domain || '',
        disposition: src.disposition || 'none',
        total_count: src.total_count,
        pass_count: src.pass_count,
        fail_count: src.fail_count,
      };
    });
  });

  // Nilai maksimum harian untuk penskalaan batang CSS bertumpuk
  const maxDailyTotal = $derived.by(() => {
    const trend = summary?.daily_trend ?? [];
    let max = 1;
    for (const bucket of trend) {
      if (bucket.total > max) max = bucket.total;
    }
    return max;
  });

  // Muat ulang analitik dan bersihkan data lama seketika saat domain atau rentang waktu berubah
  $effect(() => {
    const dom = selectedDomain;
    const rangeDays = days;
    if (!dom) {
      fetchAbort?.abort();
      fetchAbort = null;
      fetchSeq++;
      lastQueryKey = '';
      summary = null;
      reports = [];
      expandedReportIds = [];
      error = '';
      loading = false;
      return;
    }

    const queryKey = `${dom.id}:${rangeDays}`;
    if (queryKey !== lastQueryKey) {
      lastQueryKey = queryKey;
      summary = null;
      reports = [];
      expandedReportIds = [];
      error = '';
      void fetchReports(dom.id, rangeDays);
    }
  });

  onDestroy(() => {
    destroyed = true;
    fetchAbort?.abort();
    fetchAbort = null;
  });

  function extractError(err: unknown, fallback: string): string {
    if (err && typeof err === 'object' && 'message' in err) {
      const msg = String((err as { message?: unknown }).message ?? '').trim();
      if (msg) return msg;
    }
    return fallback;
  }

  function parseRecordsJSON(raw: string): DMARCSourceRecord[] {
    if (!raw) return [];
    try {
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? (parsed as DMARCSourceRecord[]) : [];
    } catch {
      return [];
    }
  }

  function tallyAuthResult(bucket: AuthSummary, rawResult: string, count: number) {
    const res = (rawResult || '').toLowerCase();
    if (res === 'pass') bucket.pass += count;
    else if (res === 'fail' || res === 'softfail' || res === 'permerror') bucket.fail += count;
    else bucket.other += count;
  }

  function formatAuthBadge(bucket?: AuthSummary): { label: string; tone: string } {
    if (!bucket || bucket.pass + bucket.fail + bucket.other === 0) {
      return { label: '—', tone: 'badge--neutral' };
    }
    if (bucket.pass > 0 && bucket.fail === 0) return { label: 'pass', tone: 'badge--success' };
    if (bucket.fail > 0 && bucket.pass === 0) return { label: 'fail', tone: 'badge--danger' };
    if (bucket.pass > 0 && bucket.fail > 0) return { label: 'campur', tone: 'badge--warning' };
    return { label: 'netral', tone: 'badge--neutral' };
  }

  function authResultBadgeClass(result: string): string {
    const res = (result || '').toLowerCase();
    if (res === 'pass') return 'badge--success';
    if (res === 'fail' || res === 'softfail' || res === 'permerror') return 'badge--danger';
    return 'badge--neutral';
  }

  function dispositionBadgeClass(disposition: string): string {
    const d = (disposition || '').toLowerCase();
    if (d === 'reject') return 'badge--danger';
    if (d === 'quarantine') return 'badge--warning';
    return 'badge--neutral';
  }

  function formatPassRate(rate: number): string {
    if (!Number.isFinite(rate)) return '0%';
    return `${rate.toLocaleString('id-ID', { maximumFractionDigits: 1 })}%`;
  }

  function formatShortDate(isoDate: string): string {
    const parts = isoDate.split('-');
    if (parts.length === 3) return `${parts[2]}/${parts[1]}`;
    return isoDate;
  }

  function toggleReportExpand(reportId: number) {
    if (expandedReportIds.includes(reportId)) {
      expandedReportIds = expandedReportIds.filter((id) => id !== reportId);
    } else {
      expandedReportIds = [...expandedReportIds, reportId];
    }
  }

  async function fetchReports(domainId: number, rangeDays: number) {
    fetchAbort?.abort();
    const controller = new AbortController();
    fetchAbort = controller;
    const reqId = ++fetchSeq;

    loading = true;
    error = '';

    try {
      const res = await mailserverApi.getDMARCReports(domainId, rangeDays, controller.signal);
      if (destroyed || controller.signal.aborted || reqId !== fetchSeq) return;
      summary = res.summary;
      reports = res.reports ?? [];
    } catch (err) {
      if (destroyed || controller.signal.aborted || reqId !== fetchSeq) return;
      error = extractError(err, 'Gagal memuat laporan analitik DMARC.');
    } finally {
      if (!destroyed && reqId === fetchSeq) {
        loading = false;
      }
    }
  }

  async function handleImportFromMailbox() {
    const targetDomain = selectedDomain;
    if (!targetDomain || importingMailbox || importingFile) return;

    const targetDomainId = targetDomain.id;
    importingMailbox = true;

    try {
      const res = await mailserverApi.importDMARCFromMailbox(targetDomainId);
      if (destroyed) return;
      toast.success(
        `Impor dari mailbox selesai: ${res.imported} laporan baru, ${res.skipped} duplikat dilewati.`
      );
      if (selectedDomainId === targetDomainId) {
        // Gunakan nilai days terbaru agar perubahan rentang saat impor berjalan tidak tertimpa
        void fetchReports(targetDomainId, days);
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menarik laporan DMARC dari mailbox dmarc@.'));
      }
    } finally {
      if (!destroyed) importingMailbox = false;
    }
  }

  async function uploadDMARCFile(file: File) {
    const targetDomain = selectedDomain;
    if (!targetDomain || importingFile || importingMailbox) return;

    const lowerName = file.name.toLowerCase();
    if (!ALLOWED_EXTENSIONS.some((ext) => lowerName.endsWith(ext))) {
      toast.error('Format berkas tidak didukung. Unggah laporan .xml, .gz, atau .zip.');
      return;
    }
    if (file.size === 0) {
      toast.error('Berkas laporan DMARC kosong.');
      return;
    }
    if (file.size > MAX_DMARC_UPLOAD_BYTES) {
      toast.error('Ukuran berkas laporan DMARC melebihi batas maksimum 5 MB.');
      return;
    }

    const targetDomainId = targetDomain.id;
    importingFile = true;

    try {
      const res = await mailserverApi.importDMARCFile(targetDomainId, file);
      if (destroyed) return;
      toast.success(
        `Unggahan laporan selesai: ${res.imported} laporan baru, ${res.skipped} duplikat dilewati.`
      );
      if (selectedDomainId === targetDomainId) {
        // Gunakan nilai days terbaru agar perubahan rentang saat impor berjalan tidak tertimpa
        void fetchReports(targetDomainId, days);
      }
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal mengimpor berkas laporan DMARC.'));
      }
    } finally {
      if (!destroyed) importingFile = false;
    }
  }

  function handleFileInputChange(e: Event) {
    const input = e.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (file) {
      void uploadDMARCFile(file);
    }
  }

  function handleDrop(e: DragEvent) {
    e.preventDefault();
    dragOver = false;
    const file = e.dataTransfer?.files?.[0];
    if (file) {
      void uploadDMARCFile(file);
    }
  }
</script>

<div class="pg-mailserver-dmarc">
  <!-- Toolbar pemilihan domain dan rentang waktu -->
  <div class="dmarc-toolbar">
    <div class="dmarc-controls">
      <select
        aria-label="Pilih domain laporan DMARC"
        class="select dmarc-domain-select"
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

      <select
        aria-label="Pilih rentang hari laporan DMARC"
        class="select dmarc-range-select"
        value={days}
        onchange={(e) => {
          const val = Number((e.currentTarget as HTMLSelectElement).value);
          days = val === 7 || val === 90 ? val : 30;
        }}
        disabled={!selectedDomain}
      >
        <option value={7}>7 hari terakhir</option>
        <option value={30}>30 hari terakhir</option>
        <option value={90}>90 hari terakhir</option>
      </select>
    </div>

    {#if selectedDomain}
      <div class="dmarc-controls">
        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={() => fetchReports(selectedDomain.id, days)}
          disabled={loading}
        >
          {#if loading}
            <span class="spinner" aria-hidden="true"></span>
          {:else}
            <i class="ri-refresh-line" aria-hidden="true"></i>
          {/if}
          <span>Muat Ulang</span>
        </button>

        <button
          type="button"
          class="btn btn--primary btn--sm"
          onclick={handleImportFromMailbox}
          disabled={importingMailbox || importingFile}
        >
          {#if importingMailbox}
            <span class="spinner" aria-hidden="true"></span>
            <span>Menarik...</span>
          {:else}
            <i class="ri-inbox-unarchive-line" aria-hidden="true"></i>
            <span>Tarik Laporan dari dmarc@</span>
          {/if}
        </button>
      </div>
    {/if}
  </div>

  {#if domains.length === 0}
    <section class="dmarc-card">
      <div class="empty-state">
        <i class="ri-bar-chart-box-line" aria-hidden="true"></i>
        <div class="empty-state__title">Belum ada domain email untuk dianalisis</div>
        <p class="state__desc">
          Tambahkan domain email terlebih dahulu pada tab <strong>Domain &amp; DNS</strong> agar
          laporan agregat DMARC dapat dikumpulkan dan dipantau.
        </p>
      </div>
    </section>
  {:else if selectedDomain}
    <!-- Zona unggah laporan DMARC XML / .gz / .zip -->
    <section
      class="dmarc-upload-zone {dragOver ? 'is-over' : ''}"
      aria-label="Impor Laporan DMARC"
      ondragover={(e) => {
        e.preventDefault();
        dragOver = true;
      }}
      ondragleave={() => (dragOver = false)}
      ondrop={handleDrop}
    >
      <div class="dmarc-upload-meta">
        <i class="ri-upload-cloud-2-line" aria-hidden="true"></i>
        <div>
          <div><strong>Unggah Laporan XML / .gz / .zip</strong></div>
          <div class="dmarc-upload-hint">
            Seret berkas laporan RUA ke sini atau pilih manual (maksimum 5 MB per berkas).
          </div>
        </div>
      </div>

      <div class="dmarc-upload-actions">
        <input
          bind:this={fileInputEl}
          type="file"
          accept=".xml,.gz,.zip"
          class="dmarc-file-hidden"
          onchange={handleFileInputChange}
          aria-label="Pilih berkas laporan DMARC"
        />
        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={() => fileInputEl?.click()}
          disabled={importingFile || importingMailbox}
        >
          {#if importingFile}
            <span class="spinner" aria-hidden="true"></span>
            <span>Mengunggah...</span>
          {:else}
            <i class="ri-file-upload-line" aria-hidden="true"></i>
            <span>Pilih Berkas</span>
          {/if}
        </button>
      </div>
    </section>

    {#if error}
      <div class="alert alert--danger" role="alert">
        <i class="ri-error-warning-line" aria-hidden="true"></i>
        <span>{error}</span>
      </div>
    {/if}

    <!-- 4 Kartu KPI Ringkasan DMARC -->
    <div class="dmarc-kpi-grid" aria-label="Ringkasan KPI DMARC">
      <div class="dmarc-kpi-card">
        <span class="dmarc-kpi-label">Total Email Dilaporkan</span>
        <span class="dmarc-kpi-val">{formatNumber(summary?.total_messages ?? 0)}</span>
      </div>

      <div class="dmarc-kpi-card">
        <span class="dmarc-kpi-label">Lolos Alignment DMARC (%)</span>
        <span class="dmarc-kpi-val is-pass">{formatPassRate(summary?.pass_rate ?? 0)}</span>
      </div>

      <div class="dmarc-kpi-card">
        <span class="dmarc-kpi-label">Gagal / Potensi Spoofing</span>
        <span class="dmarc-kpi-val {(summary?.fail_count ?? 0) > 0 ? 'is-fail' : ''}">
          {formatNumber(summary?.fail_count ?? 0)}
        </span>
      </div>

      <div class="dmarc-kpi-card">
        <span class="dmarc-kpi-label">Organisasi Pelapor</span>
        <span class="dmarc-kpi-val">{formatNumber(summary?.unique_org_count ?? 0)}</span>
      </div>
    </div>

    {#if loading && !summary}
      <section class="dmarc-card">
        <div class="state state--loading">
          <span class="spinner" aria-hidden="true"></span>
          <span class="state__desc">Memuat analitik dan riwayat laporan DMARC...</span>
        </div>
      </section>
    {:else if !error && (summary?.report_count ?? 0) === 0}
      <section class="dmarc-card">
        <div class="empty-state">
          <i class="ri-shield-check-line" aria-hidden="true"></i>
          <div class="empty-state__title">
            Belum ada laporan DMARC untuk {selectedDomain.domain} dalam {days} hari terakhir
          </div>
          <p class="state__desc">
            Klik <strong>Tarik Laporan dari dmarc@</strong> atau unggah berkas laporan RUA (.xml,
            .gz, .zip) dari penyedia email seperti Google atau Microsoft.
          </p>
        </div>
      </section>
    {:else if summary}
      <!-- Grafik Tren Harian Pass vs Fail berbasis CSS murni -->
      <section class="dmarc-card" aria-label="Tren Harian Pass vs Fail">
        <div class="dmarc-card-head">
          <h2 class="dmarc-card-title">Tren Harian Pass vs Fail</h2>
          <div class="dmarc-legend">
            <span class="dmarc-legend-item">
              <span class="dmarc-legend-dot is-pass" aria-hidden="true"></span>
              <span>Lolos ({formatNumber(summary?.pass_count ?? 0)})</span>
            </span>
            <span class="dmarc-legend-item">
              <span class="dmarc-legend-dot is-fail" aria-hidden="true"></span>
              <span>Gagal ({formatNumber(summary?.fail_count ?? 0)})</span>
            </span>
          </div>
        </div>

        {#if (summary?.daily_trend?.length ?? 0) === 0}
          <div class="empty-state">
            <p class="state__desc">Tidak ada bucket harian untuk rentang waktu ini.</p>
          </div>
        {:else}
          <div class="dmarc-chart" role="img" aria-label="Grafik batang harian email lolos dan gagal DMARC">
            {#each summary?.daily_trend ?? [] as bucket (bucket.date)}
              {@const barH = bucket.total > 0 ? Math.max(4, Math.round((bucket.total / maxDailyTotal) * 100)) : 0}
              {@const passPct = bucket.total > 0 ? (bucket.pass / bucket.total) * 100 : 0}
              {@const failPct = bucket.total > 0 ? Math.max(0, 100 - passPct) : 0}
              <div
                class="dmarc-bar-col"
                title="{bucket.date}: {formatNumber(bucket.pass)} lolos, {formatNumber(bucket.fail)} gagal (total {formatNumber(bucket.total)})"
              >
                <div class="dmarc-bar-wrap">
                  <div class="dmarc-bar-stack" style="--bar-h: {barH}%">
                    <div class="dmarc-bar-pass" style="--pass-pct: {passPct}%"></div>
                    <div class="dmarc-bar-fail" style="--fail-pct: {failPct}%"></div>
                  </div>
                </div>
                <span class="dmarc-bar-date">{formatShortDate(bucket.date)}</span>
              </div>
            {/each}
          </div>
        {/if}
      </section>

      <!-- Tabel Sumber Pengirim -->
      <section class="dmarc-card" aria-label="Tabel Sumber Pengirim">
        <div class="dmarc-card-head">
          <h2 class="dmarc-card-title">Sumber Pengirim ({enrichedSources.length})</h2>
          <span class="field__hint">Baris merah menandakan adanya email gagal alignment / potensi spoofing.</span>
        </div>

        {#if enrichedSources.length === 0}
          <div class="empty-state">
            <p class="state__desc">Tidak ada rincian sumber pengirim pada laporan ini.</p>
          </div>
        {:else}
          <div class="table-wrap">
            <table class="table table--dense">
              <thead>
                <tr>
                  <th>IP Sumber</th>
                  <th>Header From</th>
                  <th>SPF</th>
                  <th>DKIM</th>
                  <th>Disposition</th>
                  <th class="dmarc-align-right">Jumlah</th>
                </tr>
              </thead>
              <tbody>
                {#each enrichedSources as src (src.key)}
                  <tr class={src.fail_count > 0 ? 'dmarc-source-fail' : ''}>
                    <td class="dmarc-cell-mono">{src.source_ip}</td>
                    <td class="dmarc-cell-mono">{src.header_from}</td>
                    <td>
                      <span class="badge {src.spfTone}">{src.spfLabel}</span>
                      {#if src.spfDomain}
                        <span class="dmarc-sub-domain">{src.spfDomain}</span>
                      {/if}
                    </td>
                    <td>
                      <span class="badge {src.dkimTone}">{src.dkimLabel}</span>
                      {#if src.dkimDomain}
                        <span class="dmarc-sub-domain">{src.dkimDomain}</span>
                      {/if}
                    </td>
                    <td>
                      <span class="badge {dispositionBadgeClass(src.disposition)}">
                        {src.disposition}
                      </span>
                    </td>
                    <td class="dmarc-align-right">
                      <div class="dmarc-count-cell">
                        <strong>{formatNumber(src.total_count)}</strong>
                        <span class="dmarc-count-meta">
                          <span class="dmarc-pass-txt">{formatNumber(src.pass_count)} lolos</span>
                          <span class={src.fail_count > 0 ? 'dmarc-fail-txt' : ''}>
                            {formatNumber(src.fail_count)} gagal
                          </span>
                        </span>
                      </div>
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>

      <!-- Riwayat Laporan DMARC (collapsible per laporan) -->
      <section class="dmarc-card" aria-label="Riwayat Laporan DMARC">
        <div class="dmarc-card-head">
          <h2 class="dmarc-card-title">Riwayat Laporan DMARC ({reports.length})</h2>
        </div>

        <div class="table-wrap">
          <table class="table table--dense">
            <thead>
              <tr>
                <th>Organisasi</th>
                <th>Report ID</th>
                <th>Periode</th>
                <th>Policy</th>
                <th class="dmarc-align-right">Total / Lolos / Gagal</th>
              </tr>
            </thead>
            <tbody>
              {#each reports as rep (rep.id)}
                {@const isOpen = expandedReportIds.includes(rep.id)}
                {@const repRecords = parsedReportRecordsMap.get(rep.id) ?? []}
                <tr>
                  <td>
                    <button
                      type="button"
                      class="dmarc-expand-btn"
                      onclick={() => toggleReportExpand(rep.id)}
                      aria-expanded={isOpen}
                    >
                      <i
                        class={isOpen ? 'ri-arrow-down-s-line' : 'ri-arrow-right-s-line'}
                        aria-hidden="true"
                      ></i>
                      <span>{rep.org_name || 'Organisasi tidak dikenal'}</span>
                    </button>
                  </td>
                  <td class="dmarc-cell-mono">{rep.report_id}</td>
                  <td>{formatDate(rep.begin_ts)} – {formatDate(rep.end_ts)}</td>
                  <td>
                    <span class="badge {dispositionBadgeClass(rep.policy_p)}">
                      p={rep.policy_p || 'none'}
                    </span>
                  </td>
                  <td class="dmarc-align-right">
                    <span class="dmarc-count-meta">
                      <strong>{formatNumber(rep.total_count)}</strong>
                      <span class="dmarc-pass-txt">{formatNumber(rep.pass_count)}</span>
                      <span class={rep.fail_count > 0 ? 'dmarc-fail-txt' : ''}>
                        {formatNumber(rep.fail_count)}
                      </span>
                    </span>
                  </td>
                </tr>

                {#if isOpen}
                  <tr>
                    <td colspan="5">
                      <div class="dmarc-detail-row">
                        <div class="dmarc-detail-head">
                          <span>Rincian Sumber Laporan ({repRecords.length} baris)</span>
                          <span>Diimpor: {formatDate(rep.imported_at)}</span>
                        </div>

                        {#if repRecords.length === 0}
                          <p class="field__hint">Tidak ada rincian record tersimpan pada laporan ini.</p>
                        {:else}
                          <div class="table-wrap">
                            <table class="table table--dense">
                              <thead>
                                <tr>
                                  <th>IP Sumber</th>
                                  <th>Header From</th>
                                  <th>SPF</th>
                                  <th>DKIM</th>
                                  <th>Disposition</th>
                                  <th class="dmarc-align-right">Jumlah</th>
                                </tr>
                              </thead>
                              <tbody>
                                {#each repRecords as rec, idx (`${rep.id}-${idx}`)}
                                  <tr class={!rec.aligned ? 'dmarc-source-fail' : ''}>
                                    <td class="dmarc-cell-mono">{rec.source_ip || '—'}</td>
                                    <td class="dmarc-cell-mono">{rec.header_from || '—'}</td>
                                    <td>
                                      <span class="badge {authResultBadgeClass(rec.spf_result)}">
                                        {rec.spf_result || '—'}
                                      </span>
                                    </td>
                                    <td>
                                      <span class="badge {authResultBadgeClass(rec.dkim_result)}">
                                        {rec.dkim_result || '—'}
                                      </span>
                                    </td>
                                    <td>
                                      <span class="badge {dispositionBadgeClass(rec.disposition)}">
                                        {rec.disposition || 'none'}
                                      </span>
                                    </td>
                                    <td class="dmarc-align-right dmarc-cell-mono">
                                      {formatNumber(rec.count)}
                                    </td>
                                  </tr>
                                {/each}
                              </tbody>
                            </table>
                          </div>
                        {/if}
                      </div>
                    </td>
                  </tr>
                {/if}
              {/each}
            </tbody>
          </table>
        </div>
      </section>
    {/if}
  {/if}
</div>
