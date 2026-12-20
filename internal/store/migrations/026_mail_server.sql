-- Migrasi 026: Skema Mail Server terkelola (Postfix/Dovecot/Rspamd) & sesi Webmail standalone
CREATE TABLE IF NOT EXISTS mail_domains (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domain TEXT NOT NULL UNIQUE,
    mail_hostname TEXT NOT NULL,
    webmail_hostname TEXT NOT NULL DEFAULT '',
    webmail_enabled INTEGER NOT NULL DEFAULT 1,
    active INTEGER NOT NULL DEFAULT 1,
    dkim_selector TEXT NOT NULL DEFAULT '',
    dkim_public_txt TEXT NOT NULL DEFAULT '',
    dkim_key_path TEXT NOT NULL DEFAULT '',
    spf_policy TEXT NOT NULL DEFAULT '~all',
    spf_includes TEXT NOT NULL DEFAULT '',
    dmarc_policy TEXT NOT NULL DEFAULT 'none',
    dmarc_pct INTEGER NOT NULL DEFAULT 100,
    dmarc_adkim TEXT NOT NULL DEFAULT 'r',
    dmarc_aspf TEXT NOT NULL DEFAULT 'r',
    dmarc_rua TEXT NOT NULL DEFAULT '',
    dmarc_ruf TEXT NOT NULL DEFAULT '',
    catch_all_target TEXT NOT NULL DEFAULT '',
    tls_enabled INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS mail_mailboxes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domain_id INTEGER NOT NULL REFERENCES mail_domains(id) ON DELETE CASCADE,
    local_part TEXT NOT NULL,
    email TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL,
    quota_mb INTEGER NOT NULL DEFAULT 1024,
    signature_html TEXT NOT NULL DEFAULT '',
    external_images_policy TEXT NOT NULL DEFAULT 'ask',
    active INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(domain_id, local_part)
);

CREATE TABLE IF NOT EXISTS mail_aliases (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domain_id INTEGER NOT NULL REFERENCES mail_domains(id) ON DELETE CASCADE,
    source_email TEXT NOT NULL,
    destination_email TEXT NOT NULL,
    active INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    UNIQUE(source_email, destination_email)
);

CREATE TABLE IF NOT EXISTS mail_dmarc_reports (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domain_id INTEGER NOT NULL REFERENCES mail_domains(id) ON DELETE CASCADE,
    report_id TEXT NOT NULL,
    org_name TEXT NOT NULL,
    begin_ts INTEGER NOT NULL,
    end_ts INTEGER NOT NULL,
    policy_p TEXT NOT NULL DEFAULT '',
    total_count INTEGER NOT NULL DEFAULT 0,
    pass_count INTEGER NOT NULL DEFAULT 0,
    fail_count INTEGER NOT NULL DEFAULT 0,
    records_json TEXT NOT NULL DEFAULT '[]',
    imported_at INTEGER NOT NULL,
    UNIQUE(domain_id, org_name, report_id)
);

CREATE TABLE IF NOT EXISTS webmail_sessions (
    token_hash TEXT PRIMARY KEY,
    mailbox_id INTEGER NOT NULL REFERENCES mail_mailboxes(id) ON DELETE CASCADE,
    email TEXT NOT NULL,
    imap_username TEXT NOT NULL,
    secret_enc TEXT NOT NULL,
    is_sso INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    last_used_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS webmail_sso_tokens (
    token_hash TEXT PRIMARY KEY,
    mailbox_id INTEGER NOT NULL REFERENCES mail_mailboxes(id) ON DELETE CASCADE,
    created_by_user_id INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_mail_mailboxes_domain ON mail_mailboxes(domain_id);
CREATE INDEX IF NOT EXISTS idx_mail_aliases_domain ON mail_aliases(domain_id);
CREATE INDEX IF NOT EXISTS idx_mail_dmarc_reports_domain_end ON mail_dmarc_reports(domain_id, end_ts DESC);
CREATE INDEX IF NOT EXISTS idx_webmail_sessions_mailbox ON webmail_sessions(mailbox_id);
CREATE INDEX IF NOT EXISTS idx_webmail_sessions_expires ON webmail_sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_webmail_sso_expires ON webmail_sso_tokens(expires_at);
