# mail-api: Send emails from a Go app

**[Example](https://sornisith.github.io/example/mail-api)**

Sends text and HTML emails through any SMTP server. You can plug in your own sender, and there is one for development that only writes to the log.

## Configuration

```go
mail := mailapi.New(mailapi.ConfigFromEnv()) // SMTP_HOST SMTP_PORT SMTP_USERNAME SMTP_PASSWORD SMTP_FROM
if err := mail.Init(); err != nil {
	log.Fatal(err)
}
err := mail.Send(ctx, mailapi.Message{
	To: "user@example.com", Subject: "Welcome", Text: "Hello", HTML: "<p>Hello</p>",
})
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `Host` | `string` | required without `Sender` |
| `Port` | `int` | `587`; `465` uses TLS from the start |
| `Username` | `string` | `""` |
| `Password` | `string` | `""`; never sent without TLS |
| `From` | `string` | required without `Sender`: `"My app <app@example.com>"` |
| `Timeout` | `time.Duration` | `15s` |
| `Sender` | `mailapi.Sender` | SMTP; `mailapi.LogSender{}` for development |

## Custom

```go
type MySender struct{}

func (MySender) Send(ctx context.Context, message mailapi.Message) error {
	return callMyProvider(message.To, message.Subject, message.HTML)
}

mail := mailapi.New(mailapi.Config{Sender: MySender{}})
```

In the background, tries again after an error, with [`job-api`](https://github.com/SORNISITH/job-api):

```go
jobs.Handle("mail", func(ctx context.Context, data []byte) error {
	var message mailapi.Message
	if err := json.Unmarshal(data, &message); err != nil {
		return err
	}
	return mail.Send(ctx, message)
})
err := jobs.Add(ctx, "mail", mailapi.Message{To: "user@example.com", Subject: "Welcome", Text: "Hello"})
```

With files:

```go
err := mail.Send(ctx, mailapi.Message{
	To: "user@example.com", Subject: "Your invoice", Text: "Thank you",
	Files: []mailapi.File{{Name: "invoice.pdf", Data: pdf}},
})
```

## API

- `mailapi.New(config Config) *Module`
- `mailapi.ConfigFromEnv() Config`
- `(m *Module) Init() error`
- `(m *Module) Send(ctx context.Context, message Message) error`
- `mailapi.Sender` interface: `Send(ctx, message) error`
- `mailapi.LogSender`
- `mailapi.File{Name, Type, Data}`

## Limits

- One receiver for each message. Files: most email servers refuse more than about 20 MB.
- `LogSender` writes the full text to the log: development only.
- Escape user text in `HTML`: use `html/template`.
