<script lang="ts">
  import { onDestroy, onMount } from 'svelte';
  import '../styles/pages/mail/shell.css';
  import { MailState } from '../lib/mail/state.svelte';
  import {
    buildEditDraft,
    buildEmptyDraft,
    buildForwardDraft,
    buildReplyDraft,
  } from '../lib/mail/compose';
  import { isEditableTarget, matchMailShortcut } from '../lib/mail/shortcuts';
  import type { ComposeDraft, MailAccount, MailMessage } from '../lib/mail/types';
  import MailSidebar from './mail/MailSidebar.svelte';
  import MessageList from './mail/MessageList.svelte';
  import MessageReader from './mail/MessageReader.svelte';
  import ComposeModal from './mail/ComposeModal.svelte';
  import AccountModal from './mail/AccountModal.svelte';

  const mail = new MailState();

  let drawerOpen = $state(false);
  let composeOpen = $state(false);
  let composeInitial = $state<ComposeDraft | null>(null);
  let accountModalOpen = $state(false);
  let editingAccount = $state<MailAccount | null>(null);
  let searchInput = $state<HTMLInputElement | null>(null);

  onMount(() => {
    void mail.init();
  });

  onDestroy(() => {
    mail.destroy();
  });

  function openComposeNew() {
    if (!mail.activeAccount) return;
    composeInitial = buildEmptyDraft(mail.activeAccount.signature);
    composeOpen = true;
  }

  function openReply(msg: MailMessage, all: boolean) {
    if (!mail.activeAccount) return;
    composeInitial = buildReplyDraft(msg, mail.activeFolder, mail.activeAccount.email, all, mail.activeAccount.signature);
    composeOpen = true;
  }

  function openForward(msg: MailMessage) {
    if (!mail.activeAccount) return;
    composeInitial = buildForwardDraft(msg, mail.activeFolder, mail.activeAccount.signature);
    composeOpen = true;
  }

  function openEditDraft(msg: MailMessage) {
    composeInitial = buildEditDraft(msg, mail.activeFolder);
    composeOpen = true;
  }

  function openAddAccount() {
    editingAccount = null;
    accountModalOpen = true;
  }

  function openEditAccount() {
    editingAccount = mail.activeAccount;
    accountModalOpen = true;
  }

  // Pintasan keyboard global untuk produktivitas tinggi tanpa mengganggu modal/input
  function handleKeydown(ev: KeyboardEvent) {
    if (ev.defaultPrevented || composeOpen || accountModalOpen || !mail.activeAccount) return;
    if (typeof document !== 'undefined' && document.querySelector('[aria-modal="true"]')) return;
    const action = matchMailShortcut(ev, isEditableTarget(ev.target));
    if (!action) return;

    if (action === 'escape') {
      if (drawerOpen) drawerOpen = false;
      else if (mail.selectedUids.length > 0) mail.clearSelection();
      else if (mail.activeUid !== null) mail.closeMessage();
      return;
    }

    ev.preventDefault();
    const msg = mail.activeMessage;
    switch (action) {
      case 'next':
        mail.openRelative(1);
        break;
      case 'prev':
        mail.openRelative(-1);
        break;
      case 'compose':
        openComposeNew();
        break;
      case 'reply':
        if (msg) openReply(msg, false);
        break;
      case 'reply-all':
        if (msg) openReply(msg, true);
        break;
      case 'forward':
        if (msg) openForward(msg);
        break;
      case 'archive':
        if (msg && mail.archiveFolderName && mail.activeFolder !== mail.archiveFolderName) {
          void mail.moveUids([msg.uid], mail.archiveFolderName);
        }
        break;
      case 'star':
        if (msg) void mail.toggleFlagged(msg.uid);
        break;
      case 'delete':
        if (msg && mail.trashFolderName && mail.activeFolder !== mail.trashFolderName) {
          void mail.deleteUids([msg.uid], false);
        }
        break;
      case 'toggle-unread':
        if (msg) void mail.setSeen([msg.uid], !msg.seen);
        break;
      case 'search':
        searchInput?.focus();
        break;
      case 'refresh':
        void mail.refresh();
        break;
    }
  }
</script>

<svelte:window onkeydown={handleKeydown} />

<div class="pg-mail" class:is-drawer-open={drawerOpen} class:has-open-message={mail.activeUid !== null}>
  {#if mail.booting}
    <div class="mail-onboarding">
      <span class="spinner" role="status" aria-label="Memuat Webmail"></span>
    </div>
  {:else if mail.accounts.length === 0}
    <div class="mail-onboarding">
      <div class="empty-state">
        <i class="ri-mail-send-line state__icon" aria-hidden="true"></i>
        <p class="empty-state__title">Belum Ada Akun Webmail</p>
        <p class="state__desc">
          Hubungkan mailbox Dovecot/Postfix lokal di server ini atau akun IMAP/SMTP eksternal Anda.
        </p>
        <div class="state__actions">
          <button class="btn btn--primary" type="button" onclick={openAddAccount}>
            <i class="ri-add-line" aria-hidden="true"></i>
            <span>Hubungkan Akun Email</span>
          </button>
        </div>
      </div>
    </div>
  {:else}
    <div class="mail-mobile-bar">
      {#if mail.activeUid !== null}
        <button
          class="btn btn--ghost btn--icon btn--sm"
          type="button"
          onclick={() => mail.closeMessage()}
          aria-label="Kembali ke daftar pesan"
          title="Kembali ke daftar pesan"
        >
          <i class="ri-arrow-left-line" aria-hidden="true"></i>
        </button>
      {:else}
        <button
          class="btn btn--ghost btn--icon btn--sm"
          type="button"
          onclick={() => (drawerOpen = !drawerOpen)}
          aria-label="Buka daftar folder"
          title="Buka daftar folder"
        >
          <i class="ri-menu-line" aria-hidden="true"></i>
        </button>
      {/if}
      <span class="mail-mobile-bar__title">{mail.activeFolder}</span>
      <button class="btn btn--primary btn--xs" type="button" onclick={openComposeNew}>Tulis</button>
    </div>

    <div class="mail-workspace">
      <div
        class="mail-drawer-scrim"
        role="presentation"
        onclick={() => (drawerOpen = false)}
      ></div>

      <div class="mail-col mail-col--sidebar">
        <MailSidebar
          {mail}
          oncompose={openComposeNew}
          onaddaccount={openAddAccount}
          oneditaccount={openEditAccount}
          onfolderpicked={() => (drawerOpen = false)}
        />
      </div>

      <div class="mail-col mail-col--list">
        <MessageList {mail} bind:searchInput />
      </div>

      <div class="mail-col mail-col--reader">
        <MessageReader
          {mail}
          onreply={openReply}
          onforward={openForward}
          oneditdraft={openEditDraft}
        />
      </div>
    </div>
  {/if}

  {#if mail.activeAccount}
    <ComposeModal
      open={composeOpen}
      accountId={mail.activeAccount.id}
      fromEmail={mail.activeAccount.email}
      draftsFolder={mail.draftsFolderName}
      initial={composeInitial}
      onclose={() => (composeOpen = false)}
      onsent={() => void mail.refresh()}
    />
  {/if}

  <AccountModal
    open={accountModalOpen}
    editing={editingAccount}
    onclose={() => (accountModalOpen = false)}
    onsaved={(id) => void mail.reloadAccounts(id)}
  />
</div>
