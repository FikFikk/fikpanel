// Klien REST & SSE portal Webmail standalone (/webmail/api/*) yang sepenuhnya terisolasi dari route admin /api/*.
import type { ComposeDraft, MailFolder, MailListPage, MailMessage, MailSendResult } from '../mail/types';

/** Event global saat sesi portal webmail kedaluwarsa atau dicabut (HTTP 401). */
export const WEBMAIL_UNAUTHORIZED_EVENT = 'fikpanel:webmail:unauthorized';

const DEFAULT_TIMEOUT_MS = 30_000;
const WEBMAIL_API_PREFIX = '/webmail/api/';

/** Error terstruktur portal webmail agar UI dapat membedakan status HTTP (401/422/429/503) dan kode diagnostik. */
export class WebmailApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(message: string, status: number, code = '') {
    super(message);
    this.name = 'WebmailApiError';
    this.status = status;
    this.code = code;
  }
}

export interface WebmailMailbox {
  id: number;
  email: string;
  display_name: string;
  domain: string;
  quota_mb: number;
  used_bytes: number;
  signature_html: string;
  external_images_policy: 'ask' | 'always' | 'never' | 'allow' | 'block' | string;
  is_sso: boolean;
}

export interface WebmailAuthResponse {
  ok: boolean;
  mailbox: WebmailMailbox;
  warning?: string;
}

export interface WebmailProfileUpdateInput {
  display_name: string;
  signature_html: string;
  external_images_policy: string;
  current_password?: string;
  new_password?: string;
}

export interface WebmailListMessagesParams {
  folder: string;
  cursor?: number;
  before?: number;
  limit?: number;
  q?: string;
  search?: string;
  deep?: boolean;
  unread?: boolean;
  starred?: boolean;
}

export interface WebmailFlagsPayload {
  folder: string;
  uids: number[];
  add: string[];
  remove: string[];
}

export interface WebmailMovePayload {
  folder: string;
  uids: number[];
  target: string;
}

export interface WebmailDeletePayload {
  folder: string;
  uids: number[];
  permanent: boolean;
}

interface WebmailFetchOptions extends RequestInit {
  timeoutMs?: number;
}

// Konversi teks/HTML signature mailbox menjadi teks polos aman tanpa innerHTML atau {@html}
export function signatureToPlainText(signatureHtml: string): string {
  const raw = (signatureHtml ?? '').trim();
  if (!raw) return '';

  const withoutActiveBlocks = raw
    .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '')
    .replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, '');

  const withLineBreaks = withoutActiveBlocks
    .replace(/<br\s*\/?>/gi, '\n')
    .replace(/<\/(?:p|div|li|tr|h[1-6])>/gi, '\n')
    .replace(/<[^>]+>/g, '');

  const decoded = withLineBreaks
    .replace(/&nbsp;/gi, ' ')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/&amp;/gi, '&');

  return decoded
    .replace(/\r\n/g, '\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
}

// Susun FormData multipart sesuai kontrak parseComposeRequest backend untuk kirim atau simpan draf
export function buildWebmailComposeForm(draft: ComposeDraft, files: File[]): FormData {
  const fd = new FormData();
  fd.append(
    'payload',
    JSON.stringify({
      to: draft.to,
      cc: draft.cc,
      bcc: draft.bcc,
      subject: draft.subject,
      text: draft.text,
      in_reply_to: draft.in_reply_to,
      references: draft.references,
      reply_folder: draft.reply_folder,
      reply_uid: draft.reply_uid,
      forward_folder: draft.forward_folder,
      forward_uid: draft.forward_uid,
      draft_uid: draft.draft_uid,
    }),
  );
  for (const file of files) {
    fd.append('files', file, file.name);
  }
  return fd;
}

