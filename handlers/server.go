// Package handlers serves login, registration and organizer pages.
package handlers

import (
	"io/fs"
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
}

func (s *Server) Routes(app *fiber.App) {
	app.Get("/auth/discord", s.login)
	app.Get("/auth/discord/callback", s.callback)
	app.Post("/auth/logout", s.logout)
}
