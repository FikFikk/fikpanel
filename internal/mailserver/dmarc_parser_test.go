package mailserver

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"fikpanel/internal/mail"
	"fikpanel/internal/store"
)

const sampleDMARCXMLGoogle = `<?xml version="1.0" encoding="UTF-8" ?>
<feedback>
  <report_metadata>
    <org_name>google.com</org_name>
    <email>noreply-dmarc-support@google.com</email>
    <report_id>1234567890123456789</report_id>
    <date_range>
      <begin>1734566400</begin>
      <end>1734652800</end>
    </date_range>
  </report_metadata>
  <policy_published>
    <domain>example.com</domain>
    <adkim>r</adkim>
    <aspf>r</aspf>
    <p>quarantine</p>
    <sp>none</sp>
    <pct>100</pct>
  </policy_published>
  <record>
    <row>
      <source_ip>203.0.113.10</source_ip>
      <count>7</count>
      <policy_evaluated>
        <disposition>none</disposition>
        <dkim>pass</dkim>
        <spf>fail</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <header_from>example.com</header_from>
    </identifiers>
    <auth_results>
      <dkim>
        <domain>example.com</domain>
        <result>pass</result>
      </dkim>
      <spf>
        <domain>bounce.other.net</domain>
        <result>softfail</result>
      </spf>
    </auth_results>
  </record>
  <record>
    <row>
      <source_ip>198.51.100.42</source_ip>
      <count>3</count>
      <policy_evaluated>
        <disposition>quarantine</disposition>
        <dkim>fail</dkim>
        <spf>fail</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <header_from>example.com</header_from>
    </identifiers>
    <auth_results>
      <dkim>
        <domain>spoof.bad</domain>
        <result>fail</result>
      </dkim>
      <spf>
        <domain>spoof.bad</domain>
        <result>fail</result>
      </spf>
    </auth_results>
  </record>
  <record>
    <row>
      <source_ip>192.0.2.5</source_ip>
      <count>0</count>
      <policy_evaluated>
        <disposition>none</disposition>
        <dkim>fail</dkim>
        <spf>pass</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <header_from>example.com</header_from>
    </identifiers>
    <auth_results>
      <spf>
        <domain>example.com</domain>
        <result>pass</result>
      </spf>
    </auth_results>
  </record>
</feedback>`

const sampleDMARCXMLYahoo = `<?xml version="1.0" encoding="UTF-8"?>
<feedback xmlns="urn:ietf:params:xml:ns:dmarc-2.0">
  <report_metadata>
    <org_name>Yahoo</org_name>
    <email>dmarc-support@yahooinc.com</email>
    <report_id>yahoo-report-001</report_id>
    <date_range>
      <begin>1734480000</begin>
      <end>1734566400</end>
    </date_range>
  </report_metadata>
  <policy_published>
    <domain>example.com</domain>
    <p>reject</p>
    <sp>reject</sp>
    <pct>50</pct>
  </policy_published>
  <record>
    <row>
      <source_ip>203.0.113.20</source_ip>
      <count>4</count>
      <policy_evaluated>
        <disposition>none</disposition>
        <dkim>fail</dkim>
        <spf>pass</spf>
      </policy_evaluated>
    </row>
    <identifiers>
      <header_from>sub.example.com</header_from>
    </identifiers>
    <auth_results>
      <spf>
        <domain>sub.example.com</domain>
        <result>pass</result>
      </spf>
    </auth_results>
  </record>
</feedback>`

// makeGzipPayload mengompresi data mentah ke format GZIP untuk kebutuhan pengujian.
func makeGzipPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatalf("gagal menulis payload gzip: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gagal menutup payload gzip: %v", err)
	}
	return buf.Bytes()
}