// Wrapper HTTP terisolasi untuk seluruh panggilan /webmail/api/* dengan header CSRF X-Webmail-Request
async function webmailFetch<T = any>(endpoint: string, options: WebmailFetchOptions = {}): Promise<T> {
  // Cegah keras agar portal standalone tidak pernah menyentuh endpoint admin /api/*
  if (!endpoint.startsWith(WEBMAIL_API_PREFIX)) {
    throw new WebmailApiError('Endpoint portal webmail harus diawali /webmail/api/', 0);
  }

  const { timeoutMs = DEFAULT_TIMEOUT_MS, signal: externalSignal, ...init } = options;
  const method = (init.method || 'GET').toUpperCase();
  const headers = new Headers(init.headers || {});

  if (method === 'POST' || method === 'PUT' || method === 'DELETE' || method === 'PATCH') {
    headers.set('X-Webmail-Request', '1');
    if (!headers.has('Content-Type') && !(init.body instanceof FormData)) {
      headers.set('Content-Type', 'application/json');
    }
  }
  headers.set('Accept', 'application/json');

  const ctl = new AbortController();
  const onExternalAbort = () => ctl.abort(externalSignal?.reason);
  if (externalSignal) {
    if (externalSignal.aborted) ctl.abort(externalSignal.reason);
    else externalSignal.addEventListener('abort', onExternalAbort, { once: true });
  }
  const timer = timeoutMs > 0 ? setTimeout(() => ctl.abort(new DOMException('Timeout', 'TimeoutError')), timeoutMs) : undefined;

  let res: Response;
  try {
    res = await fetch(endpoint, {
      ...init,
      method,
      headers,
      signal: ctl.signal,
      credentials: 'same-origin',
      cache: 'no-store',
    });
  } catch (err) {
    const reason = ctl.signal.reason as DOMException | undefined;
    if (reason?.name === 'TimeoutError') {
      throw new WebmailApiError('Server webmail tidak merespons (timeout), coba lagi', 0);
    }
    if ((err as Error).name === 'AbortError') throw err;
    throw new WebmailApiError('Tidak dapat terhubung ke server webmail', 0);
  } finally {
    clearTimeout(timer);
    externalSignal?.removeEventListener('abort', onExternalAbort);
  }

  if (!res.ok) {
    let errMsg = `Permintaan gagal (HTTP ${res.status})`;
    let errCode = '';
    try {
      const data = await res.json();
      if (data && typeof data.error === 'string') errMsg = data.error;
      if (data && typeof data.code === 'string') errCode = data.code;
    } catch {
      // Abaikan bila body error bukan JSON
    }
    if (res.status === 401 && !endpoint.startsWith('/webmail/api/auth/login') && typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent(WEBMAIL_UNAUTHORIZED_EVENT, { detail: errMsg }));
    }
    throw new WebmailApiError(errMsg, res.status, errCode);
  }

  if (res.status === 204) return undefined as T;
  return res.json();
}

export function webmailLogin(email: string, password: string) {
  return webmailFetch<WebmailAuthResponse>('/webmail/api/auth/login', {
    method: 'POST',
    body: JSON.stringify({ email, password }),
  });
}

export function webmailLogout() {
  return webmailFetch<{ ok: boolean }>('/webmail/api/auth/logout', {
    method: 'POST',
  });
}

export function webmailMe(signal?: AbortSignal) {
  return webmailFetch<WebmailAuthResponse>('/webmail/api/auth/me', { signal });
}

export function webmailUpdateProfile(payload: WebmailProfileUpdateInput) {
  return webmailFetch<WebmailAuthResponse>('/webmail/api/auth/profile', {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export function webmailListFolders(signal?: AbortSignal) {
  return webmailFetch<{ folders: MailFolder[] }>('/webmail/api/folders', { signal });
}

export function webmailCreateFolder(name: string) {
  return webmailFetch<{ ok: boolean; name: string }>('/webmail/api/folders', {
    method: 'POST',
    body: JSON.stringify({ name }),
  });
}

export function webmailDeleteFolder(name: string) {
  const qs = new URLSearchParams({ name });
  return webmailFetch<{ ok: boolean }>(`/webmail/api/folders?${qs.toString()}`, {
    method: 'DELETE',
  });
}

export function webmailListMessages(params: WebmailListMessagesParams, signal?: AbortSignal) {
  const qs = new URLSearchParams();
  qs.set('folder', params.folder);
  const cursor = params.cursor ?? params.before;
  if (cursor && cursor > 0) qs.set('cursor', String(cursor));
  if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
  const query = params.search ?? params.q;
  if (query) qs.set('search', query);
  if (params.deep) qs.set('deep', '1');
  if (params.unread) qs.set('unread', '1');
  if (params.starred) qs.set('starred', '1');
  return webmailFetch<MailListPage>(`/webmail/api/messages?${qs.toString()}`, { signal });
}

export function webmailGetMessage(
  uid: number,
  folder: string,
  images = false,
  opts?: { seen?: boolean; signal?: AbortSignal },
) {
  const qs = new URLSearchParams();
  qs.set('folder', folder);
  if (opts?.seen !== false) qs.set('seen', '1');
  if (images) qs.set('images', '1');
  return webmailFetch<MailMessage>(`/webmail/api/messages/${uid}?${qs.toString()}`, {
    signal: opts?.signal,
  });
}

export function webmailSend(formData: FormData) {
  return webmailFetch<MailSendResult>('/webmail/api/messages/send', {
    method: 'POST',
    body: formData,
    timeoutMs: 120_000,
  });
}

export function webmailSaveDraft(formData: FormData) {
  return webmailFetch<{ ok: boolean; uid: number }>('/webmail/api/messages/draft', {
    method: 'POST',
    body: formData,
    timeoutMs: 60_000,
  });
}

export function webmailSetFlags(payload: WebmailFlagsPayload) {
  return webmailFetch<{ ok: boolean }>('/webmail/api/messages/flags', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function webmailMove(payload: WebmailMovePayload) {
  return webmailFetch<{ ok: boolean }>('/webmail/api/messages/move', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function webmailDelete(payload: WebmailDeletePayload) {
  return webmailFetch<{ ok: boolean }>('/webmail/api/messages/delete', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function webmailAttachmentUrl(uid: number, part: string, folder: string, inline = false): string {
  const qs = new URLSearchParams({ folder });
  if (inline) qs.set('inline', '1');
  return `/webmail/api/messages/${uid}/attachments/${encodeURIComponent(part)}?${qs.toString()}`;
}

export function webmailEventsUrl(): string {
  return '/webmail/api/events';
}
