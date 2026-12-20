// Definisi tipe data Mail Server admin — sinkron 1:1 dengan struct JSON di internal/mailserver, internal/store, & internal/server.

export type MailServerTab = 'domains' | 'mailboxes' | 'dmarc' | 'queue';
export type SPFPolicy = '~all' | '-all' | '?all' | string;
export type DMARCPolicy = 'none' | 'quarantine' | 'reject' | string;
export type DMARCAlignment = 'r' | 's' | string;
export type ExternalImagesPolicy = 'ask' | 'always' | 'never' | 'allow' | 'block' | string;
export type HealthCheckStatus = 'pass' | 'warn' | 'fail' | 'skip' | 'info' | string;
export type QueueAction = 'flush' | 'delete' | 'delete_all';

/** Status layanan komponen stack email (Postfix, Dovecot, Rspamd, dll.). */
export interface StackServiceStatus {
  name: string;
  installed: boolean;
  active: boolean;
  version?: string;
}

/** Ringkasan status keseluruhan stack Mail Server dan konfigurasi relay ter-masking. */
export interface StackStatus {
  installed: boolean;
  ready: boolean;
  services: StackServiceStatus[];
  server_ip: string;
  hostname: string;
  port25_open?: boolean;
  relay_configured: boolean;
  relay_host?: string;
  relay_port?: number;
  relay_username?: string;
  relay_has_password: boolean;
  relay_use_tls?: boolean;
  available_site_domains: string[];
}

/** Konfigurasi smarthost SMTP relay keluar (password plaintext tidak pernah dikirim balik). */
export interface MailRelayConfig {
  host: string;
  port: number;
  username: string;
  has_password: boolean;
  clear_password?: boolean;
  use_tls: boolean;
}

/** Payload pembaruan SMTP relay pada PUT /api/mailserver/relay. */
export interface UpdateRelayInput {
  host: string;
  port: number;
  username?: string;
  password?: string;
  clear_password?: boolean;
  use_tls?: boolean;
}

export interface UpdateRelayResponse {
  ok: boolean;
  relay: MailRelayConfig;
}

export interface InstallStartResponse {
  ok: boolean;
  task_id: string;
}

export interface InstallTaskSnapshot {
  id: string;
  status: 'running' | 'success' | 'failed' | string;
  logs: string[];
  total_logs: number;
  next_offset: number;
  started_at: number;
  finished_at?: number;
  error?: string;
}

export interface InstallTaskResponse {
  task: InstallTaskSnapshot | null;
}

export interface InstallDoneEvent {
  status: 'success' | 'failed' | string;
  error?: string;
}

/** Metadata domain email terkelola beserta jumlah mailbox, alias, dan tautan webmail_url. */
export interface MailDomain {
  id: number;
  domain: string;
  mail_hostname: string;
  webmail_hostname: string;
  webmail_enabled: boolean;
  active: boolean;
  dkim_selector: string;
  dkim_public_txt: string;
  dkim_key_path: string;
  spf_policy: SPFPolicy;
  spf_includes: string;
  dmarc_policy: DMARCPolicy;
  dmarc_pct: number;
  dmarc_adkim: DMARCAlignment;
  dmarc_aspf: DMARCAlignment;
  dmarc_rua: string;
  dmarc_ruf: string;
  catch_all_target: string;
  tls_enabled: boolean;
  mailbox_count: number;
  alias_count: number;
  created_at: number;
  updated_at: number;
  webmail_url: string;
}

export interface ListDomainsResponse {
  domains: MailDomain[];
}

export interface CreateMailDomainInput {
  domain: string;
  mail_hostname?: string;
  webmail_hostname?: string;
  webmail_enabled?: boolean;
}

/** Spesifikasi record DNS yang direkomendasikan atau wajib dipasang. */
export interface DNSRecordSpec {
  type: string;
  name: string;
  fqdn: string;
  value: string;
  priority?: number;
  proxied: boolean;
  purpose: string;
  required: boolean;
  chunks?: string[];
}

/** Hasil satu pemeriksaan kesehatan DNS atau konektivitas mail server. */
export interface HealthCheckItem {
  key: string;
  label: string;
  status: HealthCheckStatus;
  detail: string;
  observed?: string;
  expected?: string;
  points: number;
  max_points: number;
}

/** Laporan skor deliverability dan audit DNS lengkap satu domain. */
export interface HealthReport {
  domain: string;
  server_ip: string;
  score: number;
  grade: string;
  spf_lookups: number;
  checks: HealthCheckItem[];
  suggestions: string[];
  checked_at: number;
}

export interface CreateMailDomainResponse {
  ok: boolean;
  domain: MailDomain;
  records: DNSRecordSpec[];
  warnings: string[];
  cf_sync?: CloudflareSyncResult;
}

export interface DomainDNSResponse {
  records: DNSRecordSpec[];
  health: HealthReport;
}

