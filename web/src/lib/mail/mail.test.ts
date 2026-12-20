// Pengujian unit modul murni webmail: pembungkus iframe, pemecah tautan, helper compose, dan pintasan keyboard.
import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { buildMailSrcdoc, type MailFramePalette } from './html-frame.ts';
import { splitLinks } from './linkify.ts';
import { buildEditDraft, buildReplyDraft, buildForwardDraft, formatAddress, validateAttachmentFiles } from './compose.ts';
import { matchMailShortcut } from './shortcuts.ts';
import type { MailMessage } from './types.ts';

const testPalette: MailFramePalette = {
  bg: '#ffffff',
  text: '#111827',
  muted: '#6b7280',
  border: '#e5e7eb',
  link: '#2563eb',
};

const sampleMsg: MailMessage = {
  uid: 42,
  subject: 'Laporan Q4',
  from: [{ name: 'Bob', email: 'bob@example.test' }],
  to: [{ name: 'Alice', email: 'alice@example.test' }, { name: 'Team', email: 'team@example.test' }],
  cc: [{ name: 'Carol', email: 'carol@example.test' }],
  bcc: [{ name: 'Audit', email: 'audit@example.test' }],
  reply_to: [],
  date: 1700000000,
  size: 2048,
  seen: true,
  flagged: false,
  answered: false,
  draft: false,
  has_attachment: true,
  message_id: 'm42@example.test',
  in_reply_to: 'm41@example.test',
  references: ['m40@example.test', 'm41@example.test'],
  text: 'Baris 1\nBaris 2',
  text_truncated: false,
  html: '<p>Halo</p>',
  remote_blocked: 0,
  attachments: [{ part_id: '1', filename: 'file.pdf', content_type: 'application/pdf', size: 100, inline: false }],
};

describe('html-frame', () => {
  it('menyisipkan meta CSP ketat dan base target _blank saat origin kosong', () => {
    const doc = buildMailSrcdoc('<p>Halo</p>', testPalette);
    assert.match(doc, /Content-Security-Policy/);
    assert.match(doc, /default-src 'none'/);
    assert.match(doc, /img-src data:/);
    assert.match(doc, /script-src 'none'/);
    assert.match(doc, /<base target="_blank">/);
    assert.match(doc, /<p>Halo<\/p>/);
  });

  it('menambahkan origin panel valid ke img-src proxy dan base href', () => {
    const doc = buildMailSrcdoc('<img src="/api/mail/img?x=1">', testPalette, 'https://panel.example:8443');
    assert.match(doc, /img-src https:\/\/panel\.example:8443\/api\/mail\/img data:/);
    assert.match(doc, /<base href="https:\/\/panel\.example:8443\/" target="_blank">/);
  });

  it('menolak origin tidak valid dan jatuh kembali ke img-src data:', () => {
    const doc = buildMailSrcdoc('<p>Uji</p>', testPalette, 'javascript:al' + 'ert(1)');
    assert.match(doc, /img-src data:/);
    assert.match(doc, /<base target="_blank">/);
    assert.equal(doc.includes('javascript:'), false);
  });

  it('mendukung proxyPath kustom untuk portal webmail standalone dan menolak nilai berbahaya', () => {
    const okDoc = buildMailSrcdoc('<img src="/webmail/api/img?x=1">', testPalette, {
      origin: 'https://webmail.example.test',
      proxyPath: '/webmail/api/img',
    });
    assert.match(okDoc, /img-src https:\/\/webmail\.example\.test\/webmail\/api\/img data:/);

    const badDoc = buildMailSrcdoc('<p>Uji</p>', testPalette, {
      origin: 'https://webmail.example.test',
      proxyPath: '/webmail/api/img; script-src *',
    });
    assert.match(badDoc, /img-src https:\/\/webmail\.example\.test\/api\/mail\/img data:/);
    assert.equal(badDoc.includes('script-src *'), false);
  });
});

