package mailserver

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"fikpanel/internal/mail"
	"fikpanel/internal/store"
)

const (
	// MaxDMARCCompressedBytes adalah batas ukuran input terkompresi maupun lampiran mentah (5 MB).
	MaxDMARCCompressedBytes = 5 << 20
	// MaxDMARCDecompressedBytes adalah batas total ukuran XML hasil dekompresi (25 MB).
	MaxDMARCDecompressedBytes = 25 << 20
	// MaxDMARCRecordsPerReport adalah batas maksimum elemen <record> dalam satu laporan DMARC.
	MaxDMARCRecordsPerReport = 5000

	// maxDMARCZipEntries membatasi jumlah berkas XML yang diproses dalam satu arsip ZIP.
	maxDMARCZipEntries = 10
	// maxDMARCTopSources membatasi jumlah sumber pengirim teratas pada ringkasan analitik DMARC.
	maxDMARCTopSources = 50
	// defaultDMARCMailboxLimit adalah jumlah pesan INBOX default yang dipindai saat impor.
	defaultDMARCMailboxLimit = 50
	// maxDMARCMailboxLimit adalah batas atas pesan INBOX yang boleh dipindai dalam sekali impor.
	maxDMARCMailboxLimit = 100
)

// DMARCDailyBucket merepresentasikan agregasi harian pesan lulus dan gagal DMARC.
type DMARCDailyBucket struct {
	Date  string `json:"date"`
	Total int    `json:"total"`
	Pass  int    `json:"pass"`
	Fail  int    `json:"fail"`
}

// DMARCSourceAgg merepresentasikan agregasi statistik per kombinasi IP sumber dan domain header_from.
type DMARCSourceAgg struct {
	SourceIP    string `json:"source_ip"`
	HeaderFrom  string `json:"header_from"`
	TotalCount  int    `json:"total_count"`
	PassCount   int    `json:"pass_count"`
	FailCount   int    `json:"fail_count"`
	Disposition string `json:"disposition,omitempty"`
	DKIMDomain  string `json:"dkim_domain,omitempty"`
	SPFDomain   string `json:"spf_domain,omitempty"`
}

// DMARCAnalyticsSummary merangkum analitik agregat dari sekumpulan laporan DMARC yang tersimpan.
type DMARCAnalyticsSummary struct {
	ReportCount    int                `json:"report_count"`
	TotalMessages  int                `json:"total_messages"`
	PassCount      int                `json:"pass_count"`
	FailCount      int                `json:"fail_count"`
	PassRate       float64            `json:"pass_rate"`
	UniqueOrgCount int                `json:"unique_org_count"`
	DailyTrend     []DMARCDailyBucket `json:"daily_trend"`
	TopSources     []DMARCSourceAgg   `json:"top_sources"`
}

// MailAttachmentFetcher mengabstraksikan operasi baca mailbox IMAP dari internal/mail.Service.
type MailAttachmentFetcher interface {
	ListMessages(ctx context.Context, a mail.Account, q mail.ListQuery) (*mail.ListPage, error)
	GetMessage(ctx context.Context, a mail.Account, o mail.GetOptions) (*mail.Message, error)
	StreamAttachment(ctx context.Context, a mail.Account, folder string, uid uint32, partID string, write func(filename, contentType string, body io.Reader) error) error
}

// Pastikan *mail.Service selalu memenuhi antarmuka MailAttachmentFetcher.
var _ MailAttachmentFetcher = (*mail.Service)(nil)

type dmarcFeedbackMetadata struct {
	OrgName   string `xml:"org_name"`
	Email     string `xml:"email"`
	ReportID  string `xml:"report_id"`
	DateRange struct {
		Begin string `xml:"begin"`
		End   string `xml:"end"`
	} `xml:"date_range"`
}

type dmarcPolicyPublished struct {
	Domain string `xml:"domain"`
	P      string `xml:"p"`
	SP     string `xml:"sp"`
	Pct    string `xml:"pct"`
}

type dmarcAuthDomain struct {
	Domain string `xml:"domain"`
}

