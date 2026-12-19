// Definisi tipe data Webmail — sinkron 1:1 dengan struct JSON di internal/mail & internal/store.

export type MailSecurity = 'tls' | 'starttls' | 'none';
export type RemoteImagePolicy = 'ask' | 'always' | 'never';
export type MailFolderRole = 'inbox' | 'sent' | 'drafts' | 'trash' | 'junk' | 'archive' | '';

export interface MailEndpoint {
  host: string;
  port: number;
  security: MailSecurity;
}

export interface MailAccount {
  id: number;
  label: string;
  email: string;
  display_name: string;
  imap_host: string;
  imap_port: number;
  imap_security: MailSecurity;
  smtp_host: string;
  smtp_port: number;
  smtp_security: MailSecurity;
  username: string;
  signature: string;
  remote_images: RemoteImagePolicy;
  save_sent: boolean;
  created_at: number;
  updated_at: number;
}

export interface MailAccountInput {
  id?: number;
  label: string;
  email: string;
  display_name: string;
  imap_host: string;
  imap_port: number;
  imap_security: MailSecurity;
  smtp_host: string;
  smtp_port: number;
  smtp_security: MailSecurity;
  username: string;
  password: string;
  signature: string;
  remote_images: RemoteImagePolicy;
  save_sent: boolean;
}

export interface MailAutoconfigSuggestion {
  source: 'local' | 'dns-srv' | 'guess';
  imap: MailEndpoint;
  smtp: MailEndpoint;
}

export interface MailFolder {
  name: string;
  delim: string;
  role: MailFolderRole;
  total: number;
  unseen: number;
  no_select: boolean;
}

export interface MailAddress {
  name: string;
  email: string;
}

export interface MailEnvelope {
  uid: number;
  subject: string;
  from: MailAddress[];
  to: MailAddress[];
  date: number;
  size: number;
  seen: boolean;
  flagged: boolean;
  answered: boolean;
  draft: boolean;
  has_attachment: boolean;
}

export interface MailAttachment {
  part_id: string;
  filename: string;
  content_type: string;
  size: number;
  inline: boolean;
}

export interface MailMessage extends MailEnvelope {
  cc: MailAddress[];
  bcc: MailAddress[];
  reply_to: MailAddress[];
  message_id: string;
  in_reply_to: string;
  references: string[];
  text: string;
  text_truncated: boolean;
  html: string;
  remote_blocked: number;
  attachments: MailAttachment[];
}

export interface MailListPage {
  items: MailEnvelope[];
  total: number;
  next_cursor: number;
  uid_validity: number;
}

export interface ComposeDraft {
  mode: 'new' | 'reply' | 'reply-all' | 'forward' | 'draft';
  to: string;
  cc: string;
  bcc: string;
  subject: string;
  text: string;
  in_reply_to: string;
  references: string[];
  reply_folder: string;
  reply_uid: number;
  forward_folder: string;
  forward_uid: number;
  forward_attachments_count: number;
  draft_uid: number;
}

export interface MailSendResult {
  ok: boolean;
  message_id: string;
  warnings: string[];
}

export type MailLiveStatus = 'idle' | 'live' | 'reconnecting' | 'error';
