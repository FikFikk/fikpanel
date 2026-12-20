<script lang="ts">
  import { readToken } from '../lib/utils/browser';
  import { buildMailSrcdoc, type MailFramePalette } from '../lib/mail/html-frame';

  interface Props {
    html: string;
    lightPaper: boolean;
    theme: 'dark' | 'light';
    proxyPath?: string;
  }

  let { html, lightPaper, theme, proxyPath = '/webmail/api/img' }: Props = $props();

  function readPalette(useLight: boolean): MailFramePalette {
    if (useLight) {
      return {
        bg: readToken('--mail-paper-light-bg'),
        text: readToken('--mail-paper-light-text'),
        muted: readToken('--mail-paper-light-muted'),
        border: readToken('--mail-paper-light-border'),
        link: readToken('--mail-paper-light-link'),
      };
    }
    return {
      bg: readToken('--mail-paper-bg'),
      text: readToken('--mail-paper-text'),
      muted: readToken('--mail-paper-muted'),
      border: readToken('--mail-paper-border'),
      link: readToken('--mail-paper-link'),
    };
  }

  // Hitung ulang srcdoc murni dari prop tema portal standalone tanpa mengimpor store tampilan admin
  const doc = $derived.by(() => {
    void theme;
    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    return buildMailSrcdoc(html, readPalette(lightPaper), { origin, proxyPath });
  });
</script>

<!-- Iframe sandbox ber-origin opaque tanpa allow-scripts maupun allow-same-origin untuk mencegah XSS -->
<iframe
  class="mail-iframe"
  class:is-light-paper={lightPaper}
  title="Isi pesan email"
  sandbox="allow-popups allow-popups-to-escape-sandbox"
  referrerpolicy="no-referrer"
  srcdoc={doc}
></iframe>
