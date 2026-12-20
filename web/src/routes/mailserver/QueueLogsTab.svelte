<script lang="ts">
  import { onDestroy } from 'svelte';
  import { mailserverApi } from '../../lib/mailserver/client';
  import type { QueueItem } from '../../lib/mailserver/types';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { toast } from '../../lib/stores/toast.svelte';
  import { copyText } from '../../lib/utils/browser';
  import { formatBytes } from '../../lib/utils/format';
  import '../../styles/pages/mailserver/queue.css';

  let lineCount = $state<50 | 100 | 250>(100);
  let queue = $state<QueueItem[]>([]);
  let logs = $state<string[]>([]);
  let loading = $state(false);
  let error = $state('');
  let runningAction = $state('');
  let logFilter = $state('');
  let lastLineCount = $state(0);
  let copiedLogs = $state(false);
  let copyTimer: ReturnType<typeof setTimeout> | null = null;
  let fetchAbort: AbortController | null = null;
  let fetchSeq = 0;
  let destroyed = false;

  // Saring baris log secara langsung berdasarkan kata kunci pencarian
  const filteredLogs = $derived.by(() => {
    const q = logFilter.trim().toLowerCase();
    if (!q) return logs;
    return logs.filter((line) => line.toLowerCase().includes(q));
  });

  // Muat antrean dan log otomatis saat komponen dipasang atau jumlah baris diubah
  $effect(() => {
    const lines = lineCount;
    if (lines !== lastLineCount) {
      lastLineCount = lines;
      void fetchQueue(lines);
    }
  });

  onDestroy(() => {
    destroyed = true;
    fetchAbort?.abort();
    fetchAbort = null;
    if (copyTimer) clearTimeout(copyTimer);
  });

  function extractError(err: unknown, fallback: string): string {
    if (err && typeof err === 'object' && 'message' in err) {
      const msg = String((err as { message?: unknown }).message ?? '').trim();
      if (msg) return msg;
    }
    return fallback;
  }

  function queueBadgeClass(name: string): string {
    const norm = (name || '').toLowerCase();
    if (norm === 'active') return 'badge--info';
    if (norm === 'deferred') return 'badge--warning';
    if (norm === 'hold') return 'badge--danger';
    return 'badge--neutral';
  }

  function logLineClass(line: string): string {
    if (/\b(?:error|fatal|panic|reject(?:ed)?|bounce(?:d)?|failed|denied|refused)\b/i.test(line)) {
      return 'is-err';
    }
    if (/\b(?:warn(?:ing)?|deferred|timeout|retry|greylist)\b/i.test(line)) {
      return 'is-warn';
    }
    return '';
  }

  async function fetchQueue(lines = lineCount) {
    fetchAbort?.abort();
    const controller = new AbortController();
    fetchAbort = controller;
    const reqId = ++fetchSeq;

    loading = true;
    error = '';

    try {
      const res = await mailserverApi.getQueue(lines, controller.signal);
      if (destroyed || controller.signal.aborted || reqId !== fetchSeq) return;
      queue = res.queue ?? [];
      logs = res.logs ?? [];
      error = res.queue_error ?? '';
    } catch (err) {
      if (destroyed || controller.signal.aborted || reqId !== fetchSeq) return;
      error = extractError(err, 'Gagal membaca antrean Postfix dan log mail server.');
    } finally {
      if (!destroyed && reqId === fetchSeq) {
        loading = false;
      }
    }
  }

  async function handleFlushQueue() {
    if (runningAction) return;
    runningAction = 'flush';

    try {
      await mailserverApi.flushQueue();
      if (destroyed) return;
      toast.success('Perintah flush dikirim — Postfix sedang mencoba mengirim ulang semua antrean.');
      void fetchQueue(lineCount);
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal melakukan flush antrean Postfix.'));
      }
    } finally {
      if (!destroyed) runningAction = '';
    }
  }

  async function handleDeleteItem(item: QueueItem) {
    if (runningAction || !item.queue_id) return;
    const recipientText = item.recipients?.length ? item.recipients.join(', ') : '—';
    const confirmed = await confirmDialog({
      title: `Hapus pesan ${item.queue_id} dari antrean?`,
      message: `Pesan dari ${item.sender || '—'} menuju ${recipientText} akan dihapus permanen dari antrean Postfix.`,
      confirmText: 'Hapus Pesan',
      tone: 'danger',
    });
    if (!confirmed || destroyed) return;

    runningAction = `delete:${item.queue_id}`;
    try {
      await mailserverApi.deleteQueueItem(item.queue_id);
      if (destroyed) return;
      toast.success(`Pesan ${item.queue_id} berhasil dihapus dari antrean.`);
      void fetchQueue(lineCount);
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, `Gagal menghapus pesan ${item.queue_id} dari antrean.`));
      }
    } finally {
      if (!destroyed) runningAction = '';
    }
  }

  async function handleDeleteAllQueue() {
    if (runningAction) return;
    const confirmed = await confirmDialog({
      title: 'Hapus semua pesan dalam antrean Postfix?',
      message: `Seluruh ${queue.length} pesan yang sedang menunggu pengiriman akan dihapus permanen dan tidak dapat dipulihkan.`,
      confirmText: 'Hapus Semua Antrean',
      tone: 'danger',
    });
    if (!confirmed || destroyed) return;

    runningAction = 'delete_all';
    try {
      await mailserverApi.deleteAllQueue();
      if (destroyed) return;
      toast.success('Seluruh antrean Postfix berhasil dikosongkan.');
      void fetchQueue(lineCount);
    } catch (err) {
      if (!destroyed) {
        toast.error(extractError(err, 'Gagal menghapus seluruh antrean Postfix.'));
      }
    } finally {
      if (!destroyed) runningAction = '';
    }
  }

  async function handleCopyLogs() {
    if (filteredLogs.length === 0) return;
    try {
      await copyText(filteredLogs.join('\n'));
      if (destroyed) return;
      copiedLogs = true;
      if (copyTimer) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => {
        if (!destroyed) copiedLogs = false;
      }, 2000);
      toast.success(`${filteredLogs.length} baris log disalin ke clipboard.`);
    } catch {
      if (!destroyed) toast.error('Tidak dapat menyalin log ke clipboard.');
    }
  }
