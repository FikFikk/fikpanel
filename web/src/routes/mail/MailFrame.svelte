<script lang="ts">
  import { appearanceState } from '../../lib/stores/theme.svelte';
  import { readToken } from '../../lib/utils/browser';
  import { buildMailSrcdoc, type MailFramePalette } from '../../lib/mail/html-frame';

  interface Props {
    html: string;
    lightPaper: boolean;
    proxyPath?: string;
  }

  let { html, lightPaper, proxyPath = '/api/mail/img' }: Props = $props();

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

  // Hitung ulang dokumen srcdoc bila isi HTML, mode kertas, path proxy, atau tema/surface panel berubah
  const doc = $derived.by(() => {
    void appearanceState.theme_mode;
    void appearanceState.surface_style;
    const origin = typeof window !== 'undefined' ? window.location.origin : '';
    return buildMailSrcdoc(html, readPalette(lightPaper), { origin, proxyPath });
  });
</script>

<!-- Iframe sandbox ber-origin opaque: tanpa allow-scripts & allow-same-origin agar XSS mustahil menembus panel -->
<iframe
  class="mail-iframe"
  class:is-light-paper={lightPaper}
  title="Isi pesan email"
  sandbox="allow-popups allow-popups-to-escape-sandbox"
  referrerpolicy="no-referrer"
  srcdoc={doc}
></iframe>
