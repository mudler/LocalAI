// SPDX-License-Identifier: MIT

package auth

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/config"
)

var ErrSMTPNotConfigured = errors.New("SMTP is not configured")

// smtpTimeout bounds the whole SMTP exchange. net/smtp sets no deadlines, so a
// server that accepts the connection and then stalls would hold the sender
// forever.
const smtpTimeout = time.Minute

type SMTPMailer struct {
	cfg config.SMTPConfig
}

func NewSMTPMailer(cfg config.SMTPConfig) *SMTPMailer {
	return &SMTPMailer{cfg: cfg}
}

func (m *SMTPMailer) Enabled() bool {
	return m != nil && m.cfg.Enabled()
}

func (m *SMTPMailer) Send(to, subject, body string) error {
	if !m.Enabled() {
		return ErrSMTPNotConfigured
	}
	toAddr, err := mail.ParseAddress(strings.TrimSpace(to))
	if err != nil {
		return fmt.Errorf("invalid recipient address: %w", err)
	}
	fromAddr, err := mail.ParseAddress(strings.TrimSpace(m.cfg.From))
	if err != nil {
		return fmt.Errorf("invalid sender address: %w", err)
	}
	if strings.ContainsAny(subject, "\r\n") {
		return errors.New("email subject must not contain newline characters")
	}

	host := strings.TrimSpace(m.cfg.Host)
	port := m.cfg.Port
	if port <= 0 {
		port = 587
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	tlsMode := strings.ToLower(strings.TrimSpace(m.cfg.TLS))
	if tlsMode == "" {
		tlsMode = "starttls"
	}

	var client *smtp.Client
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	switch tlsMode {
	case "tls", "smtps":
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err != nil {
			return fmt.Errorf("smtp tls dial failed: %w", err)
		}
		_ = conn.SetDeadline(time.Now().Add(smtpTimeout))
		client, err = smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("smtp client init failed: %w", err)
		}
	case "starttls", "none", "plain":
		conn, err := dialer.Dial("tcp", addr)
		if err != nil {
			return fmt.Errorf("smtp dial failed: %w", err)
		}
		_ = conn.SetDeadline(time.Now().Add(smtpTimeout))
		client, err = smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("smtp client init failed: %w", err)
		}
		if tlsMode == "starttls" {
			if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				_ = client.Close()
				return fmt.Errorf("smtp starttls failed: %w", err)
			}
		}
	default:
		return fmt.Errorf("unsupported SMTP TLS mode %q (expected starttls, tls, or none)", m.cfg.TLS)
	}
	defer func() { _ = client.Close() }()

	if strings.TrimSpace(m.cfg.User) != "" {
		auth := smtp.PlainAuth("", m.cfg.User, m.cfg.Password, host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth failed: %w", err)
		}
	}
	if err := client.Mail(fromAddr.Address); err != nil {
		return fmt.Errorf("smtp MAIL FROM failed: %w", err)
	}
	if err := client.Rcpt(toAddr.Address); err != nil {
		return fmt.Errorf("smtp RCPT TO failed: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA failed: %w", err)
	}
	msg := buildRFC5322Message(fromAddr.String(), toAddr.Address, subject, body)
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write failed: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data failed: %w", err)
	}
	return client.Quit()
}

func buildRFC5322Message(from, to, subject, body string) string {
	nb := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	var b strings.Builder
	b.WriteString("From: " + from + "\r\nTo: " + to + "\r\nSubject: " + subject + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + nb)
	if !strings.HasSuffix(nb, "\r\n") {
		b.WriteString("\r\n")
	}
	return b.String()
}

func (m *SMTPMailer) SendPasswordResetEmail(to, resetURL string) error {
	return m.Send(to, "Reset your LocalAI password",
		fmt.Sprintf("Hello,\n\nA password reset was requested for your LocalAI account.\n\nOpen the link below to set a new password (valid for 1 hour):\n%s\n\nIf you did not request this reset, you can safely ignore this email.\n", resetURL))
}

func (m *SMTPMailer) SendInviteEmail(to, inviteURL string, expiresAt time.Time) error {
	return m.Send(to, "You have been invited to LocalAI",
		fmt.Sprintf("Hello,\n\nYou have been invited to create an account on LocalAI.\n\nComplete your registration using the link below (expires %s):\n%s\n", expiresAt.UTC().Format(time.RFC1123), inviteURL))
}

func (m *SMTPMailer) SendTestEmail(to string) error {
	return m.Send(to, "LocalAI SMTP configuration test", "Hello,\n\nYour LocalAI outbound SMTP configuration is working properly.\n")
}
