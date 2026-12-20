package mailserver

// DNSRecordSpec merepresentasikan spesifikasi satu record DNS yang direkomendasikan
// atau wajib dipasang agar pengiriman dan penerimaan email domain berjalan optimal.
type DNSRecordSpec struct {
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	FQDN     string   `json:"fqdn"`
	Value    string   `json:"value"`
	Priority int      `json:"priority,omitempty"`
	Proxied  bool     `json:"proxied"`
	Purpose  string   `json:"purpose"`
	Required bool     `json:"required"`
	Chunks   []string `json:"chunks,omitempty"`
}

// HealthCheckItem merepresentasikan hasil satu pemeriksaan kesehatan DNS atau konektivitas mail server.
type HealthCheckItem struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Status    string `json:"status"`
	Detail    string `json:"detail"`
	Observed  string `json:"observed,omitempty"`
	Expected  string `json:"expected,omitempty"`
	Points    int    `json:"points"`
	MaxPoints int    `json:"max_points"`
}

// HealthReport merangkum skor deliverability dan hasil audit lengkap untuk satu domain email.
type HealthReport struct {
	Domain      string            `json:"domain"`
	ServerIP    string            `json:"server_ip"`
	Score       int               `json:"score"`
	Grade       string            `json:"grade"`
	SPFLookups  int               `json:"spf_lookups"`
	Checks      []HealthCheckItem `json:"checks"`
	Suggestions []string          `json:"suggestions"`
	CheckedAt   int64             `json:"checked_at"`
}

// DMARCPolicyInput menampung konfigurasi kebijakan SPF, DMARC, catch-all, dan webmail domain.
type DMARCPolicyInput struct {
	SPFPolicy      string   `json:"spf_policy"`
	SPFIncludes    []string `json:"spf_includes"`
	DMARCPolicy    string   `json:"dmarc_policy"`
	DMARCPct       int      `json:"dmarc_pct"`
	DMARCAdkim     string   `json:"dmarc_adkim"`
	DMARCAspf      string   `json:"dmarc_aspf"`
	DMARCRua       string   `json:"dmarc_rua"`
	DMARCRuf       string   `json:"dmarc_ruf"`
	CatchAllTarget string   `json:"catch_all_target"`
	WebmailEnabled *bool    `json:"webmail_enabled,omitempty"`
}

// DMARCRecordSummary memuat ringkasan metadata dan agregat hasil laporan DMARC RUA.
type DMARCRecordSummary struct {
	ReportID   string `json:"report_id"`
	OrgName    string `json:"org_name"`
	Email      string `json:"email"`
	BeginTS    int64  `json:"begin_ts"`
	EndTS      int64  `json:"end_ts"`
	Domain     string `json:"domain"`
	PolicyP    string `json:"policy_p"`
	PolicySP   string `json:"policy_sp"`
	PolicyPct  int    `json:"policy_pct"`
	TotalCount int    `json:"total_count"`
	PassCount  int    `json:"pass_count"`
	FailCount  int    `json:"fail_count"`
}

// DMARCAggregateParsed merepresentasikan hasil parsing lengkap laporan agregat DMARC XML beserta daftar sumber.
type DMARCAggregateParsed struct {
	ReportID   string              `json:"report_id"`
	OrgName    string              `json:"org_name"`
	Email      string              `json:"email"`
	BeginTS    int64               `json:"begin_ts"`
	EndTS      int64               `json:"end_ts"`
	Domain     string              `json:"domain"`
	PolicyP    string              `json:"policy_p"`
	PolicySP   string              `json:"policy_sp"`
	PolicyPct  int                 `json:"policy_pct"`
	TotalCount int                 `json:"total_count"`
	PassCount  int                 `json:"pass_count"`
	FailCount  int                 `json:"fail_count"`
	Records    []DMARCSourceRecord `json:"records"`
}

// DMARCSourceRecord merepresentasikan satu baris statistik pengirim di dalam laporan agregat DMARC.
type DMARCSourceRecord struct {
	SourceIP    string `json:"source_ip"`
	Count       int    `json:"count"`
	Disposition string `json:"disposition"`
	DKIMResult  string `json:"dkim_result"`
	SPFResult   string `json:"spf_result"`
	HeaderFrom  string `json:"header_from"`
	DKIMDomain  string `json:"dkim_domain"`
	SPFDomain   string `json:"spf_domain"`
	Aligned     bool   `json:"aligned"`
}

// QueueItem merepresentasikan satu pesan di dalam antrean Postfix.
type QueueItem struct {
	QueueID     string   `json:"queue_id"`
	ArrivalTime string   `json:"arrival_time"`
	MessageSize int64    `json:"message_size"`
	Sender      string   `json:"sender"`
	Recipients  []string `json:"recipients"`
	QueueName   string   `json:"queue_name"`
	DelayReason string   `json:"delay_reason,omitempty"`
}

// StackServiceStatus merepresentasikan status instalasi dan layanan satu komponen stack mail server.
type StackServiceStatus struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Active    bool   `json:"active"`
	Version   string `json:"version,omitempty"`
}

// StackStatus merangkum status keseluruhan stack Postfix/Dovecot/Rspamd dan konfigurasi relay host.
type StackStatus struct {
	Installed            bool                 `json:"installed"`
	Ready                bool                 `json:"ready"`
	Services             []StackServiceStatus `json:"services"`
	ServerIP             string               `json:"server_ip"`
	Hostname             string               `json:"hostname"`
	Port25Open           *bool                `json:"port25_open,omitempty"`
	RelayConfigured      bool                 `json:"relay_configured"`
	RelayHost            string               `json:"relay_host,omitempty"`
	RelayPort            int                  `json:"relay_port,omitempty"`
	RelayUsername        string               `json:"relay_username,omitempty"`
	RelayHasPassword     bool                 `json:"relay_has_password"`
	RelayUseTLS          bool                 `json:"relay_use_tls"`
	AvailableSiteDomains []string             `json:"available_site_domains"`
}
