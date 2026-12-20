package mailserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// Batas jumlah baris log email yang diperbolehkan pada pembacaan journalctl maupun mail.log
	minMailLogLines = 20
	maxMailLogLines = 500
	// Lokasi default berkas log email Debian/Ubuntu untuk fallback ketika journalctl gagal
	defaultMailLogPath = "/var/log/mail.log"
	// Ukuran chunk pembacaan mundur saat melakukan tail berkas log besar
	tailChunkBytes = 32 * 1024
)

type postqueueRecipient struct {
	Address     string `json:"address"`
	DelayReason string `json:"delay_reason"`
}

type postqueueEntry struct {
	QueueName   string               `json:"queue_name"`
	QueueID     string               `json:"queue_id"`
	ArrivalTime int64                `json:"arrival_time"`
	MessageSize int64                `json:"message_size"`
	Sender      string               `json:"sender"`
	Recipients  []postqueueRecipient `json:"recipients"`
}

// resolveQueueRunner menyiapkan CommandRunner serta menolak pemanggilan nyata pada host non-Linux bila tidak ada runner mock.
func resolveQueueRunner(runner CommandRunner) (CommandRunner, bool) {
	if runner != nil {
		return runner, true
	}
	if runtime.GOOS != "linux" {
		return nil, false
	}
	return ExecCommandRunner{}, true
}

// ListQueue membaca antrean Postfix melalui `postqueue -j` dan mengurai baris JSON newline-delimited.
func ListQueue(ctx context.Context, runner CommandRunner) ([]QueueItem, error) {
	r, ok := resolveQueueRunner(runner)
	if !ok {
		return []QueueItem{}, nil
	}

	out, err := r.Run(ctx, "postqueue", "-j")
	if err != nil {
		trimmed := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(trimmed), "mail queue is empty") {
			return []QueueItem{}, nil
		}
		if errors.Is(err, exec.ErrNotFound) {
			return []QueueItem{}, nil
		}
		if trimmed != "" {
			return nil, fmt.Errorf("gagal membaca antrean Postfix: %s: %w", trimmed, err)
		}
		return nil, fmt.Errorf("gagal membaca antrean Postfix: %w", err)
	}

	items := []QueueItem{}
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.EqualFold(line, "Mail queue is empty") {
			continue
		}
		// Abaikan baris peringatan stderr Postfix (mis. "postqueue: warning: ... overriding earlier entry") yang bercampur di CombinedOutput.
		if !strings.HasPrefix(line, "{") {
			continue
		}

		var entry postqueueEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("gagal mengurai keluaran JSON postqueue: %w", err)
		}

		recipients := make([]string, 0, len(entry.Recipients))
		seenReason := make(map[string]struct{})
		reasons := make([]string, 0, 1)
		for _, rec := range entry.Recipients {
			if addr := strings.TrimSpace(rec.Address); addr != "" {
				recipients = append(recipients, addr)
			}
			if reason := strings.TrimSpace(rec.DelayReason); reason != "" {
				if _, dup := seenReason[reason]; !dup {
					seenReason[reason] = struct{}{}
					reasons = append(reasons, reason)
				}
			}
		}

		arrival := ""
		if entry.ArrivalTime > 0 {
			arrival = time.Unix(entry.ArrivalTime, 0).UTC().Format(time.RFC3339)
		}

		items = append(items, QueueItem{
			QueueID:     entry.QueueID,
			ArrivalTime: arrival,
			MessageSize: entry.MessageSize,
			Sender:      entry.Sender,
			Recipients:  recipients,
			QueueName:   entry.QueueName,
			DelayReason: strings.Join(reasons, "; "),
		})
	}

	return items, nil
}

// FlushQueue memaksa Postfix mencoba ulang pengiriman seluruh pesan di antrean (`postqueue -f`).
func FlushQueue(ctx context.Context, runner CommandRunner) error {
	r, ok := resolveQueueRunner(runner)
	if !ok {
		return errors.New("pengelolaan antrean Postfix hanya tersedia pada server Linux")
	}

	if out, err := r.Run(ctx, "postqueue", "-f"); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("gagal menjalankan flush antrean Postfix: %s: %w", msg, err)
		}
		return fmt.Errorf("gagal menjalankan flush antrean Postfix: %w", err)
	}
	return nil
}