type dmarcRecordXML struct {
	Row struct {
		SourceIP        string `xml:"source_ip"`
		Count           string `xml:"count"`
		PolicyEvaluated struct {
			Disposition string `xml:"disposition"`
			DKIM        string `xml:"dkim"`
			SPF         string `xml:"spf"`
		} `xml:"policy_evaluated"`
	} `xml:"row"`
	Identifiers struct {
		HeaderFrom string `xml:"header_from"`
	} `xml:"identifiers"`
	AuthResults struct {
		DKIM []dmarcAuthDomain `xml:"dkim"`
		SPF  []dmarcAuthDomain `xml:"spf"`
	} `xml:"auth_results"`
}

// ParseDMARCReportBytes mendeteksi format laporan berdasarkan magic bytes (GZIP, ZIP, atau XML mentah)
// dan mengembalikan daftar laporan agregat DMARC RFC 7489 dengan perlindungan anti zip-bomb serta anti XXE.
func ParseDMARCReportBytes(_ string, raw []byte) ([]DMARCAggregateParsed, error) {
	if len(raw) == 0 {
		return nil, errors.New("isi laporan DMARC kosong")
	}
	if len(raw) > MaxDMARCCompressedBytes {
		return nil, fmt.Errorf("ukuran berkas laporan DMARC melebihi batas maksimum %d MB", MaxDMARCCompressedBytes>>20)
	}

	// Deteksi format selalu memakai magic bytes agar tidak tertipu ekstensi nama berkas.
	if isGzipMagic(raw) {
		xmlBytes, err := decompressGzipBounded(raw)
		if err != nil {
			return nil, err
		}
		parsed, err := parseDMARCXML(xmlBytes)
		if err != nil {
			return nil, err
		}
		return []DMARCAggregateParsed{parsed}, nil
	}

	if isZipMagic(raw) {
		return parseDMARCZip(raw)
	}

	if len(raw) > MaxDMARCDecompressedBytes {
		return nil, fmt.Errorf("ukuran data hasil dekompresi melebihi batas maksimum %d MB", MaxDMARCDecompressedBytes>>20)
	}
	parsed, err := parseDMARCXML(raw)
	if err != nil {
		return nil, err
	}
	return []DMARCAggregateParsed{parsed}, nil
}

// isGzipMagic memeriksa dua byte tanda tangan berkas GZIP (\x1f\x8b).
func isGzipMagic(raw []byte) bool {
	return len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b
}

// isZipMagic memeriksa empat byte tanda tangan arsip lokal ZIP (PK\x03\x04).
func isZipMagic(raw []byte) bool {
	return len(raw) >= 4 && raw[0] == 'P' && raw[1] == 'K' && raw[2] == 0x03 && raw[3] == 0x04
}

// readBounded membaca stream hingga batas limit+1 byte untuk mendeteksi payload berlebih tanpa OOM.
func readBounded(r io.Reader, limit int64, limitErrMsg string) ([]byte, error) {
	if limit < 0 {
		return nil, errors.New(limitErrMsg)
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("gagal membaca isi laporan DMARC: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, errors.New(limitErrMsg)
	}
	return data, nil
}

// decompressGzipBounded mengekstrak satu stream GZIP dengan batas maksimum MaxDMARCDecompressedBytes.
func decompressGzipBounded(raw []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("berkas GZIP laporan DMARC tidak valid: %w", err)
	}
	defer gz.Close()

	// Matikan multistream agar stream tersembunyi di belakang stream pertama tidak ikut diproses.
	gz.Multistream(false)
	limitMsg := fmt.Sprintf("ukuran data hasil dekompresi melebihi batas maksimum %d MB", MaxDMARCDecompressedBytes>>20)
	return readBounded(gz, MaxDMARCDecompressedBytes, limitMsg)
}

// isSkippedZipEntry menentukan apakah entri ZIP harus dilewati (direktori, metadata macOS, atau non-XML).
func isSkippedZipEntry(f *zip.File) bool {
	if f.FileInfo().IsDir() {
		return true
	}
	name := strings.ReplaceAll(f.Name, "\\", "/")
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasSuffix(name, "/") {
		return true
	}
	if name == "__MACOSX" || strings.HasPrefix(name, "__MACOSX/") || strings.Contains(name, "/__MACOSX/") {
		return true
	}
	if strings.HasPrefix(path.Base(name), "._") {
		return true
	}
	return !strings.EqualFold(path.Ext(name), ".xml")
}