// makeZipPayload membangun arsip ZIP di memori dari pasangan nama berkas dan isi.
func makeZipPayload(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("gagal membuat entri zip %s: %v", name, err)
		}
		if len(content) > 0 {
			if _, err := w.Write(content); err != nil {
				t.Fatalf("gagal menulis entri zip %s: %v", name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gagal menutup arsip zip: %v", err)
	}
	return buf.Bytes()
}

// TestParseDMARCReportRawXML memverifikasi parsing XML mentah RFC 7489 dan perhitungan alignment.
func TestParseDMARCReportRawXML(t *testing.T) {
	reports, err := ParseDMARCReportBytes("google.xml", []byte(sampleDMARCXMLGoogle))
	if err != nil {
		t.Fatalf("ParseDMARCReportBytes gagal: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("diharapkan 1 laporan, dapat %d", len(reports))
	}

	rep := reports[0]
	if rep.OrgName != "google.com" || rep.ReportID != "1234567890123456789" {
		t.Fatalf("metadata tidak cocok: %+v", rep)
	}
	if rep.Email != "noreply-dmarc-support@google.com" {
		t.Fatalf("email metadata tidak cocok: %q", rep.Email)
	}
	if rep.BeginTS != 1734566400 || rep.EndTS != 1734652800 {
		t.Fatalf("rentang waktu tidak cocok: %d..%d", rep.BeginTS, rep.EndTS)
	}
	if rep.Domain != "example.com" || rep.PolicyP != "quarantine" || rep.PolicySP != "none" || rep.PolicyPct != 100 {
		t.Fatalf("policy_published tidak cocok: %+v", rep)
	}
	if rep.TotalCount != 10 || rep.PassCount != 7 || rep.FailCount != 3 {
		t.Fatalf("agregasi count salah: total=%d pass=%d fail=%d", rep.TotalCount, rep.PassCount, rep.FailCount)
	}
	if len(rep.Records) != 3 {
		t.Fatalf("diharapkan 3 record, dapat %d", len(rep.Records))
	}
	if !rep.Records[0].Aligned || rep.Records[0].DKIMDomain != "example.com" || rep.Records[0].SPFDomain != "bounce.other.net" {
		t.Fatalf("record pertama seharusnya aligned pass (dkim=pass, spf=fail): %+v", rep.Records[0])
	}
	if rep.Records[1].Aligned || rep.Records[1].Disposition != "quarantine" {
		t.Fatalf("record kedua seharusnya fail (dkim=fail, spf=fail): %+v", rep.Records[1])
	}
	if rep.Records[2].Count != 0 || !rep.Records[2].Aligned {
		t.Fatalf("record ketiga count 0 / spf pass tidak sesuai: %+v", rep.Records[2])
	}
}

// TestParseDMARCReportGzip memastikan deteksi magic bytes GZIP berfungsi tanpa bergantung pada ekstensi berkas.
func TestParseDMARCReportGzip(t *testing.T) {
	gz := makeGzipPayload(t, []byte(sampleDMARCXMLGoogle))
	// Sengaja beri ekstensi .xml untuk membuktikan deteksi berbasis magic bytes.
	reports, err := ParseDMARCReportBytes("disguised.xml", gz)
	if err != nil {
		t.Fatalf("gagal mem-parse laporan gzip: %v", err)
	}
	if len(reports) != 1 || reports[0].TotalCount != 10 || reports[0].PassCount != 7 {
		t.Fatalf("hasil parse gzip tidak sesuai: %+v", reports)
	}
}

// TestParseDMARCReportZip memastikan ZIP multi-laporan diparse dan entri __MACOSX/non-XML dilewati.
func TestParseDMARCReportZip(t *testing.T) {
	payload := makeZipPayload(t, map[string][]byte{
		"google.com!example.com.xml": []byte(sampleDMARCXMLGoogle),
		"yahoo!example.com.xml":      []byte(sampleDMARCXMLYahoo),
		"__MACOSX/._google.xml":      []byte("junk"),
		"nested/__MACOSX/._item.xml": []byte("junk"),
		"README.txt":                 []byte("bukan xml"),
		"folder/":                    {},
	})

	reports, err := ParseDMARCReportBytes("reports.bin", payload)
	if err != nil {
		t.Fatalf("gagal mem-parse arsip ZIP: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("diharapkan 2 laporan dari ZIP, dapat %d", len(reports))
	}

	gotOrg := map[string]DMARCAggregateParsed{}
	for _, r := range reports {
		gotOrg[r.OrgName] = r
	}
	if gotOrg["google.com"].TotalCount != 10 {
		t.Fatalf("laporan Google tidak cocok: %+v", gotOrg["google.com"])
	}
	if gotOrg["Yahoo"].PassCount != 4 || gotOrg["Yahoo"].PolicyPct != 50 {
		t.Fatalf("laporan Yahoo tidak cocok: %+v", gotOrg["Yahoo"])
	}
}

// TestParseDMARCZipBombGzip membuktikan stream GZIP yang membengkak > 25 MB ditolak bersih tanpa OOM.
func TestParseDMARCZipBombGzip(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	chunk := bytes.Repeat([]byte(" "), 1<<20) // 1 MB spasi per iterasi
	for range 26 {
		if _, err := gw.Write(chunk); err != nil {
			t.Fatalf("gagal menulis bom gzip: %v", err)
		}
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gagal menutup bom gzip: %v", err)
	}

	compressed := buf.Bytes()
	if len(compressed) >= MaxDMARCCompressedBytes {
		t.Fatalf("payload bom seharusnya kecil (< 5 MB), ukuran=%d", len(compressed))
	}

	_, err := ParseDMARCReportBytes("bomb.xml.gz", compressed)
	if err == nil {
		t.Fatal("seharusnya menolak payload gzip > 25 MB hasil dekompresi")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "batas maksimum") {
		t.Fatalf("pesan error harus menyebut batas maksimum, dapat: %v", err)
	}
}

// TestParseDMARCZipBombSharedBudget memastikan batas 25 MB berlaku gabungan lintas entri ZIP.
func TestParseDMARCZipBombSharedBudget(t *testing.T) {
	pad := bytes.Repeat([]byte(" "), 13<<20)
	part1 := append(append([]byte(sampleDMARCXMLGoogle), pad...), []byte("\n")...)
	part2 := append(append([]byte(sampleDMARCXMLYahoo), pad...), []byte("\n")...)
	payload := makeZipPayload(t, map[string][]byte{
		"part1.xml": part1,
		"part2.xml": part2,
	})
	if len(payload) >= MaxDMARCCompressedBytes {
		t.Fatalf("arsip ZIP uji seharusnya < 5 MB, ukuran=%d", len(payload))
	}

	_, err := ParseDMARCReportBytes("shared-bomb.zip", payload)
	if err == nil {
		t.Fatal("seharusnya menolak ZIP dengan total dekompresi gabungan > 25 MB")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "batas maksimum") {
		t.Fatalf("pesan error harus menyebut batas maksimum, dapat: %v", err)
	}
}

// TestParseDMARCCompressedLimitAndValidation menguji batas input terkompresi, XML rusak, field wajib, XXE, dan batas record.
func TestParseDMARCCompressedLimitAndValidation(t *testing.T) {
	t.Run("input kosong", func(t *testing.T) {
		if _, err := ParseDMARCReportBytes("empty.xml", nil); err == nil {
			t.Fatal("seharusnya menolak input kosong")
		}
	})

	t.Run("input melebihi 5 MB", func(t *testing.T) {
		oversized := make([]byte, MaxDMARCCompressedBytes+1)
		_, err := ParseDMARCReportBytes("huge.xml.gz", oversized)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "batas maksimum") {
			t.Fatalf("seharusnya menolak input > 5 MB, dapat: %v", err)
		}
	})

	t.Run("XML rusak", func(t *testing.T) {
		_, err := ParseDMARCReportBytes("broken.xml", []byte("<feedback><report_metadata>"))
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "tidak valid") {
			t.Fatalf("seharusnya menolak XML rusak dengan pesan Bahasa Indonesia, dapat: %v", err)
		}
	})

	t.Run("tanpa report_id", func(t *testing.T) {
		xmlNoID := `<feedback><report_metadata><org_name>google.com</org_name></report_metadata></feedback>`
		_, err := ParseDMARCReportBytes("noid.xml", []byte(xmlNoID))
		if err == nil || !strings.Contains(err.Error(), "report_id") {
			t.Fatalf("seharusnya menolak laporan tanpa report_id, dapat: %v", err)
		}
	})

	t.Run("tanpa org_name", func(t *testing.T) {
		xmlNoOrg := `<feedback><report_metadata><report_id>abc</report_id></report_metadata></feedback>`
		_, err := ParseDMARCReportBytes("noorg.xml", []byte(xmlNoOrg))
		if err == nil || !strings.Contains(err.Error(), "org_name") {
			t.Fatalf("seharusnya menolak laporan tanpa org_name, dapat: %v", err)
		}
	})

	t.Run("entitas eksternal XXE ditolak", func(t *testing.T) {
		xxe := `<?xml version="1.0"?>
<!DOCTYPE feedback [<!ENTITY secret SYSTEM "file:///etc/passwd">]>
<feedback><report_metadata><org_name>&secret;</org_name><report_id>x1</report_id></report_metadata></feedback>`
		if _, err := ParseDMARCReportBytes("xxe.xml", []byte(xxe)); err == nil {
			t.Fatal("seharusnya menolak XML dengan entitas eksternal XXE")
		}
	})

	t.Run("record melebihi batas", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString(`<feedback><report_metadata><org_name>org</org_name><report_id>r1</report_id></report_metadata>`)
		for range MaxDMARCRecordsPerReport + 1 {
			sb.WriteString(`<record><row><source_ip>192.0.2.1</source_ip><count>1</count></row></record>`)
		}
		sb.WriteString(`</feedback>`)
		_, err := ParseDMARCReportBytes("many.xml", []byte(sb.String()))
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "batas maksimum") {
			t.Fatalf("seharusnya menolak laporan > %d record, dapat: %v", MaxDMARCRecordsPerReport, err)
		}
	})
}

