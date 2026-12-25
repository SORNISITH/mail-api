// Package mailapi:
//
//	mail := mailapi.New(mailapi.ConfigFromEnv())
//	err := mail.Init()
//	err = mail.Send(ctx, mailapi.Message{To: "user@example.com", Subject: "Welcome", Text: "Hello"})
//
// Custom: Config{Sender: mySender}
package mailapi

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Message [Public]: one email to one person.
type Message struct {
	To      string // "user@example.com"
	Subject string // "Welcome"
	Text    string // "Hello"
	HTML    string // "<p>Hello</p>" (optional)
	Files   []File // []mailapi.File{{Name: "invoice.pdf", Data: pdf}} (optional)
}

// File [Public]: a file in an email.
type File struct {
	Name string // "invoice.pdf"
	Type string // "application/pdf", from the name (default)
	Data []byte
}

// Sender [Interface]: sends one email.
type Sender interface {
	Send(ctx context.Context, message Message) error
}

// Config [Public]: SMTP settings, or your own Sender.
type Config struct {
	Host     string        // "smtp.example.com"
	Port     int           // 587 (default), 465 uses TLS from the start
	Username string        // "user"
	Password string        // "secret"
	From     string        // "My app <app@example.com>"
	Timeout  time.Duration // 15 * time.Second (default)
	Sender   Sender        // mailapi.LogSender{} for development
	envErr   error         // bad variables, returned by Init
}

// Module [Public]: sends emails.
type Module struct {
	config Config
	from   *mail.Address
}

var _ Sender = (*Module)(nil)

// ConfigFromEnv [Public]: reads SMTP_HOST, SMTP_PORT, SMTP_USERNAME, SMTP_PASSWORD and SMTP_FROM.
func ConfigFromEnv() Config {
	env := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	config := Config{Host: env("SMTP_HOST"), Username: env("SMTP_USERNAME"), Password: os.Getenv("SMTP_PASSWORD"), From: env("SMTP_FROM")}
	if raw := env("SMTP_PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			config.envErr = fmt.Errorf("mail-api: SMTP_PORT must be 1 to 65535, not %q", raw)
		}
		config.Port = port
	}
	return config
}

// New [Public]: creates the module.
func New(config Config) *Module {
	if config.Port == 0 {
		config.Port = 587
	}
	if config.Timeout <= 0 {
		config.Timeout = 15 * time.Second
	}
	return &Module{config: config}
}

// Init [Public]: checks the settings, does not connect.
func (m *Module) Init() error {
	if m.config.Sender != nil {
		return nil
	}
	if m.config.envErr != nil {
		return m.config.envErr
	}
	if m.config.Host == "" || m.config.From == "" {
		return errors.New("mail-api: Host and From are required, or set Sender")
	}
	from, err := mail.ParseAddress(m.config.From)
	if err != nil {
		return fmt.Errorf("mail-api: From: %w", err)
	}
	m.from = from
	return nil
}

// Send [Public]: checks the message and sends it.
func (m *Module) Send(ctx context.Context, message Message) error {
	to, err := mail.ParseAddress(message.To)
	if err != nil {
		return fmt.Errorf("mail-api: To: %w", err)
	}
	if message.Text == "" && message.HTML == "" {
		return errors.New("mail-api: Text or HTML is required")
	}
	if m.config.Sender != nil {
		return m.config.Sender.Send(ctx, message)
	}
	if m.from == nil {
		return errors.New("mail-api: call Init first")
	}
	body, err := build(m.from, to, message)
	if err != nil {
		return err
	}
	if err := m.deliver(ctx, to.Address, body); err != nil {
		return fmt.Errorf("mail-api: %w", err)
	}
	return nil
}

// build [Private]: writes the headers and the encoded text and HTML parts.
func build(from, to *mail.Address, message Message) ([]byte, error) {
	var out bytes.Buffer
	domain := from.Address[strings.LastIndex(from.Address, "@")+1:]
	parts := multipart.NewWriter(&out)
	// Encoding the subject also removes line breaks, so it cannot add headers.
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\n",
		from, to, mime.QEncoding.Encode("utf-8", message.Subject), time.Now().Format(time.RFC1123Z), rand.Text(), domain)
	kind := "multipart/alternative; boundary=" + parts.Boundary()
	var all *multipart.Writer
	if len(message.Files) == 0 {
		fmt.Fprintf(&out, "Content-Type: %s\r\n\r\n", kind)
	} else {
		all = multipart.NewWriter(&out)
		fmt.Fprintf(&out, "Content-Type: multipart/mixed; boundary=%s\r\n\r\n", all.Boundary())
		if _, err := all.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}}); err != nil {
			return nil, err
		}
	}
	for _, part := range []struct{ kind, body string }{{"text/plain", message.Text}, {"text/html", message.HTML}} {
		if part.body == "" {
			continue
		}
		w, err := parts.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.kind + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		encoder := quotedprintable.NewWriter(w)
		if _, err := encoder.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err := encoder.Close(); err != nil {
			return nil, err
		}
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	if all == nil {
		return out.Bytes(), nil
	}
	for _, file := range message.Files {
		if err := attach(all, file); err != nil {
			return nil, err
		}
	}
	err := all.Close()
	return out.Bytes(), err
}

// attach [Private]: writes one file.
func attach(parts *multipart.Writer, file File) error {
	kind := cmp.Or(file.Type, mime.TypeByExtension(filepath.Ext(file.Name)), "application/octet-stream")
	kind, params, err := mime.ParseMediaType(kind)
	if err != nil || file.Name == "" {
		return fmt.Errorf("mail-api: file %q needs a Name and a Type like application/pdf", file.Name)
	}
	w, err := parts.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {mime.FormatMediaType(kind, params)},
		"Content-Transfer-Encoding": {"base64"},
		"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": file.Name})},
	})
	if err != nil {
		return err
	}
	text := base64.StdEncoding.EncodeToString(file.Data)
	for len(text) > 0 { // an email line has 76 letters
		n, end := min(76, len(text)), ""
		if n < len(text) {
			end = "\r\n"
		}
		if _, err := io.WriteString(w, text[:n]+end); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

// deliver [Private]: sends the message to the SMTP server.
func (m *Module) deliver(ctx context.Context, to string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, m.config.Timeout)
	defer cancel()
	address := net.JoinHostPort(m.config.Host, strconv.Itoa(m.config.Port))
	secure := &tls.Config{ServerName: m.config.Host, MinVersion: tls.VersionTLS12}
	implicit := m.config.Port == 465
	var conn net.Conn
	var err error
	if implicit {
		conn, err = (&tls.Dialer{Config: secure}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, m.config.Host)
	if err != nil {
		return err
	}
	if err := client.Hello(m.from.Address[strings.LastIndex(m.from.Address, "@")+1:]); err != nil {
		return err
	}
	if ok, _ := client.Extension("STARTTLS"); ok && !implicit {
		if err := client.StartTLS(secure); err != nil {
			return err
		}
	}
	if m.config.Username != "" {
		if _, ok := client.TLSConnectionState(); !ok {
			return errors.New("the server has no TLS, the password was not sent")
		}
		if err := client.Auth(smtp.PlainAuth("", m.config.Username, m.config.Password, m.config.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(m.from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	// The server has the message now, an error here must not send it twice.
	_ = client.Quit()
	return nil
}

// LogSender [Public]: writes emails to the log, for development only.
type LogSender struct{}

// Send [Public]: logs the message, sends nothing.
func (LogSender) Send(_ context.Context, message Message) error {
	slog.Info("mail-api: not sent, only logged", "to", message.To, "subject", message.Subject, "text", message.Text)
	return nil
}