// parseDMARCZip mengekstrak dan mem-parse hingga 10 entri XML di dalam arsip ZIP
// dengan anggaran byte dekompresi gabungan yang dibagi bersama antar seluruh entri.
func parseDMARCZip(raw []byte) ([]DMARCAggregateParsed, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("arsip ZIP laporan DMARC tidak valid: %w", err)
	}

	remaining := int64(MaxDMARCDecompressedBytes)
	limitMsg := fmt.Sprintf("ukuran data hasil dekompresi melebihi batas maksimum %d MB", MaxDMARCDecompressedBytes>>20)
	results := make([]DMARCAggregateParsed, 0, min(len(zr.File), maxDMARCZipEntries))
	processed := 0

	for _, f := range zr.File {
		if processed >= maxDMARCZipEntries {
			break
		}
		if isSkippedZipEntry(f) {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("gagal membuka entri ZIP %q: %w", f.Name, err)
		}
		xmlBytes, readErr := readBounded(rc, remaining, limitMsg)
		_ = rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		remaining -= int64(len(xmlBytes))

		parsed, err := parseDMARCXML(xmlBytes)
		if err != nil {
			return nil, fmt.Errorf("gagal mem-parse entri ZIP %q: %w", f.Name, err)
		}
		results = append(results, parsed)
		processed++
	}

	if len(results) == 0 {
		return nil, errors.New("arsip ZIP tidak berisi laporan XML DMARC")
	}
	return results, nil
}

// parseOptionalInt64 mengonversi string angka opsional setelah memangkas spasi tepi.
func parseOptionalInt64(raw, field string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	val, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("nilai %s laporan DMARC tidak valid: %w", field, err)
	}
	return val, nil
}

// parseOptionalInt mengonversi string bilangan bulat opsional setelah memangkas spasi tepi.
func parseOptionalInt(raw, field string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	val, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("nilai %s laporan DMARC tidak valid: %w", field, err)
	}
	return val, nil
}

// parseDMARCXML membaca dokumen XML RFC 7489 secara streaming dengan Strict mode tanpa ekspansi entitas eksternal.
func parseDMARCXML(data []byte) (DMARCAggregateParsed, error) {
	var out DMARCAggregateParsed
	out.Records = []DMARCSourceRecord{}

	dec := xml.NewDecoder(bytes.NewReader(data))
	// Strict: true dan Entity nil menjaga parser aman terhadap XML rusak dan serangan XXE.
	dec.Strict = true

	var foundRoot bool
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, fmt.Errorf("format XML laporan DMARC tidak valid: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local != "feedback" {
				return out, fmt.Errorf("elemen root laporan DMARC harus <feedback>, ditemukan <%s>", t.Name.Local)
			}
			foundRoot = true
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				return out, errors.New("format XML laporan DMARC tidak valid: ditemukan teks di luar elemen root")
			}
		}
		if foundRoot {
			break
		}
	}
	if !foundRoot {
		return out, errors.New("dokumen XML laporan DMARC tidak memiliki elemen <feedback>")
	}

	var meta dmarcFeedbackMetadata
	var policy dmarcPolicyPublished
	recordCount := 0

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, errors.New("format XML laporan DMARC tidak valid: tag penutup </feedback> tidak ditemukan")
		}
		if err != nil {
			return out, fmt.Errorf("format XML laporan DMARC tidak valid: %w", err)
		}

		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "feedback" {
				goto finishRoot
			}
		case xml.StartElement:
			switch t.Name.Local {
			case "report_metadata":
				if err := dec.DecodeElement(&meta, &t); err != nil {
					return out, fmt.Errorf("format report_metadata DMARC tidak valid: %w", err)
				}
			case "policy_published":
				if err := dec.DecodeElement(&policy, &t); err != nil {
					return out, fmt.Errorf("format policy_published DMARC tidak valid: %w", err)
				}
			case "record":
				recordCount++
				if recordCount > MaxDMARCRecordsPerReport {
					return out, fmt.Errorf("jumlah record DMARC melebihi batas maksimum %d", MaxDMARCRecordsPerReport)
				}
				var recXML dmarcRecordXML
				if err := dec.DecodeElement(&recXML, &t); err != nil {
					return out, fmt.Errorf("format record DMARC ke-%d tidak valid: %w", recordCount, err)
				}
				rec, err := convertDMARCRecord(recXML)
				if err != nil {
					return out, err
				}
				var ok bool
				if out.TotalCount, ok = safeAddInt(out.TotalCount, rec.Count); !ok {
					return out, errors.New("total count laporan DMARC melebihi batas integer maksimum")
				}
				if rec.Aligned {
					if out.PassCount, ok = safeAddInt(out.PassCount, rec.Count); !ok {
						return out, errors.New("pass count laporan DMARC melebihi batas integer maksimum")
					}
				} else {
					if out.FailCount, ok = safeAddInt(out.FailCount, rec.Count); !ok {
						return out, errors.New("fail count laporan DMARC melebihi batas integer maksimum")
					}
				}
				out.Records = append(out.Records, rec)
			default:
				if err := dec.Skip(); err != nil {
					return out, fmt.Errorf("format XML laporan DMARC tidak valid: %w", err)
				}
			}
		}
	}

