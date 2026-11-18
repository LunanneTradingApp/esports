package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"lunanne-esports/configs"
	"lunanne-esports/handlers"
	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/joho/godotenv"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

//go:embed index.html og.jpg logo.svg logo-full-white.svg templates static media
var assets embed.FS

func newApp(cfg configs.Config, db *gorm.DB) *fiber.App {
	errorHandler := func(c fiber.Ctx, err error) error {
		if known, ok := errors.AsType[*fiber.Error](err); ok {
			return c.Status(known.Code).SendString(known.Message)
		}

		log.Error().Err(err).Str("path", c.Path()).Msg("Request failed")

		go configs.SendTelegram(cfg.BotToken, cfg.BotChatID, fmt.Sprintf("esports error on %s: %v", c.Path(), err))

		return c.Status(fiber.StatusInternalServerError).SendString("Алдаа гарлаа. Дахин оролдоно уу.")
	}
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})

	app.Use(requestLog(errorHandler))
	// unsafe-none: require-corp would block the Google Fonts stylesheet.
	app.Use(helmet.New(helmet.Config{CrossOriginEmbedderPolicy: "unsafe-none"}))
	app.Use(recover.New(recover.Config{PanicHandler: func(_ fiber.Ctx, r any) error {
		go configs.SendTelegram(cfg.BotToken, cfg.BotChatID, fmt.Sprintf("esports panic: %v", r))
		return fiber.ErrInternalServerError
	}}))

	server := &handlers.Server{
		DB:           db,
		Discord:      handlers.NewDiscordClient(cfg.DiscordClientID, cfg.DiscordSecret, cfg.DiscordGuild, cfg.BaseURL+"/auth/discord/callback", cfg.DiscordBotToken),
		Now:          time.Now,
		BaseURL:      cfg.BaseURL,
		Admins:       cfg.Admins,
		BankName:     cfg.BankName,
		BankNumber:   cfg.BankNumber,
		WorkerSecret: cfg.WorkerSecret,
		SteamKey:     cfg.SteamKey,
		DraftChannel: cfg.DraftChannelID,
		FaceitKey:    cfg.FaceitKey,
		Templates:    assets,
	}

	server.Routes(app)
	// Before serving, so a flag turned off at deploy shows codes to players who already logged in.
	server.AssignMissingPayCodes()
	go server.DraftRoleLoop()
	go server.WatchLive()
	go server.RefreshSteam()
	go server.ProfileLoop()

	app.Get("/og.jpg", serveAsset("og.jpg", "jpg"))
	app.Get("/media/:name", serveMedia)
	app.Get("/logo.svg", serveAsset("logo.svg", "svg"))
	app.Get("/logo-full-white.svg", serveAsset("logo-full-white.svg", "svg"))

	return app
}

// requestLog logs every request after the error handler has set its final status.
func requestLog(errorHandler fiber.ErrorHandler) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		if err := c.Next(); err != nil {
			if err := errorHandler(c, err); err != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}
		status := c.Response().StatusCode()
		event := log.Info()
		if status >= 500 {
			event = log.Error()
		} else if status >= 400 {
			event = log.Warn()
		}
		// Path only: the query can carry the OAuth code.
		event.Str("method", c.Method()).Str("path", c.Path()).Int("status", status).Dur("latency", time.Since(start)).Str("ip", c.IP()).Msg("Request")
		return nil
	}
}

func serveAsset(name, kind string) fiber.Handler {
	return func(c fiber.Ctx) error {
		file, err := assets.ReadFile(name)
		if err != nil {
			return err
		}
		c.Type(kind)
		return c.Send(file)
	}
}

// serveMedia serves the landing page's images and trailer from the embedded media folder.
// Byte ranges let Safari stream the mp4; :name is one path segment, so it cannot leave media/.
func serveMedia(c fiber.Ctx) error {
	name := "media/" + c.Params("name")
	if _, err := fs.Stat(assets, name); err != nil {
		return fiber.ErrNotFound
	}
	return c.SendFile(name, fiber.SendFile{FS: assets, ByteRange: true, MaxAge: 86400})
}

func backups(ctx context.Context, db *gorm.DB, alert func(string)) {
	for {
		if err := models.Backup(db, "backups", 14, time.Now()); err != nil {
			log.Error().Err(err).Msg("Backup failed")
			alert(fmt.Sprintf("esports backup failed: %v", err))
		} else {
			log.Info().Msg("Backup done")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

func main() {
	log.Logger = zerolog.New(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: "15:04:05"}).With().Timestamp().Logger()

	if err := godotenv.Load(); err != nil {
		log.Info().Msg("No .env file found")
	}
	cfg, err := configs.Load(os.Getenv)
	// Unset keeps the Angel role required; only "false" turns it off.
	rules.RoleRequired = os.Getenv("REQUIRE_ANGEL_ROLE") != "false"
	rules.MonthsRequired = os.Getenv("REQUIRE_TWO_MONTH_MEMBERSHIP") != "false"
	rules.MembershipRequired = os.Getenv("REQUIRE_SERVER_MEMBERSHIP") != "false"

	if err != nil {
		log.Fatal().Err(err).Msg("Bad configuration")
	}
	db, err := models.Open("database.db")

	if err != nil {
		log.Fatal().Err(err).Msg("Database failed")
	}

	alert := func(text string) { configs.SendTelegram(cfg.BotToken, cfg.BotChatID, text) }
	ctx := context.Background()

	go backups(ctx, db, alert)

	if err := newApp(cfg, db).Listen(":" + cfg.Port); err != nil {
		alert(fmt.Sprintf("esports stopped: %v", err))
		log.Fatal().Err(err).Msg("Server stopped")
	}
}
