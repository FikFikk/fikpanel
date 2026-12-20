// Klien REST & SSE admin Mail Server (/api/mailserver/*) — semua request HTTP wajib melalui apiFetch.
import { apiFetch } from '../api';
import type {
  CreateAliasInput,
  CreateAliasResponse,
  CreateMailDomainInput,
  CreateMailDomainResponse,
  CreateMailboxInput,
  DMARCImportResponse,
  DMARCPolicyInput,
  DMARCReportsResponse,
  DomainDNSResponse,
  InstallDoneEvent,
  InstallStartResponse,
  InstallTaskResponse,
  IssueTLSResponse,
  ListDomainsResponse,
  ListMailboxesResponse,
  MailboxMutationResponse,
  MailboxSSOResponse,
  QueueAction,
  QueueResponse,
  RotateDKIMResponse,
  StackStatus,
  SyncCloudflareResponse,
  SyncWebmailVhostResponse,
  UpdateMailboxInput,
  UpdatePolicyResponse,
  UpdateRelayInput,
  UpdateRelayResponse,
} from './types';

export interface InstallStreamHandlers {
  onLog: (line: string, seq?: number) => void;
  onDone: (event: InstallDoneEvent) => void;
  onError?: (err: Event) => void;
}

/** Susun URL SSE log instalasi stack mail server dengan dukungan offset anti-duplikasi. */
export function installStreamUrl(taskId: string, offset = 0): string {
  const base = `/api/mailserver/install/${encodeURIComponent(taskId)}/stream`;
  return offset > 0 ? `${base}?offset=${encodeURIComponent(String(offset))}` : base;
}

/** Hubungkan ke stream SSE instalasi stack mail server dan kembalikan fungsi pemutus koneksi. */
export function streamInstall(
  taskId: string,
  handlers: InstallStreamHandlers,
  offset = 0,
): () => void {
  const es = new EventSource(installStreamUrl(taskId, offset), { withCredentials: true });
  let closed = false;

  const close = () => {
    if (closed) return;
    closed = true;
    es.close();
  };

  es.onmessage = (ev) => {
    const parsedSeq = ev.lastEventId ? Number.parseInt(ev.lastEventId, 10) : Number.NaN;
    const seq = Number.isFinite(parsedSeq) && parsedSeq > 0 ? parsedSeq : undefined;
    try {
      const parsed = JSON.parse(ev.data);
      handlers.onLog(typeof parsed === 'string' ? parsed : String(parsed), seq);
    } catch {
      handlers.onLog(String(ev.data ?? ''), seq);
    }
  };

  es.addEventListener('done', (ev) => {
    let payload: InstallDoneEvent = { status: 'failed', error: 'Stream selesai tanpa status' };
    try {
      const parsed = JSON.parse((ev as MessageEvent<string>).data);
      if (parsed && typeof parsed.status === 'string') {
        payload = parsed as InstallDoneEvent;
      }
    } catch {
      // Gunakan fallback gagal bila payload done tidak dapat diurai
    }
    close();
    handlers.onDone(payload);
  });

  es.onerror = (ev) => {
    if (closed) return;
    handlers.onError?.(ev);
    if (es.readyState === EventSource.CLOSED) {
      close();
    }
  };

  return close;
}

