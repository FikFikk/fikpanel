// Pemecah teks polos email menjadi segmen teks dan tautan aman tanpa perlu {@html}.

export type TextSegment =
  | { kind: 'text'; text: string }
  | { kind: 'link'; text: string; href: string };

const TOKEN_RE = /(https?:\/\/[^\s<>()"']+|[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,})/g;
const TRAILING_PUNCT_RE = /[.,;:!?)]+$/;

// Gabungkan segmen teks berurutan agar tidak terpecah saat ada tanda baca di ujung URL
function pushText(out: TextSegment[], text: string) {
  if (!text) return;
  const prev = out[out.length - 1];
  if (prev && prev.kind === 'text') {
    prev.text += text;
    return;
  }
  out.push({ kind: 'text', text });
}

// Pecah teks polos menjadi array segmen aman untuk dirender lewat {#each} di Svelte
export function splitLinks(text: string): TextSegment[] {
  if (!text) return [];
  const out: TextSegment[] = [];
  let cursor = 0;

  for (const m of text.matchAll(TOKEN_RE)) {
    const idx = m.index ?? 0;
    if (idx > cursor) {
      pushText(out, text.slice(cursor, idx));
    }
    const raw = m[0];
    const clean = raw.replace(TRAILING_PUNCT_RE, '');
    const trailing = raw.slice(clean.length);

    if (clean.startsWith('http://') || clean.startsWith('https://')) {
      out.push({ kind: 'link', text: clean, href: clean });
    } else if (clean.includes('@')) {
      out.push({ kind: 'link', text: clean, href: `mailto:${clean}` });
    } else {
      pushText(out, clean);
    }
    if (trailing) {
      pushText(out, trailing);
    }
    cursor = idx + raw.length;
  }

  if (cursor < text.length) {
    pushText(out, text.slice(cursor));
  }
  return out;
}
