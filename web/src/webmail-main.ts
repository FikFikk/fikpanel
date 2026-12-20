import { mount } from 'svelte';
// Terapkan tema tersimpan sinkron sebelum komponen dipasang agar bebas kedip warna
import './styles/webmail-entry.css';
import WebmailApp from './webmail/WebmailApp.svelte';

function applyInitialWebmailTheme() {
  try {
    const saved = localStorage.getItem('fp:theme');
    document.documentElement.setAttribute('data-theme', saved === 'light' ? 'light' : 'dark');
  } catch {
    document.documentElement.setAttribute('data-theme', 'dark');
  }
}

applyInitialWebmailTheme();

const target = document.getElementById('webmail-app');
if (!target) {
  throw new Error('Elemen #webmail-app tidak ditemukan di webmail/index.html');
}

const app = mount(WebmailApp, { target });

export default app;