</script>

<div class="pg-mailserver-queue">
  <!-- Toolbar aksi antrean dan pemilih jumlah baris log -->
  <div class="q-toolbar">
    <div class="q-actions">
      <select
        aria-label="Jumlah baris log mail server"
        class="select q-lines-select"
        value={lineCount}
        onchange={(e) => {
          const val = Number((e.currentTarget as HTMLSelectElement).value);
          lineCount = val === 50 || val === 250 ? val : 100;
        }}
      >
        <option value={50}>50 baris log</option>
        <option value={100}>100 baris log</option>
        <option value={250}>250 baris log</option>
      </select>

      <button
        type="button"
        class="btn btn--secondary btn--sm"
        onclick={() => fetchQueue(lineCount)}
        disabled={loading}
      >
        {#if loading}
          <span class="spinner" aria-hidden="true"></span>
        {:else}
          <i class="ri-refresh-line" aria-hidden="true"></i>
        {/if}
        <span>Muat Ulang</span>
      </button>
    </div>

    <div class="q-actions">
      <button
        type="button"
        class="btn btn--primary btn--sm"
        onclick={handleFlushQueue}
        disabled={Boolean(runningAction) || loading}
      >
        {#if runningAction === 'flush'}
          <span class="spinner" aria-hidden="true"></span>
          <span>Memproses...</span>
        {:else}
          <i class="ri-send-plane-line" aria-hidden="true"></i>
          <span>Flush Semua Antrean</span>
        {/if}
      </button>

      <button
        type="button"
        class="btn btn--danger btn--sm"
        onclick={handleDeleteAllQueue}
        disabled={Boolean(runningAction) || loading || queue.length === 0}
      >
        {#if runningAction === 'delete_all'}
          <span class="spinner" aria-hidden="true"></span>
          <span>Menghapus...</span>
        {:else}
          <i class="ri-delete-bin-6-line" aria-hidden="true"></i>
          <span>Hapus Semua Antrean</span>
        {/if}
      </button>
    </div>
  </div>

  {#if error}
    <div class="alert alert--danger" role="alert">
      <i class="ri-error-warning-line" aria-hidden="true"></i>
      <span>{error}</span>
    </div>
  {/if}

  <!-- Kartu Tabel Antrean Postfix -->
  <section class="q-card" aria-label="Antrean Postfix">
    <div class="q-card-head">
      <h2 class="q-card-title">Antrean Postfix ({queue.length})</h2>
      <span class="badge {error ? 'badge--danger' : queue.length > 0 ? 'badge--warning' : 'badge--success'}">
        {error ? 'Gagal memuat' : queue.length > 0 ? `${queue.length} pesan menunggu` : 'Antrean bersih'}
      </span>
    </div>

    {#if loading && queue.length === 0 && logs.length === 0}
      <div class="state state--loading">
        <span class="spinner" aria-hidden="true"></span>
        <span class="state__desc">Membaca antrean Postfix...</span>
      </div>
    {:else if !error && queue.length === 0}
      <div class="empty-state">
        <i class="ri-checkbox-circle-line" aria-hidden="true"></i>
        <div class="empty-state__title">Tidak ada email tertahan di antrean</div>
        <p class="state__desc">Seluruh pengiriman keluar telah diproses oleh Postfix.</p>
      </div>
    {:else if queue.length > 0}
      <div class="table-wrap">
        <table class="table table--dense">
          <thead>
            <tr>
              <th>Queue ID</th>
              <th>Pengirim</th>
              <th>Penerima</th>
              <th class="q-align-right">Ukuran</th>
              <th>Status</th>
              <th>Alasan Tunda</th>
              <th class="q-align-right">Aksi</th>
            </tr>
          </thead>
          <tbody>
            {#each queue as item (item.queue_id)}
              <tr>
                <td>
                  <span class="q-id-badge">{item.queue_id}</span>
                </td>
                <td class="q-cell-mono">{item.sender || '—'}</td>
                <td>
                  <div class="q-recipients">
                    {#if item.recipients?.length}
                      {#each item.recipients as rcpt, idx (`${item.queue_id}-rcpt-${idx}`)}
                        <span>{rcpt}</span>
                      {/each}
                    {:else}
                      <span>—</span>
                    {/if}
                  </div>
                </td>
                <td class="q-align-right q-cell-mono">{formatBytes(item.message_size)}</td>
                <td>
                  <span class="badge {queueBadgeClass(item.queue_name)}">
                    {item.queue_name || 'unknown'}
                  </span>
                </td>
                <td>
                  {#if item.delay_reason}
                    <div class="q-delay-note">{item.delay_reason}</div>
                  {:else}
                    <span class="field__hint">—</span>
                  {/if}
                </td>
                <td class="q-align-right">
                  <button
                    type="button"
                    class="btn btn--danger btn--xs"
                    onclick={() => handleDeleteItem(item)}
                    disabled={Boolean(runningAction)}
                    aria-label="Hapus antrean {item.queue_id}"
                    title="Hapus pesan dari antrean"
                  >
                    {#if runningAction === `delete:${item.queue_id}`}
                      <span class="spinner" aria-hidden="true"></span>
                    {:else}
                      <i class="ri-delete-bin-line" aria-hidden="true"></i>
                    {/if}
                    <span>Hapus</span>
                  </button>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <!-- Kartu Log Mail Server -->
  <section class="q-card" aria-label="Log Mail Server">
    <div class="q-card-head">
      <h2 class="q-card-title">
        Log Mail Server
        <span class="badge badge--neutral">{filteredLogs.length}/{logs.length} baris</span>
      </h2>

      <div class="q-log-controls">
        <div class="input-wrap q-search-wrap">
          <i class="ri-search-line input__icon" aria-hidden="true"></i>
          <input
            type="text"
            class="input input--search"
            placeholder="Filter log (error, domain, queue ID)..."
            aria-label="Filter baris log mail server"
            bind:value={logFilter}
          />
          {#if logFilter}
            <button
              type="button"
              class="q-clear-btn"
              onclick={() => (logFilter = '')}
              aria-label="Bersihkan filter log"
              title="Bersihkan filter"
            >
              <i class="ri-close-line" aria-hidden="true"></i>
            </button>
          {/if}
        </div>

        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={handleCopyLogs}
          disabled={filteredLogs.length === 0}
        >
          <i class={copiedLogs ? 'ri-check-line' : 'ri-file-copy-line'} aria-hidden="true"></i>
          <span>{copiedLogs ? 'Disalin' : 'Salin Log'}</span>
        </button>
      </div>
    </div>

    {#if !error || filteredLogs.length > 0}
      <div class="q-log-viewer" role="region" aria-label="Isi log mail server">
        {#if !error && filteredLogs.length === 0}
          <div class="q-log-empty">
            {logs.length === 0
              ? 'Belum ada log mail server yang terbaca dari server.'
              : 'Tidak ada baris log yang cocok dengan kata kunci filter.'}
          </div>
        {:else if filteredLogs.length > 0}
          <pre class="q-log-pre"><code>{#each filteredLogs as line, idx (idx)}<span class="q-log-line {logLineClass(line)}"><span class="q-log-num">{idx + 1}</span><span>{line}</span></span>{/each}</code></pre>
        {/if}
      </div>
    {/if}
  </section>
</div>
