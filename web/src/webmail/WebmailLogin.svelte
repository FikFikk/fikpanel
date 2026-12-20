<script lang="ts">
  import type { WebmailState } from '../lib/webmail/state.svelte';

  interface Props {
    wm: WebmailState;
    ontoggletheme: () => void;
  }

  let { wm, ontoggletheme }: Props = $props();

  let email = $state('');
  let password = $state('');
  let showPassword = $state(false);
  let formError = $state('');

  const isEn = $derived(wm.lang === 'en');
  const activeBanner = $derived(formError || wm.sessionExpiredMsg || wm.authError);

  // Kirim kredensial login mailbox dan jaga agar error kosong tidak tampil ganda
  async function handleSubmit(ev: SubmitEvent) {
    ev.preventDefault();
    if (wm.authSubmitting) return;
    formError = '';

    const trimmedEmail = email.trim();
    if (!trimmedEmail || !password) {
      formError = isEn
        ? 'Please enter your email address and password.'
        : 'Masukkan alamat email dan kata sandi Anda.';
      return;
    }

    const ok = await wm.login(trimmedEmail, password);
    if (!ok) {
      password = '';
    }
  }
</script>

<div class="wm-login-layout">
  <!-- Kolom kiri hero bernuansa gelap hangat ala MoorCP -->
  <aside class="wm-login-hero" aria-label={isEn ? 'Webmail information' : 'Informasi webmail'}>
    <div class="wm-hero-brand">
      <span class="wm-brand-mark" aria-hidden="true">
        <i class="ri-mail-send-line"></i>
      </span>
      <span>FikPanel</span>
      <span class="wm-brand-badge">WEBMAIL</span>
    </div>

    <div class="wm-hero-content">
      <span class="wm-hero-eyebrow">
        <i class="ri-shield-keyhole-line" aria-hidden="true"></i>
        <span>{isEn ? 'Private Webmail Portal' : 'Portal Webmail Mandiri'}</span>
      </span>

      <h1 class="wm-hero-title">
        {isEn ? 'Your business email, organized in one place.' : 'Email bisnis Anda, rapi di satu tempat.'}
      </h1>

      <p class="wm-hero-subtitle">
        {isEn
          ? 'Read messages, reply fast, organize folders, and manage your signature directly in the browser with an isolated session.'
          : 'Baca pesan, kirim balasan cepat, kelola folder, dan atur tanda tangan langsung dari browser dengan sesi yang terisolasi.'}
      </p>

      <div class="wm-hero-features is-stack">
        <div class="wm-feature-item">
          <i class="ri-global-line wm-feature-icon" aria-hidden="true"></i>
          <div class="wm-feature-body">
            <span class="wm-feature-title">
              {isEn ? 'Open it anywhere' : 'Bisa dibuka di mana saja'}
            </span>
            <span class="wm-feature-desc">
              {isEn
                ? 'Responsive across desktop, tablet, and mobile browsers without installing an app.'
                : 'Nyaman dibuka di desktop, tablet, maupun ponsel langsung dari browser.'}
            </span>
          </div>
        </div>

        <div class="wm-feature-item">
          <i class="ri-refresh-line wm-feature-icon" aria-hidden="true"></i>
          <div class="wm-feature-body">
            <span class="wm-feature-title">
              {isEn ? 'Synced with your apps' : 'Sinkron dengan aplikasi Anda'}
            </span>
            <span class="wm-feature-desc">
              {isEn
                ? 'IMAP and SMTP stay in sync with Thunderbird, Apple Mail, and Outlook.'
                : 'IMAP dan SMTP tetap tersinkron otomatis dengan Thunderbird, Apple Mail, maupun Outlook.'}
            </span>
          </div>
        </div>

        <div class="wm-feature-item">
          <i class="ri-links-line wm-feature-icon" aria-hidden="true"></i>
          <div class="wm-feature-body">
            <span class="wm-feature-title">
              {isEn ? 'Connected to panel' : 'Terhubung ke panel'}
            </span>
            <span class="wm-feature-desc">
              {isEn
                ? 'Launch webmail in one click from FikPanel via secure single-use SSO.'
                : 'Buka webmail sekali klik langsung dari FikPanel melalui tautan SSO aman.'}
            </span>
          </div>
        </div>
      </div>
    </div>

    <div class="wm-hero-footer">
      <span>{isEn ? 'FikPanel · Secure connection · TLS' : 'FikPanel · Koneksi aman · TLS'}</span>
    </div>
  </aside>

  <!-- Kolom kanan formulir masuk ringkas (hanya email & kata sandi) -->
  <main class="wm-login-panel">
    <div class="wm-login-topbar">
      <button
        type="button"
        class="btn btn--ghost btn--icon btn--sm"
        onclick={ontoggletheme}
        aria-label={wm.theme === 'dark'
          ? (isEn ? 'Switch to light theme' : 'Ganti ke tema terang')
          : (isEn ? 'Switch to dark theme' : 'Ganti ke tema gelap')}
        title={wm.theme === 'dark'
          ? (isEn ? 'Light theme' : 'Tema terang')
          : (isEn ? 'Dark theme' : 'Tema gelap')}
      >
        <i class={wm.theme === 'dark' ? 'ri-sun-line' : 'ri-moon-line'} aria-hidden="true"></i>
      </button>
    </div>

    <div class="wm-login-center">
      <section class="wm-login-card" aria-labelledby="wm-login-heading">
        <header class="wm-login-head">
          <h2 id="wm-login-heading" class="wm-login-title">
            {isEn ? 'Sign in to webmail' : 'Masuk ke webmail'}
          </h2>
          <p class="wm-login-desc">
            {isEn
              ? 'Use your mailbox email address and password.'
              : 'Gunakan alamat email dan kata sandi mailbox Anda.'}
          </p>
        </header>

        {#if activeBanner}
          <div class="alert alert--danger" role="alert">
            <i class="ri-error-warning-line" aria-hidden="true"></i>
            <span>{activeBanner}</span>
          </div>
        {/if}

        <form class="wm-login-form" onsubmit={(e) => void handleSubmit(e)} novalidate>
          <div class="field">
            <label class="field__label" for="wm-email">
              {isEn ? 'Email address' : 'Alamat email'}
            </label>
            <input
              id="wm-email"
              class="input"
              type="email"
              name="email"
              autocomplete="username"
              placeholder="nama@domain.com"
              bind:value={email}
              oninput={() => {
                formError = '';
                wm.authError = '';
              }}
              disabled={wm.authSubmitting}
              required
            />
          </div>

          <div class="field">
            <label class="field__label" for="wm-password">
              {isEn ? 'Password' : 'Kata sandi'}
            </label>
            <div class="wm-password-wrap">
              <input
                id="wm-password"
                class="input wm-password-input"
                type={showPassword ? 'text' : 'password'}
                name="password"
                autocomplete="current-password"
                placeholder={isEn ? 'Enter your password' : 'Masukkan kata sandi'}
                bind:value={password}
                oninput={() => {
                  formError = '';
                  wm.authError = '';
                }}
                disabled={wm.authSubmitting}
                required
              />
              <button
                type="button"
                class="wm-password-toggle"
                onclick={() => (showPassword = !showPassword)}
                aria-label={showPassword
                  ? (isEn ? 'Hide password' : 'Sembunyikan kata sandi')
                  : (isEn ? 'Show password' : 'Tampilkan kata sandi')}
                title={showPassword
                  ? (isEn ? 'Hide password' : 'Sembunyikan kata sandi')
                  : (isEn ? 'Show password' : 'Tampilkan kata sandi')}
              >
                <i class={showPassword ? 'ri-eye-off-line' : 'ri-eye-line'} aria-hidden="true"></i>
              </button>
            </div>
          </div>

          <button class="btn btn--primary btn--lg wm-login-submit" type="submit" disabled={wm.authSubmitting}>
            {#if wm.authSubmitting}
              <span class="spinner" aria-hidden="true"></span>
              <span>{isEn ? 'Signing in…' : 'Memproses…'}</span>
            {:else}
              <span>{isEn ? 'Sign in' : 'Masuk'}</span>
            {/if}
          </button>
        </form>

        <footer class="wm-login-lang-footer" aria-label={isEn ? 'Language switcher' : 'Pemilih bahasa'}>
          <button
            type="button"
            class="wm-lang-link"
            class:is-active={wm.lang === 'id'}
            onclick={() => wm.setLang('id')}
          >
            Bahasa Indonesia
          </button>
          <span aria-hidden="true">·</span>
          <button
            type="button"
            class="wm-lang-link"
            class:is-active={wm.lang === 'en'}
            onclick={() => wm.setLang('en')}
          >
            English
          </button>
        </footer>
      </section>
    </div>
  </main>
</div>
