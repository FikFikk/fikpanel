// Helper penyusun draf: tulis baru, balas, balas semua, teruskan, dan validasi lampiran keluar.
import type { ComposeDraft, MailAddress, MailMessage } from './types';

export const MAX_OUTGOING_BYTES = 25 * 1024 * 1024;
export const MAX_OUTGOING_FILES = 20;

// Format satu alamat ke standar RFC 5322 yang mudah dibaca dan diurai ulang oleh backend
export function formatAddress(addr: MailAddress): string {
  const email = (addr.email || '').trim();
  const name = (addr.name || '').trim();
  if (!name) return email;
  if (/[",;<>():@[\]\\.]/.test(name)) {
    return `"${name.replace(/["\\]/g, '')}" <${email}>`;
  }
  return `${name} <${email}>`;
}

// Gabungkan daftar alamat menjadi string dipisahkan koma
export function formatAddressList(list: MailAddress[]): string {
  return list.map(formatAddress).filter(Boolean).join(', ');
}

function appendSignature(body: string, signature: string): string {
  const sig = signature.trim();
  if (!sig) return body;
  return `${body}\n\n-- \n${sig}`;
}

function quoteBody(text: string): string {
  return text
    .replace(/\r\n/g, '\n')
    .split('\n')
    .map((line) => (line ? `> ${line}` : '>'))
    .join('\n');
}

function formatIsoDate(unix: number): string {
  if (!unix) return '';
  return new Date(unix * 1000).toLocaleString('id-ID');
}

// Susun draf kosong baru dengan tanda tangan bila tersedia
export function buildEmptyDraft(signature: string): ComposeDraft {
  return {
    mode: 'new',
    to: '',
    cc: '',
    bcc: '',
    subject: '',
    text: signature.trim() ? `\n\n-- \n${signature.trim()}` : '',
    in_reply_to: '',
    references: [],
    reply_folder: '',
    reply_uid: 0,
    forward_folder: '',
    forward_uid: 0,
    forward_attachments_count: 0,
    draft_uid: 0,
  };
}

// Susun draf balasan (single atau reply-all) dengan header threading RFC 5322
export function buildReplyDraft(
  msg: MailMessage,
  folder: string,
  selfEmail: string,
  replyAll: boolean,
  signature: string,
): ComposeDraft {
  const selfLower = selfEmail.trim().toLowerCase();
  const targets = msg.reply_to.length > 0 ? msg.reply_to : msg.from;
  const toList = targets.filter((a) => a.email.toLowerCase() !== selfLower);
  const finalTo = toList.length > 0 ? toList : targets;

  const seen = new Set(finalTo.map((a) => a.email.toLowerCase()));
  seen.add(selfLower);

  const ccList: MailAddress[] = [];
  if (replyAll) {
    for (const addr of [...msg.to, ...msg.cc]) {
      const k = addr.email.toLowerCase();
      if (k && !seen.has(k)) {
        seen.add(k);
        ccList.push(addr);
      }
    }
  }

  const subject = /^re:/i.test(msg.subject.trim()) ? msg.subject.trim() : `Re: ${msg.subject || '(Tanpa subjek)'}`;
  const refs = [...msg.references];
  if (msg.message_id && !refs.includes(msg.message_id)) {
    refs.push(msg.message_id);
  }
  const sender = formatAddressList(msg.from) || 'Pengirim';
  const quoted = `\n\nPada ${formatIsoDate(msg.date)}, ${sender} menulis:\n${quoteBody(msg.text || '')}`;

  return {
    mode: replyAll ? 'reply-all' : 'reply',
    to: formatAddressList(finalTo),
    cc: formatAddressList(ccList),
    bcc: '',
    subject,
    text: appendSignature('', signature) + quoted,
    in_reply_to: msg.message_id || '',
    references: refs.slice(-20),
    reply_folder: folder,
    reply_uid: msg.uid,
    forward_folder: '',
    forward_uid: 0,
    forward_attachments_count: 0,
    draft_uid: 0,
  };
}

// Susun draf teruskan; lampiran asli ikut diteruskan di sisi server lewat forward_folder + forward_uid
export function buildForwardDraft(msg: MailMessage, folder: string, signature: string): ComposeDraft {
  const subject = /^(fwd|fw):/i.test(msg.subject.trim()) ? msg.subject.trim() : `Fwd: ${msg.subject || '(Tanpa subjek)'}`;
  const header = [
    '---------- Pesan diteruskan ----------',
    `Dari: ${formatAddressList(msg.from)}`,
    `Tanggal: ${formatIsoDate(msg.date)}`,
    `Subjek: ${msg.subject || '(Tanpa subjek)'}`,
    `Kepada: ${formatAddressList(msg.to)}`,
  ].join('\n');
  const nonInlineCount = msg.attachments.filter((a) => !a.inline).length;

  return {
    mode: 'forward',
    to: '',
    cc: '',
    bcc: '',
    subject,
    text: `${appendSignature('', signature)}\n\n${header}\n\n${msg.text || ''}`,
    in_reply_to: '',
    references: [],
    reply_folder: '',
    reply_uid: 0,
    forward_folder: folder,
    forward_uid: msg.uid,
    forward_attachments_count: nonInlineCount,
    draft_uid: 0,
  };
}

// Muat draf tersimpan dari server IMAP ke formulir compose sambil menjaga Bcc & lampiran lama
export function buildEditDraft(msg: MailMessage, folder: string): ComposeDraft {
  const nonInlineCount = msg.attachments.filter((a) => !a.inline).length;
  return {
    mode: 'draft',
    to: formatAddressList(msg.to),
    cc: formatAddressList(msg.cc),
    bcc: formatAddressList(msg.bcc ?? []),
    subject: msg.subject || '',
    text: msg.text || '',
    in_reply_to: msg.in_reply_to || '',
    references: [...msg.references],
    reply_folder: '',
    reply_uid: 0,
    forward_folder: nonInlineCount > 0 ? folder : '',
    forward_uid: nonInlineCount > 0 ? msg.uid : 0,
    forward_attachments_count: nonInlineCount,
    draft_uid: msg.uid,
  };
}

// Validasi jumlah & total ukuran file lampiran sebelum dikirim
export function validateAttachmentFiles(files: Pick<File, 'name' | 'size'>[]): string | null {
  if (files.length > MAX_OUTGOING_FILES) {
    return `Maksimal ${MAX_OUTGOING_FILES} lampiran per email`;
  }
  const total = files.reduce((sum, f) => sum + f.size, 0);
  if (total > MAX_OUTGOING_BYTES) {
    return 'Total ukuran lampiran melebihi batas 25 MB';
  }
  return null;
}