// TestAggregateDMARCSummary memverifikasi total pesan, persentase lulus, tren harian, dan pengurutan sumber gagal.
func TestAggregateDMARCSummary(t *testing.T) {
	day1 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC).Unix()
	day2 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC).Unix()

	recs1, err := json.Marshal([]DMARCSourceRecord{
		{SourceIP: "198.51.100.1", HeaderFrom: "example.com", Count: 5, Disposition: "reject", Aligned: false, DKIMDomain: "bad.test"},
		{SourceIP: "203.0.113.10", HeaderFrom: "example.com", Count: 15, Disposition: "none", Aligned: true, SPFDomain: "example.com"},
	})
	if err != nil {
		t.Fatalf("gagal marshal records 1: %v", err)
	}
	recs2, err := json.Marshal([]DMARCSourceRecord{
		{SourceIP: "198.51.100.1", HeaderFrom: "example.com", Count: 3, Disposition: "quarantine", Aligned: false},
		{SourceIP: "192.0.2.88", HeaderFrom: "example.com", Count: 2, Disposition: "reject", Aligned: false},
	})
	if err != nil {
		t.Fatalf("gagal marshal records 2: %v", err)
	}

	reports := []store.DMARCReport{
		{OrgName: "google.com", EndTS: day2, TotalCount: 5, PassCount: 0, FailCount: 5, RecordsJSON: string(recs2)},
		{OrgName: "Google.com", EndTS: day1, TotalCount: 20, PassCount: 15, FailCount: 5, RecordsJSON: string(recs1)},
		{OrgName: "yahoo.com", EndTS: day2, TotalCount: 5, PassCount: 5, FailCount: 0, RecordsJSON: "tidak-valid-json"},
	}

	summary := AggregateDMARCSummary(reports)
	if summary.ReportCount != 3 || summary.TotalMessages != 30 || summary.PassCount != 20 || summary.FailCount != 10 {
		t.Fatalf("total ringkasan salah: %+v", summary)
	}
	if summary.UniqueOrgCount != 2 {
		t.Fatalf("diharapkan 2 organisasi unik, dapat %d", summary.UniqueOrgCount)
	}
	if summary.PassRate != 66.67 {
		t.Fatalf("diharapkan pass rate 66.67, dapat %.2f", summary.PassRate)
	}
	if len(summary.DailyTrend) != 2 {
		t.Fatalf("diharapkan 2 bucket harian, dapat %d", len(summary.DailyTrend))
	}
	if summary.DailyTrend[0].Date != "2026-12-18" || summary.DailyTrend[0].Pass != 15 || summary.DailyTrend[0].Fail != 5 {
		t.Fatalf("bucket hari pertama salah: %+v", summary.DailyTrend[0])
	}
	if summary.DailyTrend[1].Date != "2026-12-19" || summary.DailyTrend[1].Pass != 5 || summary.DailyTrend[1].Fail != 5 {
		t.Fatalf("bucket hari kedua salah: %+v", summary.DailyTrend[1])
	}
	if len(summary.TopSources) != 3 {
		t.Fatalf("diharapkan 3 sumber pengirim, dapat %d", len(summary.TopSources))
	}
	if summary.TopSources[0].SourceIP != "198.51.100.1" || summary.TopSources[0].FailCount != 8 || summary.TopSources[0].TotalCount != 8 {
		t.Fatalf("sumber gagal teratas salah: %+v", summary.TopSources[0])
	}
	if summary.TopSources[1].SourceIP != "192.0.2.88" || summary.TopSources[1].FailCount != 2 {
		t.Fatalf("sumber gagal kedua salah: %+v", summary.TopSources[1])
	}
	if summary.TopSources[2].SourceIP != "203.0.113.10" || summary.TopSources[2].PassCount != 15 {
		t.Fatalf("sumber ketiga salah: %+v", summary.TopSources[2])
	}
}

