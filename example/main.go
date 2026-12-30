// Demo of mail-api: go run ./example, then open http://127.0.0.1:8154
package main

import (
	"context"
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"sync"

	mailapi "github.com/SORNISITH/mail-api"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// outbox [Private]: a fake Sender that keeps messages in memory.
type outbox struct {
	mu   sync.Mutex
	sent []mailapi.Message
}

// Send [Public]: stores one message, never uses the network.
func (o *outbox) Send(_ context.Context, message mailapi.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, message)
	return nil
}

// list [Private]: returns a copy of the stored messages.
func (o *outbox) list() []mailapi.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]mailapi.Message(nil), o.sent...)
}

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	box := &outbox{}
	mail := mailapi.New(mailapi.Config{Sender: box})
	check(mail.Init())
	check(mail.Send(context.Background(), mailapi.Message{To: "demo@example.com", Subject: "Welcome", Text: "Hello from the in-memory outbox."}))
	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())
	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme}); err != nil {
			log.Print(err)
		}
	})
	r.GET("/api/outbox", func(c *gin.Context) {
		c.JSON(http.StatusOK, box.list())
	})
	r.POST("/api/send", func(c *gin.Context) {
		var in struct {
			To, Subject, Text, HTML string
		}
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if err := mail.Send(c.Request.Context(), mailapi.Message{To: in.To, Subject: in.Subject, Text: in.Text, HTML: in.HTML}); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.Status(http.StatusNoContent)
	})
	check(r.Run("127.0.0.1:8154"))
}
