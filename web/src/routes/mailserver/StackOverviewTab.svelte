<script lang="ts">
  import { onDestroy, tick } from 'svelte';
  import { mailserverApi } from '../../lib/mailserver/client';
  import type { StackServiceStatus, StackStatus, UpdateRelayInput } from '../../lib/mailserver/types';
  import { confirmDialog } from '../../lib/stores/confirm.svelte';
  import { toast } from '../../lib/stores/toast.svelte';
  import '../../styles/pages/mailserver/shared.css';

  interface Props {
    status: StackStatus | null;
    loading: boolean;
    onRefresh: () => void;
  }

  let { status, loading, onRefresh }: Props = $props();

  // Metadata tampilan tiga layanan inti stack Mail Server FikPanel
  const SERVICE_CARDS = [
    {
      key: 'postfix',
      title: 'Postfix',
      role: 'MTA / SMTP (25, 465, 587)',
      icon: 'ri-send-plane-2-line',
    },
    {
      key: 'dovecot',
      title: 'Dovecot',
      role: 'IMAP / LMTP & Maildir',
      icon: 'ri-inbox-archive-line',
    },
    {
      key: 'rspamd',
      title: 'Rspamd',
      role: 'DKIM / DMARC / Filter Spam',
      icon: 'ri-shield-check-line',
    },
  ] as const;

  type InstallPhase = 'idle' | 'running' | 'success' | 'failed';

  // Status hasil pemeriksaan langsung (termasuk probe Port 25) yang melengkapi prop status induk
  let probedStatus = $state<StackStatus | null>(null);
  let lastPropStatus = $state<StackStatus | null>(null);
  let testingPort25 = $state(false);

  // State instalasi 1-klik beserta koneksi SSE log langsung
  let installPhase = $state<InstallPhase>('idle');
  let installTaskId = $state('');
  let installLogs = $state<string[]>([]);
  let installError = $state('');
  let showInstallConsole = $state(false);
  let startingInstall = $state(false);
  let logContainerEl = $state<HTMLPreElement | null>(null);
  let stopInstallStream: (() => void) | null = null;
  let destroyed = false;

  // State form SMTP Relay Host (Smart Host)
  let relayHost = $state('');
  let relayPort = $state<number | null>(587);
  let relayUsername = $state('');
  let relayPassword = $state('');
  let relayClearPassword = $state(false);
  let relayUseTLS = $state(true);
  let relayDirty = $state(false);
  let savingRelay = $state(false);
  let removingRelay = $state(false);
  let relayErrors = $state<{
    host?: string;
    port?: string;
    username?: string;
    password?: string;
  }>({});

  const activeStatus = $derived(probedStatus ?? status);

  // Bersihkan hasil probe lokal apabila induk mengirim objek status yang baru
  $effect(() => {
    if (status !== lastPropStatus) {
      lastPropStatus = status;
      probedStatus = null;
    }
  });

  // Sinkronkan field form SMTP relay dari status server hanya saat pengguna belum menyunting form
  $effect(() => {
    if (relayDirty || !activeStatus) return;
    relayHost = activeStatus.relay_host ?? '';
    relayPort = activeStatus.relay_port && activeStatus.relay_port > 0 ? activeStatus.relay_port : 587;
    relayUsername = activeStatus.relay_username ?? '';
    relayPassword = '';
    relayClearPassword = false;
    relayUseTLS = activeStatus.relay_use_tls ?? true;
  });

  onDestroy(() => {
    destroyed = true;
    stopInstallStream?.();
    stopInstallStream = null;
  });

  function extractError(err: unknown, fallback: string): string {
    if (err && typeof err === 'object' && 'message' in err) {
      const msg = String((err as { message?: unknown }).message ?? '').trim();
      if (msg) return msg;
    }
    return fallback;
  }

  function findService(key: string): StackServiceStatus | null {
    return activeStatus?.services?.find((svc) => svc.name.toLowerCase() === key) ?? null;
  }

  function serviceDotClass(svc: StackServiceStatus | null): string {
    if (!svc) return '';
    if (svc.active) return 'is-active';
    if (svc.installed) return 'is-inactive';
    return 'is-missing';
  }

  function serviceBadgeClass(svc: StackServiceStatus | null): string {
    if (!svc) return 'badge--neutral';
    if (svc.active) return 'badge--success';
    if (svc.installed) return 'badge--warning';
    return 'badge--danger';
  }

  function serviceBadgeText(svc: StackServiceStatus | null): string {
    if (!svc) return loading ? 'Memeriksa...' : 'Belum diketahui';
    if (svc.active) return 'Aktif';
    if (svc.installed) return 'Terpasang (Mati)';
    return 'Belum Terpasang';
  }

  async function scrollLogToBottom() {
    await tick();
    if (logContainerEl) {
      logContainerEl.scrollTop = logContainerEl.scrollHeight;
    }
  }

  function handleRefreshClick() {
    probedStatus = null;
    onRefresh();
  }

  async function handleTestPort25() {
    if (testingPort25) return;
    testingPort25 = true;
    try {
      const fresh = await mailserverApi.getStatus(true);
      if (destroyed) return;
      probedStatus = fresh;
      if (fresh.port25_open === true) {
        toast.success('Port 25 keluar terbuka — server dapat mengirim email langsung.');
      } else if (fresh.port25_open === false) {
        toast.warning('Port 25 keluar diblokir oleh penyedia VPS — gunakan SMTP Relay.');
      } else {
        toast.info('Status Port 25 belum dapat dipastikan.');
      }
    } catch (err) {
      toast.error(extractError(err, 'Gagal menguji koneksi Port 25 keluar.'));
    } finally {
      testingPort25 = false;
    }
  }

  async function handleStartInstall() {
    if (startingInstall || installPhase === 'running') return;

    if (activeStatus?.installed) {
      const confirmed = await confirmDialog({
        title: 'Install Ulang Stack Mail Server?',
        message:
          'Postfix, Dovecot, dan Rspamd sudah terpasang. Menjalankan ulang instalasi akan memperbarui paket dan menulis ulang blok konfigurasi terkelola FikPanel.',
        confirmText: 'Jalankan Install Ulang',
      });
      if (!confirmed || destroyed) return;
    }

    startingInstall = true;
    installError = '';
    installLogs = [];
    installTaskId = '';
    showInstallConsole = true;

    try {
      const res = await mailserverApi.startInstall();
      if (destroyed) return;
      installTaskId = res.task_id;
      installPhase = 'running';

      stopInstallStream?.();
      stopInstallStream = mailserverApi.streamInstall(res.task_id, {
        onLog: (line) => {
          if (destroyed) return;
          installLogs = [...installLogs, line];
          void scrollLogToBottom();
        },
        onDone: (evt) => {
          stopInstallStream = null;
          if (destroyed) return;
          if (evt.status === 'success') {
            installPhase = 'success';
            toast.success('Instalasi stack Mail Server selesai.');
            probedStatus = null;
            onRefresh();
          } else {
            installPhase = 'failed';
            installError = evt.error?.trim() || 'Instalasi gagal; periksa rincian log di atas.';
            toast.error(installError);
          }
          void scrollLogToBottom();
        },
        onError: (ev) => {
          if (destroyed || installPhase !== 'running') return;
          // Abaikan gangguan sementara saat EventSource masih mencoba reconnect (CONNECTING)
          const target = ev.target as EventSource | null;
          if (!target || target.readyState !== EventSource.CLOSED) return;
          stopInstallStream?.();
          stopInstallStream = null;
          installPhase = 'failed';
          installError = 'Koneksi stream log instalasi terputus sebelum proses selesai.';
          toast.error(installError);
        },
      });
    } catch (err) {
      if (destroyed) return;
      installPhase = 'failed';
      installError = extractError(err, 'Gagal memulai instalasi stack Mail Server.');
      toast.error(installError);
    } finally {
      if (!destroyed) startingInstall = false;
    }
  }

  function closeInstallConsole() {
    if (installPhase === 'running') return;
    showInstallConsole = false;
  }

  function validateRelayForm(): UpdateRelayInput | null {
    const errors: typeof relayErrors = {};
    const host = relayHost.trim();
    const portNum = relayPort === null || relayPort === undefined ? Number.NaN : Number(relayPort);
    const username = relayUsername.trim();
    const password = relayPassword.trim();

    if (!host) {
      errors.host = 'Host SMTP relay wajib diisi. Gunakan tombol Hapus Relay untuk menonaktifkan.';
    } else if (/[\s\0[\]]/.test(host)) {
      errors.host = 'Host SMTP relay tidak boleh mengandung spasi atau tanda kurung siku.';
    }

    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      errors.port = 'Port harus berupa angka antara 1 sampai 65535.';
    }

    if (username && /[\s:\0]/.test(username)) {
      errors.username = 'Username tidak boleh mengandung spasi atau tanda titik dua (:).';
    }

    if (password && /[\s\0]/.test(password)) {
      errors.password = 'Password tidak boleh mengandung spasi.';
    }

    relayErrors = errors;
    if (Object.keys(errors).length > 0) return null;

    return {
      host,
      port: portNum,
      username,
      password: relayClearPassword ? '' : password,
      clear_password: relayClearPassword,
      use_tls: relayUseTLS,
    };
  }

  async function handleSaveRelay() {
    if (savingRelay || removingRelay) return;
    const payload = validateRelayForm();
    if (!payload) return;

    savingRelay = true;
    try {
      const res = await mailserverApi.updateRelay(payload);
      if (destroyed) return;
      relayHost = res.relay.host;
      relayPort = res.relay.port || 587;
      relayUsername = res.relay.username;
      relayPassword = '';
      relayClearPassword = false;
      relayUseTLS = res.relay.use_tls;
      relayDirty = false;
      relayErrors = {};
      probedStatus = null;
      toast.success('Konfigurasi SMTP Relay berhasil disimpan dan diterapkan ke Postfix.');
      onRefresh();
    } catch (err) {
      toast.error(extractError(err, 'Gagal menyimpan konfigurasi SMTP Relay.'));
    } finally {
      savingRelay = false;
    }
  }

  async function handleRemoveRelay() {
    if (removingRelay || savingRelay) return;
    const ok = await confirmDialog({
      title: 'Hapus SMTP Relay?',
      message:
        'Postfix akan kembali mengirim email langsung dari IP server ini tanpa melalui smarthost relay. Pastikan Port 25 keluar tidak diblokir.',
      confirmText: 'Hapus Relay',
      tone: 'danger',
    });
    if (!ok || destroyed) return;

    removingRelay = true;
    try {
      await mailserverApi.updateRelay({
        host: '',
        port: 587,
        username: '',
        password: '',
        clear_password: true,
        use_tls: true,
      });
      if (destroyed) return;
      relayHost = '';
      relayPort = 587;
      relayUsername = '';
      relayPassword = '';
      relayClearPassword = false;
      relayUseTLS = true;
      relayDirty = false;
      relayErrors = {};
      probedStatus = null;
      toast.success('SMTP Relay telah dihapus dari konfigurasi Postfix.');
      onRefresh();
    } catch (err) {
      toast.error(extractError(err, 'Gagal menghapus konfigurasi SMTP Relay.'));
    } finally {
      removingRelay = false;
    }
  }

  const port25Status = $derived(activeStatus?.port25_open);
  const stackReady = $derived(Boolean(activeStatus?.ready));