// fakeMailFetcher menyediakan implementasi tiruan MailAttachmentFetcher untuk menguji impor mailbox.
type fakeMailFetcher struct {
	listErr     error
	listLimit   int
	messages    map[uint32]*mail.Message
	attachments map[string][]byte
	streamErr   map[string]error
	streamCalls []string
	page        *mail.ListPage
}

func (f *fakeMailFetcher) ListMessages(_ context.Context, _ mail.Account, q mail.ListQuery) (*mail.ListPage, error) {
	f.listLimit = q.Limit
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.page, nil
}

func (f *fakeMailFetcher) GetMessage(_ context.Context, _ mail.Account, o mail.GetOptions) (*mail.Message, error) {
	msg, ok := f.messages[o.UID]
	if !ok {
		return nil, mail.ErrNotFound
	}
	return msg, nil
}

func (f *fakeMailFetcher) StreamAttachment(_ context.Context, _ mail.Account, _ string, uid uint32, partID string, write func(filename, contentType string, body io.Reader) error) error {
	key := fmt.Sprintf("%d:%s", uid, partID)
	f.streamCalls = append(f.streamCalls, key)
	if err, ok := f.streamErr[key]; ok {
		return err
	}
	data := f.attachments[key]
	return write("", "application/octet-stream", bytes.NewReader(data))
}

