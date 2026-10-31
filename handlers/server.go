// Package handlers serves login, registration and organizer pages.
package handlers

import (
	"bytes"
	"html/template"
	"io/fs"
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

	parseOnce sync.Once
	templates *template.Template
}

func (s *Server) Routes(app *fiber.App) {
	app.Get("/auth/discord", s.login)
	app.Get("/auth/discord/callback", s.callback)
	app.Post("/auth/logout", s.logout)
	app.Get("/register", s.register)
	app.Get("/register/status", s.registerStatus)
	app.Post("/register/details", s.registerDetails)
	app.Get("/static/htmx.min.js", s.htmx)
	s.adminRoutes(app)
}

func (s *Server) render(c fiber.Ctx, name string, data any) error {
	s.parseOnce.Do(func() {
		s.templates = template.Must(template.ParseFS(s.Templates, "templates/*.html"))
	})
	var page bytes.Buffer
	if err := s.templates.ExecuteTemplate(&page, name, data); err != nil {
		return err
	}
	c.Type("html")
	return c.Send(page.Bytes())
}

func (s *Server) htmx(c fiber.Ctx) error {
	file, err := fs.ReadFile(s.Templates, "static/htmx.min.js")
	if err != nil {
		return err
	}
	c.Type("js")
	return c.Send(file)
}
