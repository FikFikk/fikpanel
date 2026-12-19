// Pemetaan pintasan keyboard bergaya webmail cepat (Gmail/Fastmail) tanpa bentrok dengan input teks.

export type MailShortcutAction =
  | 'next'
  | 'prev'
  | 'compose'
  | 'reply'
  | 'reply-all'
  | 'forward'
  | 'archive'
  | 'star'
  | 'delete'
  | 'toggle-unread'
  | 'search'
  | 'refresh'
  | 'escape';

export interface ShortcutKeyLike {
  key: string;
  ctrlKey: boolean;
  metaKey: boolean;
  altKey: boolean;
}

// Periksa apakah fokus saat ini berada di elemen input teks yang dapat disunting
export function isEditableTarget(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false;
  const tag = el.tagName;
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable;
}

// Cocokkan penekanan tombol dengan aksi pintasan webmail; abaikan saat mengetik atau modifier aktif
export function matchMailShortcut(ev: ShortcutKeyLike, typing: boolean): MailShortcutAction | null {
  if (ev.key === 'Escape') return 'escape';
  if (typing || ev.ctrlKey || ev.metaKey || ev.altKey) return null;

  switch (ev.key) {
    case 'j':
    case 'ArrowDown':
      return 'next';
    case 'k':
    case 'ArrowUp':
      return 'prev';
    case 'c':
      return 'compose';
    case 'r':
      return 'reply';
    case 'a':
      return 'reply-all';
    case 'f':
      return 'forward';
    case 'e':
      return 'archive';
    case 's':
      return 'star';
    case '#':
    case 'Delete':
      return 'delete';
    case 'u':
      return 'toggle-unread';
    case '/':
      return 'search';
    case 'g':
      return 'refresh';
    default:
      return null;
  }
}