// TestImportDMARCFromMailbox memverifikasi filter ekstensi, batas limit, parsing valid, dan perhitungan skipped.
func TestImportDMARCFromMailbox(t *testing.T) {
	gzReport := makeGzipPayload(t, []byte(sampleDMARCXMLGoogle))
	fetcher := &fakeMailFetcher{
		page: &mail.ListPage{
			Items: []mail.Envelope{
				{UID: 1, HasAttachment: false},
				{UID: 2, HasAttachment: true},
				{UID: 3, HasAttachment: true},
			},
		},
		messages: map[uint32]*mail.Message{
			2: {
				Envelope: mail.Envelope{UID: 2, HasAttachment: true},
				Attachments: []mail.Attachment{
					{PartID: "0", Filename: "google.com!example.com.xml.gz"},
					{PartID: "1", Filename: "invoice.pdf"},
					{PartID: "2", Filename: "rusak.xml"},
				},
			},
			3: {
				Envelope: mail.Envelope{UID: 3, HasAttachment: true},
				Attachments: []mail.Attachment{
					{PartID: "0", Filename: "gagal-unduh.zip"},
					{PartID: "1", Filename: "terlalu-besar.xml.gz", Size: MaxDMARCCompressedBytes + 1},
				},
			},
		},
		attachments: map[string][]byte{
			"2:0": gzReport,
			"2:2": []byte("<xml><rusak"),
		},
		streamErr: map[string]error{
			"3:0": errors.New("stream putus"),
		},
	}

	parsed, skipped, err := ImportDMARCFromMailbox(context.Background(), fetcher, mail.Account{Email: "dmarc@example.com"}, 500)
	if err != nil {
		t.Fatalf("ImportDMARCFromMailbox gagal: %v", err)
	}
	if fetcher.listLimit != maxDMARCMailboxLimit {
		t.Fatalf("limit seharusnya dibatasi %d, dapat %d", maxDMARCMailboxLimit, fetcher.listLimit)
	}
	if len(parsed) != 1 || parsed[0].OrgName != "google.com" {
		t.Fatalf("hasil parse mailbox tidak sesuai: %+v", parsed)
	}
	if skipped != 3 {
		t.Fatalf("diharapkan 3 lampiran dilewati (rusak.xml, gagal-unduh.zip & terlalu-besar.xml.gz), dapat %d", skipped)
	}
	for _, call := range fetcher.streamCalls {
		if call == "3:1" {
			t.Fatal("StreamAttachment tidak boleh dipanggil untuk lampiran dengan att.Size > MaxDMARCCompressedBytes")
		}
	}

	if _, _, err := ImportDMARCFromMailbox(context.Background(), nil, mail.Account{}, 10); err == nil {
		t.Fatal("seharusnya menolak fetcher nil")
	}
}

