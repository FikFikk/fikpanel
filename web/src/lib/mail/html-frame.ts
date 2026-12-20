// Pembungkus HTML email tersanitasi menjadi dokumen iframe srcdoc ber-CSP ketat.
// Modul murni (tanpa dependensi DOM) agar dapat diuji langsung di Node; palet warna dibaca dari CSS tokens oleh MailFrame.

export interface MailFramePalette {
  bg: string;
  text: string;
  muted: string;
  border: string;
  link: string;
}

export interface BuildMailSrcdocOptions {
  origin?: string;
  proxyPath?: string;
}

const DEFAULT_IMG_PROXY_PATH = '/api/mail/img';

// Sanitasi nilai warna sebelum disisipkan ke blok <style> srcdoc
function safeCssVal(raw: string): string {
  return raw.replace(/[<>{};"'\\]/g, '').trim() || 'inherit';
}

// Validasi origin HTTP(S) secara ketat agar skema berbahaya tidak disisipkan ke CSP/base srcdoc
function safeOriginUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return '';
    return parsed.origin;
  } catch {
    return '';
  }
}

// Validasi path proxy gambar relative same-origin agar tidak dapat menyuntikkan direktif CSP berbahaya
function safeProxyPath(raw?: string): string {
  const trimmed = (raw ?? '').trim();
  if (!trimmed) return DEFAULT_IMG_PROXY_PATH;
  if (!/^\/[a-zA-Z0-9/_-]+$/.test(trimmed) || trimmed.startsWith('//')) {
    return DEFAULT_IMG_PROXY_PATH;
  }
  return trimmed;
}

// Bangun dokumen HTML utuh untuk atribut srcdoc pada <iframe sandbox>
export function buildMailSrcdoc(
  sanitizedHtml: string,
  palette: MailFramePalette,
  originOrOptions: string | BuildMailSrcdocOptions = '',
): string {
  const bg = safeCssVal(palette.bg);
  const text = safeCssVal(palette.text);
  const muted = safeCssVal(palette.muted);
  const border = safeCssVal(palette.border);
  const link = safeCssVal(palette.link);
  const rawOrigin = typeof originOrOptions === 'string' ? originOrOptions : (originOrOptions.origin ?? '');
  const rawProxyPath = typeof originOrOptions === 'string' ? undefined : originOrOptions.proxyPath;
  const safeOrigin = safeOriginUrl(rawOrigin);
  const proxyPath = safeProxyPath(rawProxyPath);

  // Meta CSP lapis kedua: izinkan gambar hanya dari endpoint proxy origin terkait & data URI
  const imgSrc = safeOrigin ? `${safeOrigin}${proxyPath} data:` : 'data:';
  const baseTag = safeOrigin ? `<base href="${safeOrigin}/" target="_blank">` : '<base target="_blank">';
  const csp = `default-src 'none'; img-src ${imgSrc}; style-src 'unsafe-inline'; font-src data:; script-src 'none'; form-action 'none'; object-src 'none'`;

  return [
    '<!doctype html>',
    '<html><head><meta charset="utf-8">',
    `<meta http-equiv="Content-Security-Policy" content="${csp}">`,
    baseTag,
    '<style>',
    `html,body{margin:0;padding:16px 20px;background:${bg};color:${text};font:14px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;word-wrap:break-word;overflow-wrap:anywhere;}`,
    `a{color:${link};}`,
    `img{max-width:100%;height:auto;}`,
    `table{max-width:100%;border-collapse:collapse;}`,
    `blockquote{margin:8px 0;padding:0 0 0 12px;border-left:3px solid ${border};color:${muted};}`,
    `pre,code{font-family:ui-monospace,Consolas,monospace;font-size:13px;white-space:pre-wrap;}`,
    `hr{border:0;border-top:1px solid ${border};margin:14px 0;}`,
    '</style></head><body>',
    sanitizedHtml,
    '</body></html>',
  ].join('');
}