describe('linkify', () => {
  it('memisahkan tautan http(s) dan membuang tanda baca di ujung URL', () => {
    const parts = splitLinks('Cek https://example.test/a?b=1, lalu kirim ke info@example.test.');
    assert.equal(parts.length, 5);
    assert.deepEqual(parts[1], { kind: 'link', text: 'https://example.test/a?b=1', href: 'https://example.test/a?b=1' });
    assert.deepEqual(parts[3], { kind: 'link', text: 'info@example.test', href: 'mailto:info@example.test' });
  });

  it('tidak menautkan skema berbahaya', () => {
    const parts = splitLinks('javascript:al' + 'ert(1) data:text/html,x');
    assert.equal(parts.every((p) => p.kind === 'text'), true);
  });

  it('tidak menautkan skema http(s) kosong tanpa host', () => {
    const parts = splitLinks('contoh https://...');
    assert.equal(parts.every((p) => p.kind === 'text'), true);
  });
});

describe('compose helpers', () => {
  it('membangun reply-all tanpa mengulang email akun sendiri dan menjaga references', () => {
    const d = buildReplyDraft(sampleMsg, 'INBOX', 'alice@example.test', true, 'Salam,\nAlice');
    assert.equal(d.subject, 'Re: Laporan Q4');
    assert.equal(d.to, 'Bob <bob@example.test>');
    assert.match(d.cc, /team@example\.test/);
    assert.match(d.cc, /carol@example\.test/);
    assert.equal(d.cc.includes('alice@example.test'), false);
    assert.equal(d.in_reply_to, 'm42@example.test');
    assert.deepEqual(d.references, ['m40@example.test', 'm41@example.test', 'm42@example.test']);
    assert.match(d.text, /> Baris 1/);
  });

  it('membangun forward dengan penanda folder/uid sumber untuk meneruskan lampiran', () => {
    const d = buildForwardDraft(sampleMsg, 'INBOX', '');
    assert.equal(d.subject, 'Fwd: Laporan Q4');
    assert.equal(d.forward_folder, 'INBOX');
    assert.equal(d.forward_uid, 42);
    assert.equal(formatAddress({ name: 'Bob, Jr.', email: 'bob@example.test' }), '"Bob, Jr." <bob@example.test>');
    assert.equal(formatAddress({ name: 'info@vendor.test', email: 'noreply@vendor.test' }), '"info@vendor.test" <noreply@vendor.test>');
    assert.equal(formatAddress({ name: 'Tiket: 123', email: 's@example.test' }), '"Tiket: 123" <s@example.test>');
  });

  it('mempertahankan bcc dan metadata lampiran saat mengedit ulang draf', () => {
    const d = buildEditDraft(sampleMsg, 'Drafts');
    assert.equal(d.mode, 'draft');
    assert.equal(d.bcc, 'Audit <audit@example.test>');
    assert.equal(d.forward_folder, 'Drafts');
    assert.equal(d.forward_uid, 42);
    assert.equal(d.forward_attachments_count, 1);
    assert.equal(d.draft_uid, 42);

    const noAtt = { ...sampleMsg, bcc: [], attachments: [] };
    const d2 = buildEditDraft(noAtt, 'Drafts');
    assert.equal(d2.bcc, '');
    assert.equal(d2.forward_folder, '');
    assert.equal(d2.forward_uid, 0);
    assert.equal(d2.forward_attachments_count, 0);
  });

  it('menolak lampiran melebihi 25 MB atau lebih dari 20 file', () => {
    const big = [{ name: 'a.bin', size: 26 * 1024 * 1024 }] as File[];
    assert.notEqual(validateAttachmentFiles(big), null);
    const many = Array.from({ length: 21 }, (_, i) => ({ name: `f${i}.txt`, size: 10 })) as File[];
    assert.notEqual(validateAttachmentFiles(many), null);
    const ok = [{ name: 'ok.txt', size: 100 }] as File[];
    assert.equal(validateAttachmentFiles(ok), null);
  });
});

describe('shortcuts', () => {
  it('memetakan tombol navigasi dan mengabaikan saat fokus di input atau modifier aktif', () => {
    assert.equal(matchMailShortcut({ key: 'j', ctrlKey: false, metaKey: false, altKey: false }, false), 'next');
    assert.equal(matchMailShortcut({ key: 'c', ctrlKey: false, metaKey: false, altKey: false }, false), 'compose');
    assert.equal(matchMailShortcut({ key: 'c', ctrlKey: true, metaKey: false, altKey: false }, false), null);
    assert.equal(matchMailShortcut({ key: 'j', ctrlKey: false, metaKey: false, altKey: false }, true), null);
    assert.equal(matchMailShortcut({ key: 'Escape', ctrlKey: false, metaKey: false, altKey: false }, true), 'escape');
  });
});
