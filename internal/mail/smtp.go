package mail

import (
	"context"
	"fmt"
	"net"
	"net/smtp"
	"time"
)

// openSMTP membuka sesi submission: EHLO → STARTTLS (bila diminta) → AUTH PLAIN (bila diiklankan server)
func openSMTP(ctx context.Context, d *net.Dialer, helo string, a Account) (*smtp.Client, error) {
	nc, err := dialRaw(ctx, d, a.SMTP)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = nc.SetDeadline(deadline)
	}
	c, err := smtp.NewClient(nc, a.SMTP.Host)
	if err != nil {
		_ = nc.Close()
		return nil, fmt.Errorf("%w: greeting SMTP gagal: %v", ErrUnavailable, err)
	}
	fail := func(e error) (*smtp.Client, error) {
		_ = c.Close()
		return nil, e
	}
	if err := c.Hello(helo); err != nil {
		return fail(fmt.Errorf("%w: EHLO ditolak: %v", ErrUnavailable, err))
	}
	if a.SMTP.Security == SecurityStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fail(fmt.Errorf("%w: server SMTP tidak mendukung STARTTLS", ErrUnavailable))
		}
		if err := c.StartTLS(tlsConfig(a.SMTP.Host)); err != nil {
			return fail(fmt.Errorf("%w: STARTTLS SMTP gagal: %v", ErrUnavailable, err))
		}
	}
	if ok, _ := c.Extension("AUTH"); ok {
		// PlainAuth net/smtp menolak kanal tanpa TLS kecuali localhost — selaras dengan ValidateEndpoint
		if err := c.Auth(smtp.PlainAuth("", a.Username, a.Password, a.SMTP.Host)); err != nil {
			return fail(fmt.Errorf("%w: %v", ErrAuthFailed, err))
		}
	}
	return c, nil
}

// sendSMTP mengirim raw email ke seluruh penerima dalam satu transaksi
func sendSMTP(ctx context.Context, d *net.Dialer, helo string, a Account, from string, rcpts []string, raw []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	c, err := openSMTP(ctx, d, helo, a)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("%w: pengirim ditolak server: %v", ErrInvalid, err)
	}
	for _, r := range rcpts {
		if err := c.Rcpt(r); err != nil {
			return fmt.Errorf("%w: penerima %s ditolak: %v", ErrInvalid, r, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("%w: DATA ditolak: %v", ErrUnavailable, err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return fmt.Errorf("%w: gagal mengirim isi pesan: %v", ErrUnavailable, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("%w: server menolak pesan: %v", ErrUnavailable, err)
	}
	_ = c.Quit() // pesan sudah diterima server pada titik ini; kegagalan QUIT diabaikan
	return nil
}
