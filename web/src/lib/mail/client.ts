// Klien REST & SSE Webmail — semua permintaan HTTP wajib lewat apiFetch (CSRF + timeout + sesi).
import { apiFetch } from '../api';
import type {
  ComposeDraft,
  MailAccount,
  MailAccountInput,
  MailAutoconfigSuggestion,
  MailFolder,
  MailListPage,
  MailMessage,
  MailSendResult,
} from './types';

export interface ListMessagesParams {
  folder: string;
  before?: number;
  limit?: number;
  q?: string;
  deep?: boolean;
  unread?: boolean;
}

export interface GetMessageParams {
  folder: string;
  seen?: boolean;
  images?: boolean;
}

// Susun payload multipart untuk mengirim email atau menyimpan draf beserta lampiran
function buildComposeForm(draft: ComposeDraft, files: File[]): FormData {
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

export const mailApi = {
  listAccounts(signal?: AbortSignal) {
    return apiFetch<{ accounts: MailAccount[] }>('/api/mail/accounts', { signal });
  },

  createAccount(input: MailAccountInput) {
    return apiFetch<{ account: MailAccount }>('/api/mail/accounts', {
      method: 'POST',
      body: JSON.stringify(input),
      timeoutMs: 45_000,
    });
  },

  updateAccount(id: number, input: MailAccountInput) {
    return apiFetch<{ account: MailAccount }>(`/api/mail/accounts/${id}`, {
      method: 'PUT',
      body: JSON.stringify(input),
      timeoutMs: 45_000,
    });
  },

  deleteAccount(id: number) {
    return apiFetch<{ ok: boolean }>(`/api/mail/accounts/${id}`, { method: 'DELETE' });
  },

  testAccount(input: MailAccountInput) {
    return apiFetch<{ ok: boolean }>('/api/mail/accounts/test', {
      method: 'POST',
      body: JSON.stringify(input),
      timeoutMs: 45_000,
    });
  },

  autoconfig(email: string, signal?: AbortSignal) {
    return apiFetch<{ suggestions: MailAutoconfigSuggestion[] }>('/api/mail/autoconfig', {
      method: 'POST',
      body: JSON.stringify({ email }),
      timeoutMs: 10_000,
      signal,
    });
  },

  listFolders(accountId: number, signal?: AbortSignal) {
    return apiFetch<{ folders: MailFolder[] }>(`/api/mail/accounts/${accountId}/folders`, { signal });
  },

  listMessages(accountId: number, params: ListMessagesParams, signal?: AbortSignal) {
    const qs = new URLSearchParams();
    qs.set('folder', params.folder);
    if (params.before && params.before > 0) qs.set('before', String(params.before));
    if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
    if (params.q) qs.set('q', params.q);
    if (params.deep) qs.set('deep', '1');
    if (params.unread) qs.set('unread', '1');
    return apiFetch<MailListPage>(`/api/mail/accounts/${accountId}/messages?${qs.toString()}`, { signal });
  },

  getMessage(accountId: number, uid: number, params: GetMessageParams, signal?: AbortSignal) {
    const qs = new URLSearchParams();
    qs.set('folder', params.folder);
    if (params.seen) qs.set('seen', '1');
    if (params.images) qs.set('images', '1');
    return apiFetch<MailMessage>(`/api/mail/accounts/${accountId}/messages/${uid}?${qs.toString()}`, { signal });
  },

  setFlags(accountId: number, folder: string, uids: number[], add: string[], remove: string[]) {
    return apiFetch<{ ok: boolean }>(`/api/mail/accounts/${accountId}/messages/flags`, {
      method: 'POST',
      body: JSON.stringify({ folder, uids, add, remove }),
    });
  },

  moveMessages(accountId: number, folder: string, uids: number[], target: string) {
    return apiFetch<{ ok: boolean }>(`/api/mail/accounts/${accountId}/messages/move`, {
      method: 'POST',
      body: JSON.stringify({ folder, uids, target }),
    });
  },

  deleteMessages(accountId: number, folder: string, uids: number[], permanent: boolean) {
    return apiFetch<{ ok: boolean }>(`/api/mail/accounts/${accountId}/messages/delete`, {
      method: 'POST',
      body: JSON.stringify({ folder, uids, permanent }),
    });
  },

  send(accountId: number, draft: ComposeDraft, files: File[]) {
    return apiFetch<MailSendResult>(`/api/mail/accounts/${accountId}/send`, {
      method: 'POST',
      body: buildComposeForm(draft, files),
      timeoutMs: 120_000,
    });
  },

  saveDraft(accountId: number, draft: ComposeDraft, files: File[]) {
    return apiFetch<{ ok: boolean; uid: number }>(`/api/mail/accounts/${accountId}/drafts`, {
      method: 'POST',
      body: buildComposeForm(draft, files),
      timeoutMs: 60_000,
    });
  },

  attachmentUrl(accountId: number, folder: string, uid: number, partId: string, inline = false): string {
    const qs = new URLSearchParams({ folder });
    if (inline) qs.set('inline', '1');
    return `/api/mail/accounts/${accountId}/messages/${uid}/attachments/${encodeURIComponent(partId)}?${qs.toString()}`;
  },

  eventsUrl(accountId: number): string {
    return `/api/mail/accounts/${accountId}/events`;
  },
};