/** Payload pembaruan kebijakan SPF, DMARC, catch-all, dan status portal webmail. */
export interface DMARCPolicyInput {
  spf_policy?: SPFPolicy;
  spf_includes?: string[];
  dmarc_policy?: DMARCPolicy;
  dmarc_pct?: number;
  dmarc_adkim?: DMARCAlignment;
  dmarc_aspf?: DMARCAlignment;
  dmarc_rua?: string;
  dmarc_ruf?: string;
  catch_all_target?: string;
  webmail_enabled?: boolean;
}

export interface UpdatePolicyResponse {
  ok: boolean;
  domain: MailDomain;
  records: DNSRecordSpec[];
}

export interface RotateDKIMResponse {
  ok: boolean;
  domain: MailDomain;
  record: DNSRecordSpec;
}

export interface CloudflareSyncItem {
  type: string;
  name: string;
  content: string;
  action: 'created' | 'updated' | 'unchanged' | string;
  proxied: boolean;
}

export interface CloudflareSyncResult {
  zone_id: string;
  zone_name: string;
  tunnel_target?: string;
  created: number;
  updated: number;
  items: CloudflareSyncItem[];
  warnings?: string[];
}

export interface SyncCloudflareResponse {
  ok: boolean;
  result: CloudflareSyncResult;
}

export interface IssueTLSResponse {
  ok: boolean;
  expires_at: number;
}

export interface SyncWebmailVhostResponse {
  ok: boolean;
  webmail_url: string;
}

/** Data mailbox virtual beserta pemakaian ruang disk Maildir dalam byte. */
export interface MailMailbox {
  id: number;
  domain_id: number;
  local_part: string;
  email: string;
  display_name: string;
  quota_mb: number;
  signature_html: string;
  external_images_policy: ExternalImagesPolicy;
  active: boolean;
  created_at: number;
  updated_at: number;
  used_bytes: number;
}

/** Pemetaan alias atau forwarder email pada sebuah domain. */
export interface MailAlias {
  id: number;
  domain_id: number;
  source_email: string;
  destination_email: string;
  active: boolean;
  created_at: number;
}

export interface ListMailboxesResponse {
  mailboxes: MailMailbox[];
  aliases: MailAlias[];
}

export interface CreateMailboxInput {
  local_part: string;
  password: string;
  display_name?: string;
  quota_mb: number;
}

export interface UpdateMailboxInput {
  display_name?: string;
  quota_mb?: number;
  active?: boolean;
  password?: string;
}

export interface MailboxMutationResponse {
  ok: boolean;
  mailbox: MailMailbox;
}

export interface MailboxSSOResponse {
  ok: boolean;
  sso_url: string;
  fallback_url: string;
  expires_in: number;
}

export interface CreateAliasInput {
  source_local?: string;
  source_email?: string;
  destination_email: string;
}

export interface CreateAliasResponse {
  ok: boolean;
  alias: MailAlias;
}

/** Baris rincian sumber pengirim di dalam records_json laporan DMARC. */
export interface DMARCSourceRecord {
  source_ip: string;
  count: number;
  disposition: string;
  dkim_result: string;
  spf_result: string;
  header_from: string;
  dkim_domain: string;
  spf_domain: string;
  aligned: boolean;
}

/** Satu laporan agregat DMARC (RUA) yang telah tersimpan di SQLite. */
export interface DMARCReport {
  id: number;
  domain_id: number;
  report_id: string;
  org_name: string;
  begin_ts: number;
  end_ts: number;
  policy_p: string;
  total_count: number;
  pass_count: number;
  fail_count: number;
  records_json: string;
  imported_at: number;
}

export interface DMARCDailyBucket {
  date: string;
  total: number;
  pass: number;
  fail: number;
}

export interface DMARCSourceAgg {
  source_ip: string;
  header_from: string;
  total_count: number;
  pass_count: number;
  fail_count: number;
  disposition?: string;
  dkim_domain?: string;
  spf_domain?: string;
}

export interface DMARCAnalyticsSummary {
  report_count: number;
  total_messages: number;
  pass_count: number;
  fail_count: number;
  pass_rate: number;
  unique_org_count: number;
  daily_trend: DMARCDailyBucket[];
  top_sources: DMARCSourceAgg[];
}

export interface DMARCReportsResponse {
  summary: DMARCAnalyticsSummary;
  reports: DMARCReport[];
}

export interface DMARCImportResponse {
  ok: boolean;
  imported: number;
  skipped: number;
}

/** Satu pesan di dalam antrean Postfix. */
export interface QueueItem {
  queue_id: string;
  arrival_time: string;
  message_size: number;
  sender: string;
  recipients: string[];
  queue_name: string;
  delay_reason?: string;
}

export interface QueueResponse {
  queue: QueueItem[];
  logs: string[];
  queue_error?: string;
}