finishRoot:
	// Pastikan tidak ada elemen atau teks liar setelah </feedback>.
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, fmt.Errorf("format XML laporan DMARC tidak valid: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return out, errors.New("format XML laporan DMARC tidak valid: ditemukan elemen tambahan setelah </feedback>")
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 {
				return out, errors.New("format XML laporan DMARC tidak valid: ditemukan teks tambahan setelah </feedback>")
			}
		}
	}

	out.OrgName = strings.TrimSpace(meta.OrgName)
	if out.OrgName == "" {
		return out, errors.New("metadata laporan DMARC tidak memiliki org_name")
	}
	out.ReportID = strings.TrimSpace(meta.ReportID)
	if out.ReportID == "" {
		return out, errors.New("metadata laporan DMARC tidak memiliki report_id")
	}
	out.Email = strings.TrimSpace(meta.Email)

	var err error
	if out.BeginTS, err = parseOptionalInt64(meta.DateRange.Begin, "date_range.begin"); err != nil {
		return out, err
	}
	if out.EndTS, err = parseOptionalInt64(meta.DateRange.End, "date_range.end"); err != nil {
		return out, err
	}
	if out.PolicyPct, err = parseOptionalInt(policy.Pct, "policy_published.pct"); err != nil {
		return out, err
	}
	out.Domain = strings.ToLower(strings.TrimSpace(policy.Domain))
	out.PolicyP = strings.ToLower(strings.TrimSpace(policy.P))
	out.PolicySP = strings.ToLower(strings.TrimSpace(policy.SP))

	return out, nil
}

// safeAddInt menjumlahkan dua bilangan non-negatif dan mengembalikan false bila terjadi overflow int.
func safeAddInt(a, b int) (int, bool) {
	if a < 0 {
		a = 0
	}
	if b < 0 {
		b = 0
	}
	if b > math.MaxInt-a {
		return math.MaxInt, false
	}
	return a + b, true
}

// saturatingAddInt menjumlahkan dua bilangan non-negatif dan menahan hasil di math.MaxInt saat overflow.
func saturatingAddInt(a, b int) int {
	sum, _ := safeAddInt(a, b)
	return sum
}

// convertDMARCRecord memetakan elemen XML <record> ke DMARCSourceRecord beserta evaluasi alignment RFC 7489.
func convertDMARCRecord(recXML dmarcRecordXML) (DMARCSourceRecord, error) {
	cnt, err := parseOptionalInt(recXML.Row.Count, "row.count")
	if err != nil {
		return DMARCSourceRecord{}, err
	}
	if cnt <= 0 {
		cnt = 0
	}

	dkimEval := strings.ToLower(strings.TrimSpace(recXML.Row.PolicyEvaluated.DKIM))
	spfEval := strings.ToLower(strings.TrimSpace(recXML.Row.PolicyEvaluated.SPF))
	// Sesuai RFC 7489, pesan dianggap lulus DMARC jika DKIM atau SPF aligned bernilai pass.
	aligned := strings.EqualFold(dkimEval, "pass") || strings.EqualFold(spfEval, "pass")

	item := DMARCSourceRecord{
		SourceIP:    strings.TrimSpace(recXML.Row.SourceIP),
		Count:       cnt,
		Disposition: strings.ToLower(strings.TrimSpace(recXML.Row.PolicyEvaluated.Disposition)),
		DKIMResult:  dkimEval,
		SPFResult:   spfEval,
		HeaderFrom:  strings.ToLower(strings.TrimSpace(recXML.Identifiers.HeaderFrom)),
		Aligned:     aligned,
	}
	if len(recXML.AuthResults.DKIM) > 0 {
		item.DKIMDomain = strings.ToLower(strings.TrimSpace(recXML.AuthResults.DKIM[0].Domain))
	}
	if len(recXML.AuthResults.SPF) > 0 {
		item.SPFDomain = strings.ToLower(strings.TrimSpace(recXML.AuthResults.SPF[0].Domain))
	}
	return item, nil
}

