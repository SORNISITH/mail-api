package mailapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func fakeSMTP(t *testing.T, extension string) (int, chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		say := func(s string) { io.WriteString(conn, s+"\r\n") }
		say("220 test")
		var session strings.Builder
		defer func() { got <- session.String() }()
		for data := false; ; {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			session.WriteString(line)
			switch {
			case data && line == ".\r\n":
				data = false
				say("250 ok")
			case data:
			case strings.HasPrefix(line, "EHLO"):
				say("250-test")
				say("250 " + extension)
			case strings.HasPrefix(line, "DATA"):
				data = true
				say("354 go")
			case strings.HasPrefix(line, "QUIT"):
				return
			default:
				say("250 ok")
			}
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, got
}

func TestSend(t *testing.T) {
	port, got := fakeSMTP(t, "8BITMIME")
	m := New(Config{Host: "127.0.0.1", Port: port, From: "My app <app@example.com>"})
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	text := "Hello\n.\nសួស្តី"
	err := m.Send(context.Background(), Message{To: "user@example.com", Subject: "Hi ✓\r\nBcc: evil@example.com", Text: text, HTML: "<p>Hello</p>"})
	if err != nil {
		t.Fatal(err)
	}
	session := <-got
	if !strings.HasPrefix(session, "EHLO example.com\r\n") {
		t.Fatal(session)
	}
	if !strings.Contains(session, "RCPT TO:<user@example.com>") || strings.Count(session, "RCPT") != 1 {
		t.Fatal(session)
	}
	_, data, _ := strings.Cut(strings.ReplaceAll(session, "\r\n..", "\r\n."), "DATA\r\n")
	message, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if message.Header.Get("Bcc") != "" {
		t.Fatal("the subject added a header")
	}
	if subject, _ := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject")); !strings.HasPrefix(subject, "Hi ✓") {
		t.Fatalf("subject = %q", subject)
	}
	_, params, _ := mime.ParseMediaType(message.Header.Get("Content-Type"))
	parts := multipart.NewReader(message.Body, params["boundary"])
	for _, want := range []string{text, "<p>Hello</p>"} {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(part)
		if strings.ReplaceAll(string(body), "\r\n", "\n") != want {
			t.Fatalf("part = %q, want %q", body, want)
		}
	}
}

func TestFiles(t *testing.T) {
	from, to := &mail.Address{Address: "app@example.com"}, &mail.Address{Address: "user@example.com"}
	data := bytes.Repeat([]byte("invoice \x00\xff"), 100)
	body, err := build(from, to, Message{Text: "Hello", HTML: "<p>Hello</p>", Files: []File{{Name: "វិក្កយបត្រ\r\nBcc: x.pdf", Data: data}}})
	if err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_, params, _ := mime.ParseMediaType(message.Header.Get("Content-Type"))
	parts := multipart.NewReader(message.Body, params["boundary"])
	text, err := parts.NextPart()
	if err != nil || !strings.HasPrefix(text.Header.Get("Content-Type"), "multipart/alternative") {
		t.Fatal(text, err)
	}
	if inner, _ := io.ReadAll(text); !strings.Contains(string(inner), "<p>Hello</p>") {
		t.Error("the text is gone: ", string(inner))
	}
	file, err := parts.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(encoded), "\r\n") {
		if len(line) > 76 {
			t.Error("long line: ", len(line))
		}
	}
	got, err := base64.StdEncoding.DecodeString(string(encoded)) // skips line breaks
	if err != nil || !bytes.Equal(got, data) || file.Header.Get("Content-Type") != "application/pdf" || file.Header.Get("Bcc") != "" || !strings.HasPrefix(file.FileName(), "វិក្កយបត្រ") {
		t.Error(err, len(got), file.Header)
	}
	if _, err := build(from, to, Message{Text: "x", Files: []File{{Name: "a", Type: "a\r\nBcc: x"}}}); err == nil {
		t.Error("accepted a wrong type")
	}
}

func TestPasswordNeedsTLS(t *testing.T) {
	port, got := fakeSMTP(t, "AUTH PLAIN")
	m := New(Config{Host: "127.0.0.1", Port: port, From: "app@example.com", Username: "u", Password: "secret", Timeout: 2 * time.Second})
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	err := m.Send(context.Background(), Message{To: "user@example.com", Text: "x"})
	if err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(<-got, "AUTH") {
		t.Fatal("password sent without TLS")
	}
}

func TestBadSettings(t *testing.T) {
	if New(Config{}).Init() == nil {
		t.Fatal("empty Config works")
	}
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_FROM", "app@example.com")
	t.Setenv("SMTP_PORT", "abc")
	if New(ConfigFromEnv()).Init() == nil {
		t.Fatal("wrong SMTP_PORT works")
	}
	m := New(Config{Sender: LogSender{}})
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	for _, message := range []Message{{To: "a@example.com, b@example.com", Text: "x"}, {To: "user@example.com"}} {
		if m.Send(context.Background(), message) == nil {
			t.Fatalf("%+v was sent", message)
		}
	}
	if err := m.Send(context.Background(), Message{To: "user@example.com", Text: "x"}); err != nil {
		t.Fatal(err)
	}
}