// TestDMARCCountOverflowProtection memastikan jumlah <count> sangat besar tidak pernah wrap menjadi negatif.
func TestDMARCCountOverflowProtection(t *testing.T) {
	maxStr := strconv.Itoa(math.MaxInt)

	t.Run("parser menolak overflow total count", func(t *testing.T) {
		xmlOverflow := fmt.Sprintf(`<feedback>
  <report_metadata><org_name>google.com</org_name><report_id>ovf-1</report_id></report_metadata>
  <policy_published><domain>example.com</domain><p>reject</p></policy_published>
  <record><row><source_ip>192.0.2.1</source_ip><count>%s</count><policy_evaluated><dkim>pass</dkim><spf>fail</spf></policy_evaluated></row></record>
  <record><row><source_ip>192.0.2.2</source_ip><count>%s</count><policy_evaluated><dkim>pass</dkim><spf>fail</spf></policy_evaluated></row></record>
</feedback>`, maxStr, maxStr)

		_, err := ParseDMARCReportBytes("overflow.xml", []byte(xmlOverflow))
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "batas integer maksimum") {
			t.Fatalf("seharusnya mengembalikan error overflow Bahasa Indonesia, dapat: %v", err)
		}
	})

	t.Run("agregasi menahan nilai di math.MaxInt tanpa negatif", func(t *testing.T) {
		day := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC).Unix()
		recs, err := json.Marshal([]DMARCSourceRecord{
			{SourceIP: "203.0.113.10", HeaderFrom: "example.com", Count: math.MaxInt, Aligned: true},
		})
		if err != nil {
			t.Fatalf("gagal marshal records overflow: %v", err)
		}
		reports := []store.DMARCReport{
			{OrgName: "google.com", EndTS: day, TotalCount: math.MaxInt, PassCount: math.MaxInt, FailCount: 0, RecordsJSON: string(recs)},
			{OrgName: "yahoo.com", EndTS: day, TotalCount: math.MaxInt, PassCount: math.MaxInt, FailCount: 0, RecordsJSON: string(recs)},
		}

		summary := AggregateDMARCSummary(reports)
		if summary.TotalMessages != math.MaxInt || summary.PassCount != math.MaxInt || summary.FailCount != 0 {
			t.Fatalf("agregasi total seharusnya jenuh di math.MaxInt tanpa negatif: %+v", summary)
		}
		if summary.PassRate != 100 {
			t.Fatalf("diharapkan pass rate 100, dapat %.2f", summary.PassRate)
		}
		if len(summary.DailyTrend) != 1 || summary.DailyTrend[0].Total != math.MaxInt || summary.DailyTrend[0].Pass != math.MaxInt {
			t.Fatalf("bucket harian tidak boleh negatif: %+v", summary.DailyTrend)
		}
		if len(summary.TopSources) != 1 || summary.TopSources[0].TotalCount != math.MaxInt || summary.TopSources[0].PassCount != math.MaxInt {
			t.Fatalf("sumber teratas tidak boleh negatif: %+v", summary.TopSources)
		}
	})
}