// AggregateDMARCSummary menghitung metrik keseluruhan, tren harian UTC, dan daftar sumber pengirim teratas.
func AggregateDMARCSummary(reports []store.DMARCReport) DMARCAnalyticsSummary {
	summary := DMARCAnalyticsSummary{
		ReportCount: len(reports),
		DailyTrend:  []DMARCDailyBucket{},
		TopSources:  []DMARCSourceAgg{},
	}
	if len(reports) == 0 {
		return summary
	}

	type sourceKey struct {
		ip         string
		headerFrom string
	}

	orgs := make(map[string]struct{})
	dailyMap := make(map[string]*DMARCDailyBucket)
	sourceMap := make(map[sourceKey]*DMARCSourceAgg)

	for _, r := range reports {
		total := max(r.TotalCount, 0)
		pass := max(r.PassCount, 0)
		fail := max(r.FailCount, 0)

		summary.TotalMessages = saturatingAddInt(summary.TotalMessages, total)
		summary.PassCount = saturatingAddInt(summary.PassCount, pass)
		summary.FailCount = saturatingAddInt(summary.FailCount, fail)

		if org := strings.ToLower(strings.TrimSpace(r.OrgName)); org != "" {
			orgs[org] = struct{}{}
		}

		ts := r.EndTS
		if ts <= 0 {
			ts = r.BeginTS
		}
		if ts > 0 {
			dateKey := time.Unix(ts, 0).UTC().Format("2006-01-02")
			bucket, ok := dailyMap[dateKey]
			if !ok {
				bucket = &DMARCDailyBucket{Date: dateKey}
				dailyMap[dateKey] = bucket
			}
			bucket.Total = saturatingAddInt(bucket.Total, total)
			bucket.Pass = saturatingAddInt(bucket.Pass, pass)
			bucket.Fail = saturatingAddInt(bucket.Fail, fail)
		}

		if strings.TrimSpace(r.RecordsJSON) == "" {
			continue
		}
		var recs []DMARCSourceRecord
		if err := json.Unmarshal([]byte(r.RecordsJSON), &recs); err != nil {
			continue
		}
		for _, rec := range recs {
			cnt := max(rec.Count, 0)
			key := sourceKey{
				ip:         strings.TrimSpace(rec.SourceIP),
				headerFrom: strings.ToLower(strings.TrimSpace(rec.HeaderFrom)),
			}
			agg, ok := sourceMap[key]
			if !ok {
				agg = &DMARCSourceAgg{
					SourceIP:   key.ip,
					HeaderFrom: key.headerFrom,
				}
				sourceMap[key] = agg
			}
			agg.TotalCount = saturatingAddInt(agg.TotalCount, cnt)
			if rec.Aligned {
				agg.PassCount = saturatingAddInt(agg.PassCount, cnt)
			} else {
				agg.FailCount = saturatingAddInt(agg.FailCount, cnt)
			}
			if agg.Disposition == "" && rec.Disposition != "" {
				agg.Disposition = strings.ToLower(strings.TrimSpace(rec.Disposition))
			}
			if agg.DKIMDomain == "" && rec.DKIMDomain != "" {
				agg.DKIMDomain = strings.ToLower(strings.TrimSpace(rec.DKIMDomain))
			}
			if agg.SPFDomain == "" && rec.SPFDomain != "" {
				agg.SPFDomain = strings.ToLower(strings.TrimSpace(rec.SPFDomain))
			}
		}
	}

	summary.UniqueOrgCount = len(orgs)
	if summary.TotalMessages > 0 {
		summary.PassRate = math.Round((float64(summary.PassCount)/float64(summary.TotalMessages))*10000) / 100
	}

	summary.DailyTrend = make([]DMARCDailyBucket, 0, len(dailyMap))
	for _, b := range dailyMap {
		summary.DailyTrend = append(summary.DailyTrend, *b)
	}
	sort.Slice(summary.DailyTrend, func(i, j int) bool {
		return summary.DailyTrend[i].Date < summary.DailyTrend[j].Date
	})

	summary.TopSources = make([]DMARCSourceAgg, 0, len(sourceMap))
	for _, s := range sourceMap {
		summary.TopSources = append(summary.TopSources, *s)
	}
	sort.Slice(summary.TopSources, func(i, j int) bool {
		if summary.TopSources[i].FailCount != summary.TopSources[j].FailCount {
			return summary.TopSources[i].FailCount > summary.TopSources[j].FailCount
		}
		if summary.TopSources[i].TotalCount != summary.TopSources[j].TotalCount {
			return summary.TopSources[i].TotalCount > summary.TopSources[j].TotalCount
		}
		if summary.TopSources[i].SourceIP != summary.TopSources[j].SourceIP {
			return summary.TopSources[i].SourceIP < summary.TopSources[j].SourceIP
		}
		return summary.TopSources[i].HeaderFrom < summary.TopSources[j].HeaderFrom
	})
	if len(summary.TopSources) > maxDMARCTopSources {
		summary.TopSources = summary.TopSources[:maxDMARCTopSources]
	}

	return summary
}

