// SPDX-License-Identifier: MIT

package auth

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/config"
)

func TestSMTPMailerDisabled(t *testing.T) {
	m := NewSMTPMailer(config.SMTPConfig{})
	if m.Enabled() {
		t.Fatal("expected mailer disabled")
	}
	if err := m.SendTestEmail("user@example.com"); err != ErrSMTPNotConfigured {
		t.Fatalf("expected ErrSMTPNotConfigured, got %v", err)
	}
}

func TestSMTPMailerRejectsHeaderInjection(t *testing.T) {
	m := NewSMTPMailer(config.SMTPConfig{Host: "127.0.0.1", Port: 2525, From: "noreply@example.com", TLS: "none"})
	if err := m.Send("user@example.com", "Hello\r\nBcc: evil@example.com", "body"); err == nil {
		t.Fatal("expected error for CRLF in subject")
	}
}

func TestSMTPMailerSendPlainLocalServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		w("220 localhost ESMTP")
		var buf strings.Builder
		data := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			s := strings.TrimRight(line, "\r\n")
			if data {
				if s == "." {
					data = false
					w("250 OK")
				} else {
					buf.WriteString(s + "\n")
				}
				continue
			}
			u := strings.ToUpper(s)
			switch {
			case strings.HasPrefix(u, "EHLO"), strings.HasPrefix(u, "HELO"):
				w("250-localhost")
				w("250 OK")
			case u == "DATA":
				data = true
				w("354 Start")
			case u == "QUIT":
				w("221 Bye")
				got <- buf.String()
				return
			default:
				w("250 OK")
			}
		}
	}()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for _, c := range portStr {
		port = port*10 + int(c-'0')
	}
	m := NewSMTPMailer(config.SMTPConfig{Host: host, Port: port, From: "LocalAI <noreply@example.com>", TLS: "none"})
	if err := m.SendPasswordResetEmail("alice@example.com", "https://example.com"); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		if !strings.Contains(msg, "To: alice@example.com") || !strings.Contains(msg, "example.com") {
			t.Fatalf("unexpected msg: %s", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}
}