export const mailserverApi = {
  getStatus(checkPort25 = false, signal?: AbortSignal) {
    const qs = checkPort25 ? '?check_port25=1' : '';
    return apiFetch<StackStatus>(`/api/mailserver/status${qs}`, { signal });
  },

  startInstall() {
    return apiFetch<InstallStartResponse>('/api/mailserver/install', {
      method: 'POST',
      timeoutMs: 30_000,
    });
  },

  getLatestInstall(offset = 0, signal?: AbortSignal) {
    const qs = offset > 0 ? `?offset=${encodeURIComponent(String(offset))}` : '';
    return apiFetch<InstallTaskResponse>(`/api/mailserver/install/latest${qs}`, { signal, timeoutMs: 15_000 });
  },

  getInstallTask(taskId: string, offset = 0, signal?: AbortSignal) {
    const qs = offset > 0 ? `?offset=${encodeURIComponent(String(offset))}` : '';
    return apiFetch<InstallTaskResponse>(
      `/api/mailserver/install/${encodeURIComponent(taskId)}${qs}`,
      { signal, timeoutMs: 15_000 },
    );
  },

  installStreamUrl,
  streamInstall,

  updateRelay(input: UpdateRelayInput) {
    return apiFetch<UpdateRelayResponse>('/api/mailserver/relay', {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  listDomains(signal?: AbortSignal) {
    return apiFetch<ListDomainsResponse>('/api/mailserver/domains', { signal });
  },

  createDomain(input: CreateMailDomainInput) {
    return apiFetch<CreateMailDomainResponse>('/api/mailserver/domains', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  deleteDomain(id: number, purgeMaildir = false) {
    const qs = purgeMaildir ? '?purge_maildir=1' : '';
    return apiFetch<{ ok: boolean }>(`/api/mailserver/domains/${id}${qs}`, {
      method: 'DELETE',
    });
  },

  getDomainDNS(id: number, checkPort25 = false, signal?: AbortSignal) {
    const qs = checkPort25 ? '?check_port25=1' : '';
    return apiFetch<DomainDNSResponse>(`/api/mailserver/domains/${id}/dns${qs}`, {
      signal,
      timeoutMs: 45_000,
    });
  },

  updateDomainPolicy(id: number, input: DMARCPolicyInput) {
    return apiFetch<UpdatePolicyResponse>(`/api/mailserver/domains/${id}/policy`, {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  rotateDKIM(id: number) {
    return apiFetch<RotateDKIMResponse>(`/api/mailserver/domains/${id}/dkim/rotate`, {
      method: 'POST',
    });
  },

  syncCloudflare(id: number) {
    return apiFetch<SyncCloudflareResponse>(`/api/mailserver/domains/${id}/dns/sync-cloudflare`, {
      method: 'POST',
      timeoutMs: 60_000,
    });
  },

  issueTLS(id: number) {
    return apiFetch<IssueTLSResponse>(`/api/mailserver/domains/${id}/tls/issue`, {
      method: 'POST',
      timeoutMs: 120_000,
    });
  },

  syncWebmailVhost(id: number) {
    return apiFetch<SyncWebmailVhostResponse>(`/api/mailserver/domains/${id}/webmail-vhost`, {
      method: 'POST',
      timeoutMs: 60_000,
    });
  },

  // Gunakan domainId = 0 untuk mengambil seluruh mailbox dan alias lintas semua domain
  listMailboxes(domainId: number, signal?: AbortSignal) {
    return apiFetch<ListMailboxesResponse>(`/api/mailserver/domains/${domainId}/mailboxes`, { signal });
  },

  createMailbox(domainId: number, input: CreateMailboxInput) {
    return apiFetch<MailboxMutationResponse>(`/api/mailserver/domains/${domainId}/mailboxes`, {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  updateMailbox(id: number, input: UpdateMailboxInput) {
    return apiFetch<MailboxMutationResponse>(`/api/mailserver/mailboxes/${id}`, {
      method: 'PUT',
      body: JSON.stringify(input),
    });
  },

  deleteMailbox(id: number, purgeFiles = false) {
    const qs = purgeFiles ? '?purge_files=1' : '';
    return apiFetch<{ ok: boolean }>(`/api/mailserver/mailboxes/${id}${qs}`, {
      method: 'DELETE',
    });
  },

  createMailboxSSO(id: number) {
    return apiFetch<MailboxSSOResponse>(`/api/mailserver/mailboxes/${id}/sso`, {
      method: 'POST',
    });
  },

  createAlias(domainId: number, input: CreateAliasInput) {
    return apiFetch<CreateAliasResponse>(`/api/mailserver/domains/${domainId}/aliases`, {
      method: 'POST',
      body: JSON.stringify(input),
    });
  },

  deleteAlias(id: number) {
    return apiFetch<{ ok: boolean }>(`/api/mailserver/aliases/${id}`, {
      method: 'DELETE',
    });
  },

  getDMARCReports(domainId: number, days = 30, signal?: AbortSignal) {
    const qs = new URLSearchParams({ days: String(days) });
    return apiFetch<DMARCReportsResponse>(`/api/mailserver/domains/${domainId}/dmarc/reports?${qs.toString()}`, {
      signal,
    });
  },

  importDMARCFile(domainId: number, file: File) {
    const fd = new FormData();
    fd.append('file', file, file.name);
    return apiFetch<DMARCImportResponse>(`/api/mailserver/domains/${domainId}/dmarc/import`, {
      method: 'POST',
      body: fd,
      timeoutMs: 60_000,
    });
  },

  importDMARCFromMailbox(domainId: number) {
    return apiFetch<DMARCImportResponse>(`/api/mailserver/domains/${domainId}/dmarc/import`, {
      method: 'POST',
      body: JSON.stringify({ source: 'mailbox' }),
      timeoutMs: 90_000,
    });
  },

  getQueue(lines = 100, signal?: AbortSignal) {
    const qs = new URLSearchParams({ lines: String(lines) });
    return apiFetch<QueueResponse>(`/api/mailserver/queue?${qs.toString()}`, { signal });
  },

  runQueueAction(action: QueueAction, queueId?: string) {
    return apiFetch<{ ok: boolean }>(`/api/mailserver/queue/${action}`, {
      method: 'POST',
      body: action === 'delete' ? JSON.stringify({ queue_id: queueId ?? '' }) : JSON.stringify({}),
      timeoutMs: 45_000,
    });
  },

  flushQueue() {
    return mailserverApi.runQueueAction('flush');
  },

  deleteQueueItem(queueId: string) {
    return mailserverApi.runQueueAction('delete', queueId);
  },

  deleteAllQueue() {
    return mailserverApi.runQueueAction('delete_all');
  },
};