// isDMARCAttachmentName memeriksa apakah nama lampiran memakai ekstensi laporan DMARC yang didukung.
func isDMARCAttachmentName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".xml.gz") ||
		strings.HasSuffix(lower, ".xml") ||
		strings.HasSuffix(lower, ".gz") ||
		strings.HasSuffix(lower, ".zip")
}

// ImportDMARCFromMailbox memindai pesan terbaru di INBOX, mengunduh lampiran laporan DMARC
// dengan batas MaxDMARCCompressedBytes, lalu melewati lampiran yang tidak valid sambil menghitung jumlahnya.
func ImportDMARCFromMailbox(ctx context.Context, fetcher MailAttachmentFetcher, acct mail.Account, limit int) ([]DMARCAggregateParsed, int, error) {
	if fetcher == nil {
		return nil, 0, errors.New("layanan mailbox tidak tersedia")
	}
	if limit <= 0 {
		limit = defaultDMARCMailboxLimit
	}
	if limit > maxDMARCMailboxLimit {
		limit = maxDMARCMailboxLimit
	}

	page, err := fetcher.ListMessages(ctx, acct, mail.ListQuery{
		Folder: "INBOX",
		Limit:  limit,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("gagal membaca daftar pesan INBOX: %w", err)
	}

	parsed := []DMARCAggregateParsed{}
	skipped := 0
	if page == nil {
		return parsed, skipped, nil
	}

	limitMsg := fmt.Sprintf("ukuran lampiran laporan DMARC melebihi batas maksimum %d MB", MaxDMARCCompressedBytes>>20)
	for _, env := range page.Items {
		if err := ctx.Err(); err != nil {
			return parsed, skipped, err
		}
		if !env.HasAttachment {
			continue
		}

		msg, err := fetcher.GetMessage(ctx, acct, mail.GetOptions{
			Folder:   "INBOX",
			UID:      env.UID,
			MarkSeen: false,
			Images:   mail.ImagesBlock,
		})
		if err != nil {
			if ctx.Err() != nil {
				return parsed, skipped, ctx.Err()
			}
			skipped++
			continue
		}

		for _, att := range msg.Attachments {
			if err := ctx.Err(); err != nil {
				return parsed, skipped, err
			}
			if !isDMARCAttachmentName(att.Filename) {
				continue
			}
			// Hindari unduhan penuh body IMAP bila metadata ukuran lampiran sudah melampaui batas.
			if att.Size > MaxDMARCCompressedBytes {
				skipped++
				continue
			}

			attName := att.Filename
			var raw []byte
			streamErr := fetcher.StreamAttachment(ctx, acct, "INBOX", env.UID, att.PartID, func(filename, _ string, body io.Reader) error {
				if filename != "" {
					attName = filename
				}
				var rerr error
				raw, rerr = readBounded(body, MaxDMARCCompressedBytes, limitMsg)
				return rerr
			})
			if streamErr != nil {
				if ctx.Err() != nil {
					return parsed, skipped, ctx.Err()
				}
				skipped++
				continue
			}

			items, perr := ParseDMARCReportBytes(attName, raw)
			if perr != nil {
				skipped++
				continue
			}
			parsed = append(parsed, items...)
		}
	}

	return parsed, skipped, nil
}