// DeleteQueueItem memvalidasi queueID secara ketat lalu menghapus pesan tersebut dengan `postsuper -d <queueID>`.
func DeleteQueueItem(ctx context.Context, runner CommandRunner, queueID string) error {
	if err := ValidateQueueID(queueID); err != nil {
		return err
	}

	r, ok := resolveQueueRunner(runner)
	if !ok {
		return errors.New("pengelolaan antrean Postfix hanya tersedia pada server Linux")
	}

	if out, err := r.Run(ctx, "postsuper", "-d", queueID); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("gagal menghapus pesan antrean %s: %s: %w", queueID, msg, err)
		}
		return fmt.Errorf("gagal menghapus pesan antrean %s: %w", queueID, err)
	}
	return nil
}

// DeleteAllQueue menghapus seluruh pesan dalam antrean Postfix (`postsuper -d ALL`).
func DeleteAllQueue(ctx context.Context, runner CommandRunner) error {
	r, ok := resolveQueueRunner(runner)
	if !ok {
		return errors.New("pengelolaan antrean Postfix hanya tersedia pada server Linux")
	}

	if out, err := r.Run(ctx, "postsuper", "-d", "ALL"); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("gagal mengosongkan antrean Postfix: %s: %w", msg, err)
		}
		return fmt.Errorf("gagal mengosongkan antrean Postfix: %w", err)
	}
	return nil
}

// clampMailLogLines membatasi jumlah baris log ke rentang aman 20..500.
func clampMailLogLines(lines int) int {
	if lines < minMailLogLines {
		return minMailLogLines
	}
	if lines > maxMailLogLines {
		return maxMailLogLines
	}
	return lines
}

// splitNonEmptyLines membagi teks log per baris dengan mempertahankan urutan kronologis tanpa baris kosong di ujung.
func splitNonEmptyLines(raw string) []string {
	parts := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		line := strings.TrimRight(p, "\r")
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// tailFileLines membaca maksimum n baris terakhir dari berkas log dengan membaca mundur per blok agar hemat memori.
func tailFileLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	if size == 0 {
		return []string{}, nil
	}

	var buf []byte
	offset := size
	newlineCount := 0

	for offset > 0 && newlineCount <= n {
		readSize := int64(tailChunkBytes)
		if offset < readSize {
			readSize = offset
		}
		offset -= readSize

		chunk := make([]byte, readSize)
		if _, err := f.ReadAt(chunk, offset); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		newlineCount += bytes.Count(chunk, []byte{'\n'})
		buf = append(chunk, buf...)
	}

	lines := splitNonEmptyLines(string(buf))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

// ReadMailLogs membaca log terbaru dari Postfix, Dovecot, dan Rspamd via journalctl dengan fallback ke /var/log/mail.log.
func ReadMailLogs(ctx context.Context, runner CommandRunner, lines int) ([]string, error) {
	return readMailLogsWithPath(ctx, runner, lines, defaultMailLogPath)
}

// readMailLogsWithPath memungkinkan pengujian fallback berkas log memakai berkas sementara di t.TempDir().
func readMailLogsWithPath(ctx context.Context, runner CommandRunner, lines int, logPath string) ([]string, error) {
	clamped := clampMailLogLines(lines)
	r, ok := resolveQueueRunner(runner)
	if ok {
		// Sertakan postfix@- (unit instance nyata di Debian/Ubuntu) di samping postfix agar log smtp/qmgr/submission ikut terbaca.
		out, err := r.Run(ctx, "journalctl", "-u", "postfix", "-u", "postfix@-", "-u", "dovecot", "-u", "rspamd", "-n", strconv.Itoa(clamped), "--no-pager")
		if err == nil {
			parsed := splitNonEmptyLines(string(out))
			if len(parsed) > 0 {
				if len(parsed) > clamped {
					parsed = parsed[len(parsed)-clamped:]
				}
				return parsed, nil
			}
		}
	}

	if logPath != "" {
		tail, err := tailFileLines(logPath, clamped)
		if err == nil {
			return tail, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("gagal membaca berkas log email %s: %w", logPath, err)
	}
	return []string{}, nil
}
