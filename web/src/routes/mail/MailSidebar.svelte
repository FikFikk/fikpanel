<script lang="ts">
  import '../../styles/pages/mail/sidebar.css';
  import type { MailFolder, MailFolderRole } from '../../lib/mail/types';
  import type { MailState } from '../../lib/mail/state.svelte';

  interface Props {
    mail: MailState;
    oncompose: () => void;
    onaddaccount: () => void;
    oneditaccount: () => void;
    onfolderpicked?: () => void;
  }

  let { mail, oncompose, onaddaccount, oneditaccount, onfolderpicked }: Props = $props();

  const ROLE_ICON: Record<MailFolderRole, string> = {
    inbox: 'ri-inbox-2-line',
    drafts: 'ri-draft-line',
    sent: 'ri-send-plane-2-line',
    archive: 'ri-archive-line',
    junk: 'ri-spam-2-line',
    trash: 'ri-delete-bin-6-line',
    '': 'ri-folder-3-line',
  };

  // Beri indentasi visual untuk subfolder berdasarkan pemisah hierarki IMAP
  function displayFolderName(f: MailFolder): string {
    if (!f.delim) return f.name;
    const parts = f.name.split(f.delim);
    return parts.length > 1 ? `${'  '.repeat(parts.length - 1)}${parts[parts.length - 1]}` : f.name;
  }

  function handleAccountChange(ev: Event) {
    const id = Number((ev.currentTarget as HTMLSelectElement).value);
    if (id > 0) void mail.selectAccount(id);
  }

  function handlePickFolder(name: string) {
    void mail.selectFolder(name);
    onfolderpicked?.();
  }
</script>

<aside class="pg-mail-sidebar" aria-label="Navigasi folder webmail">
  <div class="account-box">
    <select
      class="select account-select"
      aria-label="Pilih akun email"
      value={mail.activeAccountId ?? ''}
      onchange={handleAccountChange}
    >
      {#each mail.accounts as acc (acc.id)}
        <option value={acc.id}>{acc.label ? `${acc.label} (${acc.email})` : acc.email}</option>
      {/each}
    </select>
    <button
      class="btn btn--ghost btn--icon btn--sm"
      type="button"
      onclick={oneditaccount}
      aria-label="Pengaturan akun"
    >
      <i class="ri-settings-3-line" aria-hidden="true"></i>
    </button>
    <button
      class="btn btn--ghost btn--icon btn--sm"
      type="button"
      onclick={onaddaccount}
      aria-label="Tambah akun email"
    >
      <i class="ri-add-line" aria-hidden="true"></i>
    </button>
  </div>

  <button class="btn btn--primary btn--block" type="button" onclick={oncompose}>
    <i class="ri-quill-pen-line" aria-hidden="true"></i>
    <span>Tulis Email</span>
  </button>

  <ul class="folder-list">
    {#if mail.loadingFolders && mail.folders.length === 0}
      <li class="skeleton folder-sk"></li>
      <li class="skeleton folder-sk"></li>
    {:else}
      {#each mail.folders as f (f.name)}
        <li>
          <button
            type="button"
            class="folder-item"
            class:is-active={f.name === mail.activeFolder}
            disabled={f.no_select}
            onclick={() => handlePickFolder(f.name)}
            title={f.name}
          >
            <i class={ROLE_ICON[f.role] ?? 'ri-folder-3-line'} aria-hidden="true"></i>
            <span class="folder-name">{displayFolderName(f)}</span>
            {#if f.unseen > 0}
              <span class="badge badge--info badge--pill tabular">{f.unseen}</span>
            {/if}
          </button>
        </li>
      {/each}
    {/if}
  </ul>

  <div class="sidebar-foot">
    <span class="live-indicator">
      {#if mail.liveStatus === 'live'}
        <span class="dot dot--success dot--pulse" aria-hidden="true"></span>
        <span>Realtime aktif</span>
      {:else if mail.liveStatus === 'reconnecting'}
        <span class="dot dot--warning" aria-hidden="true"></span>
        <span>Menyambung…</span>
      {:else}
        <span class="dot dot--danger" aria-hidden="true"></span>
        <span>Offline</span>
      {/if}
    </span>
    <button
      class="btn btn--ghost btn--icon btn--xs"
      type="button"
      onclick={() => void mail.refresh()}
      disabled={mail.loadingList}
      aria-label="Segarkan folder dan pesan"
    >
      <i class="ri-refresh-line" class:spin={mail.loadingList} aria-hidden="true"></i>
    </button>
  </div>
</aside>