</script>

<div class="pg-mailserver">
  <!-- Kartu status stack inti, identitas server, dan instalasi 1-klik -->
  <section class="ms-hero-card" aria-label="Ringkasan Stack Mail Server">
    <div class="ms-hero-head">
      <div>
        <div class="ms-summary-row">
          <h2 class="card__title">
            <i class="ri-server-line" aria-hidden="true"></i>
            <span>Status Stack Mail Server</span>
          </h2>
          {#if loading && !activeStatus}
            <span class="badge badge--neutral">Memuat...</span>
          {:else if stackReady}
            <span class="badge badge--success">
              <span class="dot dot--success" aria-hidden="true"></span>
              Siap Digunakan
            </span>
          {:else if activeStatus?.installed}
            <span class="badge badge--warning">
              <span class="dot dot--warning" aria-hidden="true"></span>
              Perlu Pemeriksaan Layanan
            </span>
          {:else}
            <span class="badge badge--danger">
              <span class="dot dot--danger" aria-hidden="true"></span>
              Belum Terpasang
            </span>
          {/if}
        </div>

        <!-- Strip identitas server dan konektivitas Port 25 keluar -->
        <div class="ms-hero-meta" aria-label="Identitas server email">
          <span class="ms-mono-chip" title="Hostname sistem">
            <i class="ri-terminal-box-line" aria-hidden="true"></i>
            <span>{activeStatus?.hostname || '—'}</span>
          </span>
          <span class="ms-mono-chip" title="IP publik server">
            <i class="ri-global-line" aria-hidden="true"></i>
            <span>{activeStatus?.server_ip || '—'}</span>
          </span>
          {#if port25Status === true}
            <span class="ms-port25-badge is-open">
              <i class="ri-checkbox-circle-line" aria-hidden="true"></i>
              <span>Port 25: Terbuka</span>
            </span>
          {:else if port25Status === false}
            <span class="ms-port25-badge is-blocked">
              <i class="ri-error-warning-line" aria-hidden="true"></i>
              <span>Port 25: Diblokir — Gunakan SMTP Relay</span>
            </span>
          {:else}
            <span class="ms-port25-badge is-unknown">
              <i class="ri-question-line" aria-hidden="true"></i>
              <span>Port 25: Belum diuji</span>
            </span>
          {/if}
        </div>
      </div>

      <div class="ms-hero-actions">
        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={handleTestPort25}
          disabled={testingPort25}
        >
          {#if testingPort25}
            <span class="spinner" aria-hidden="true"></span>
            <span>Menguji Port 25...</span>
          {:else}
            <i class="ri-radar-line" aria-hidden="true"></i>
            <span>Uji Port 25</span>
          {/if}
        </button>

        <button
          type="button"
          class="btn btn--secondary btn--sm"
          onclick={handleRefreshClick}
          disabled={loading}
        >
          <i class="ri-refresh-line {loading ? 'spin' : ''}" aria-hidden="true"></i>
          <span>Segarkan</span>
        </button>

        <button
          type="button"
          class="btn btn--primary btn--sm"
          onclick={handleStartInstall}
          disabled={startingInstall || installPhase === 'running'}
        >
          {#if startingInstall || installPhase === 'running'}
            <span class="spinner" aria-hidden="true"></span>
            <span>Memasang...</span>
          {:else}
            <i class="ri-download-cloud-2-line" aria-hidden="true"></i>
            <span>{activeStatus?.installed ? 'Install Ulang Stack' : '1-Klik Install Stack'}</span>
          {/if}
        </button>
      </div>
    </div>

    <!-- 3 kartu status layanan inti: Postfix, Dovecot, Rspamd -->
    <div class="ms-services-grid">
      {#each SERVICE_CARDS as meta (meta.key)}
        {@const svc = findService(meta.key)}
        <div class="ms-service-tile">
          <div class="ms-service-lead">
            <span class="ms-dot {serviceDotClass(svc)}" aria-hidden="true"></span>
            <div>
              <div class="ms-service-name">{meta.title}</div>
              <div class="ms-service-ver">{meta.role}</div>
              <div class="ms-service-ver">
                {svc?.version ? `v${svc.version}` : svc?.installed ? 'Versi terdeteksi' : 'Belum tersedia'}
              </div>
            </div>
          </div>
          <span class="badge {serviceBadgeClass(svc)}">{serviceBadgeText(svc)}</span>
        </div>
      {/each}
    </div>

    <!-- Konsol streaming log instalasi SSE -->
    {#if showInstallConsole}
      <div class="ms-install-panel" role="region" aria-label="Log instalasi stack Mail Server">
        <div class="ms-install-head">
          <div class="ms-install-title">
            <i class="ri-terminal-line" aria-hidden="true"></i>
            <span>Log Instalasi Stack</span>
            {#if installTaskId}
              <span class="ms-mono-chip">#{installTaskId.slice(0, 8)}</span>
            {/if}
            {#if installPhase === 'running'}
              <span class="badge badge--info">
                <span class="spinner" aria-hidden="true"></span>
                Memasang...
              </span>
            {:else if installPhase === 'success'}
              <span class="badge badge--success">Selesai</span>
            {:else if installPhase === 'failed'}
              <span class="badge badge--danger">Gagal</span>
            {/if}
          </div>

          <button
            type="button"
            class="btn btn--ghost btn--xs"
            onclick={closeInstallConsole}
            disabled={installPhase === 'running'}
            aria-label="Tutup log instalasi"
            title="Tutup konsol log"
          >
            <i class="ri-close-line" aria-hidden="true"></i>
          </button>
        </div>

        {#if installError}
          <div class="alert alert--danger" role="alert">
            <i class="ri-error-warning-line" aria-hidden="true"></i>
            <span>{installError}</span>
          </div>
        {/if}

        <pre
          class="ms-install-log"
          bind:this={logContainerEl}
          aria-live="polite"
        >{installLogs.length > 0 ? installLogs.join('\n') : 'Menunggu keluaran dari server...'}</pre>
      </div>
    {/if}
  </section>

  <!-- Kartu konfigurasi opsional SMTP Relay Host (Smart Host) -->
  <section class="card" aria-label="Konfigurasi SMTP Relay Host">
    <header class="card__head">
      <div class="card__title">
        <i class="ri-route-line" aria-hidden="true"></i>
        <span>SMTP Relay Host (Smart Host)</span>
        {#if activeStatus?.relay_configured}
          <span class="badge badge--success">Aktif</span>
        {:else}
          <span class="badge badge--neutral">Nonaktif</span>
        {/if}
      </div>
      {#if activeStatus?.relay_configured && activeStatus.relay_host}
        <span class="ms-mono-chip">{activeStatus.relay_host}:{activeStatus.relay_port || 587}</span>
      {/if}
    </header>

    <form
      onsubmit={(e) => {
        e.preventDefault();
        handleSaveRelay();
      }}
      novalidate
    >
      <div class="card__body ms-relay-card-body">
        {#if port25Status === false && !activeStatus?.relay_configured}
          <div class="alert alert--warning" role="status">
            <i class="ri-alert-line" aria-hidden="true"></i>
            <span>
              Port 25 keluar server ini terdeteksi diblokir. Konfigurasikan SMTP Relay eksternal
              (seperti Brevo, Mailgun, Amazon SES, atau Postmark) agar email keluar tetap terkirim.
            </span>
          </div>
        {/if}

        <div class="ms-relay-grid">
          <div class="field">
            <label class="field__label" for="ms-relay-host">Host SMTP Relay</label>
            <input
              id="ms-relay-host"
              type="text"
              class="input input--mono"
              placeholder="smtp.brevo.com"
              bind:value={relayHost}
              oninput={() => {
                relayDirty = true;
                relayErrors = { ...relayErrors, host: undefined };
              }}
              aria-invalid={relayErrors.host ? 'true' : undefined}
              disabled={savingRelay || removingRelay}
            />
            {#if relayErrors.host}
              <span class="field__error">{relayErrors.host}</span>
            {/if}
          </div>

          <div class="field">
            <label class="field__label" for="ms-relay-port">Port</label>
            <input
              id="ms-relay-port"
              type="number"
              class="input input--mono"
              min="1"
              max="65535"
              placeholder="587"
              bind:value={relayPort}
              oninput={() => {
                relayDirty = true;
                relayErrors = { ...relayErrors, port: undefined };
              }}
              aria-invalid={relayErrors.port ? 'true' : undefined}
              disabled={savingRelay || removingRelay}
            />
            {#if relayErrors.port}
              <span class="field__error">{relayErrors.port}</span>
            {/if}
          </div>

          <div class="field">
            <label class="field__label" for="ms-relay-user">
              <span>Username</span>
              <em>(opsional)</em>
            </label>
            <input
              id="ms-relay-user"
              type="text"
              class="input input--mono"
              autocomplete="off"
              placeholder="user@provider.com"
              bind:value={relayUsername}
              oninput={() => {
                relayDirty = true;
                relayErrors = { ...relayErrors, username: undefined };
              }}
              aria-invalid={relayErrors.username ? 'true' : undefined}
              disabled={savingRelay || removingRelay}
            />
            {#if relayErrors.username}
              <span class="field__error">{relayErrors.username}</span>
            {/if}
          </div>

          <div class="field">
            <label class="field__label" for="ms-relay-pass">
              <span>Password</span>
              <em>(opsional)</em>
            </label>
            <input
              id="ms-relay-pass"
              type="password"
              class="input input--mono"
              autocomplete="new-password"
              placeholder={activeStatus?.relay_has_password
                ? '•••••••• (tersimpan)'
                : 'Masukkan password relay'}
              bind:value={relayPassword}
              oninput={() => {
                relayDirty = true;
                if (relayPassword) relayClearPassword = false;
                relayErrors = { ...relayErrors, password: undefined };
              }}
              aria-invalid={relayErrors.password ? 'true' : undefined}
              disabled={savingRelay || removingRelay || relayClearPassword}
            />
            {#if relayErrors.password}
              <span class="field__error">{relayErrors.password}</span>
            {/if}
          </div>
        </div>

        <div class="ms-relay-foot">
          <div class="ms-relay-options">
            <label class="ms-check-label">
              <input
                type="checkbox"
                bind:checked={relayUseTLS}
                onchange={() => (relayDirty = true)}
                disabled={savingRelay || removingRelay}
              />
              <span>Gunakan enkripsi TLS / STARTTLS</span>
            </label>

            {#if activeStatus?.relay_has_password}
              <label class="ms-check-label">
                <input
                  type="checkbox"
                  bind:checked={relayClearPassword}
                  onchange={() => {
                    relayDirty = true;
                    if (relayClearPassword) relayPassword = '';
                  }}
                  disabled={savingRelay || removingRelay}
                />
                <span>Hapus password yang tersimpan</span>
              </label>
            {/if}
          </div>

          <div class="ms-hero-actions">
            {#if activeStatus?.relay_configured}
              <button
                type="button"
                class="btn btn--danger btn--sm"
                onclick={handleRemoveRelay}
                disabled={savingRelay || removingRelay}
              >
                {#if removingRelay}
                  <span class="spinner" aria-hidden="true"></span>
                  <span>Menghapus...</span>
                {:else}
                  <i class="ri-delete-bin-line" aria-hidden="true"></i>
                  <span>Hapus Relay</span>
                {/if}
              </button>
            {/if}

            <button
              type="submit"
              class="btn btn--primary btn--sm"
              disabled={savingRelay || removingRelay}
            >
              {#if savingRelay}
                <span class="spinner" aria-hidden="true"></span>
                <span>Menyimpan...</span>
              {:else}
                <i class="ri-save-3-line" aria-hidden="true"></i>
                <span>Simpan Relay</span>
              {/if}
            </button>
          </div>
        </div>
      </div>
    </form>
  </section>
</div>
