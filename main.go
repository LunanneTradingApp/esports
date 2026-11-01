package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"time"

	"lunanne-esports/configs"
	"lunanne-esports/handlers"
	"lunanne-esports/models"
	"lunanne-esports/payments"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/joho/godotenv"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

//go:embed index.html hero.webp templates static
var assets embed.FS

func newApp(cfg configs.Config, db *gorm.DB) *fiber.App {
	app := fiber.New(fiber.Config{
		ErrorHandler: func(c fiber.Ctx, err error) error {
			if known, ok := errors.AsType[*fiber.Error](err); ok {
				return c.Status(known.Code).SendString(known.Message)
			}

			log.Error().Err(err).Str("path", c.Path()).Msg("Request failed")

			go configs.SendTelegram(cfg.BotToken, cfg.BotChatID, fmt.Sprintf("esports error on %s: %v", c.Path(), err))

			return c.Status(fiber.StatusInternalServerError).SendString("Алдаа гарлаа. Дахин оролдоно уу.")
		},
	})

	app.Use(recover.New(recover.Config{PanicHandler: func(_ fiber.Ctx, r any) error {
		go configs.SendTelegram(cfg.BotToken, cfg.BotChatID, fmt.Sprintf("esports panic: %v", r))
		return fiber.ErrInternalServerError
	}}))

	server := &handlers.Server{
		DB:         db,
		Discord:    handlers.NewDiscordClient(cfg.DiscordClientID, cfg.DiscordSecret, cfg.DiscordGuild, cfg.BaseURL+"/auth/discord/callback"),
		Now:        time.Now,
		BaseURL:    cfg.BaseURL,
		Admins:     cfg.Admins,
		BankName:   cfg.BankName,
		BankNumber: cfg.BankNumber,
		Templates:  assets,
	}

	server.Routes(app)

	app.Get("/", serveAsset("index.html", "html"))
	app.Get("/hero.webp", serveAsset("hero.webp", "webp"))

	return app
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

func backups(ctx context.Context, db *gorm.DB, alert func(string)) {
	for {
		if err := models.Backup(db, "backups", 14, time.Now()); err != nil {
			log.Error().Err(err).Msg("Backup failed")
			alert(fmt.Sprintf("esports backup failed: %v", err))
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

	if err != nil {
		log.Fatal().Err(err).Msg("Bad configuration")
	}
	db, err := models.Open("database.db")

	if err != nil {
		log.Fatal().Err(err).Msg("Database failed")
	}

	alert := func(text string) { configs.SendTelegram(cfg.BotToken, cfg.BotChatID, text) }
	ctx := context.Background()

	go payments.Run(ctx, db, cfg.WorkerURL, time.Minute, alert)
	go backups(ctx, db, alert)

	if err := newApp(cfg, db).Listen(":" + cfg.Port); err != nil {
		alert(fmt.Sprintf("esports stopped: %v", err))
		log.Fatal().Err(err).Msg("Server stopped")
	}
}
