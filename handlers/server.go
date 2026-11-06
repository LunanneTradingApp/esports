// Package handlers serves login, registration and organizer pages.
package handlers

import (
	"bytes"
	"html/template"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type Server struct {
	DB         *gorm.DB
	Discord    Discord
	Now        func() time.Time
	BaseURL    string
	Admins     map[string]bool
	BankName   string
	BankNumber string
	Templates  fs.FS
	// WorkerSecret is the HMAC key worker-api signs SMS callbacks with.
	WorkerSecret string

	parseOnce sync.Once
	templates *template.Template
}

func (s *Server) Routes(app *fiber.App) {
	app.Get("/auth/discord", s.login)
	app.Get("/auth/discord/callback", s.callback)
	app.Get("/auth/steam", s.steamLogin)
	app.Get("/auth/steam/callback", s.steamCallback)
	app.Post("/auth/logout", s.logout)
	app.Get("/register", s.register)
	app.Get("/register/status", s.registerStatus)
	app.Post("/register/details", s.registerDetails)
	app.Get("/static/htmx.min.js", s.htmx)
	app.Get("/", s.home)
	app.Post("/payments/sms", s.sms)

	s.adminRoutes(app)
}

func (s *Server) render(c fiber.Ctx, name string, data any) error {
	s.parseOnce.Do(func() {
		s.templates = template.Must(template.New("").Funcs(template.FuncMap{"money": money}).ParseFS(s.Templates, "templates/*.html"))
	})
	var page bytes.Buffer
	if err := s.templates.ExecuteTemplate(&page, name, data); err != nil {
		return err
	}
	c.Type("html")
	return c.Send(page.Bytes())
}

// money formats 40000 as "40,000".
func money(n int64) string {
	s, sign := strconv.FormatInt(n, 10), ""
	if n < 0 {
		s, sign = s[1:], "-"
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

// loggedInLinks relabels the landing page's sign-up buttons for a logged-in player.
var loggedInLinks = strings.NewReplacer("Бүртгүүлэх", "Миний бүртгэл")

func (s *Server) home(c fiber.Ctx) error {
	file, err := fs.ReadFile(s.Templates, "index.html")
	if err != nil {
		return err
	}
	c.Type("html")
	if player, _ := s.Current(c); player != nil {
		return c.SendString(loggedInLinks.Replace(string(file)))
	}
	return c.Send(file)
}

func (s *Server) htmx(c fiber.Ctx) error {
	file, err := fs.ReadFile(s.Templates, "static/htmx.min.js")
	if err != nil {
		return err
	}
	c.Type("js")
	return c.Send(file)
}
