package configs

import (
	"fmt"
	"strings"
	"time"
)

// Required lists every environment variable the app needs.
var Required = []string{
	"PORT",
	"BASE_URL",
	"DISCORD_CLIENT_ID",
	"DISCORD_CLIENT_SECRET",
	"DISCORD_GUILD_ID",
	"ADMIN_DISCORD_IDS",
	"WORKER_URL",
	"BANK_ACCOUNT_NAME",
	"BANK_ACCOUNT_NUMBER",
	"BOT_TOKEN",
	"BOT_CHAT_ID",
}

type Config struct {
	Port, BaseURL                                string
	DiscordClientID, DiscordSecret, DiscordGuild string
	Admins                                       map[string]bool
	WorkerURL, BankName, BankNumber              string
	BotToken, BotChatID                          string
	PollInterval                                 time.Duration
}

// Load reads the configuration and names any missing variable.
func Load(getenv func(string) string) (Config, error) {
	var missing []string
	for _, name := range Required {
		if getenv(name) == "" {
			missing = append(missing, name)
		}
	}

	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing environment: %s", strings.Join(missing, ", "))
	}
	pollInterval := time.Minute
	if raw := getenv("POLL_INTERVAL"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("POLL_INTERVAL must be a positive duration like 30s or 2m, got %q", raw)
		}
		pollInterval = parsed
	}

	admins := map[string]bool{}

	for _, id := range strings.Split(getenv("ADMIN_DISCORD_IDS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			admins[id] = true
		}
	}

	return Config{
		Port:            getenv("PORT"),
		BaseURL:         strings.TrimRight(getenv("BASE_URL"), "/"),
		DiscordClientID: getenv("DISCORD_CLIENT_ID"),
		DiscordSecret:   getenv("DISCORD_CLIENT_SECRET"),
		DiscordGuild:    getenv("DISCORD_GUILD_ID"),
		Admins:          admins,
		WorkerURL:       getenv("WORKER_URL"),
		BankName:        getenv("BANK_ACCOUNT_NAME"),
		BankNumber:      getenv("BANK_ACCOUNT_NUMBER"),
		BotToken:        getenv("BOT_TOKEN"),
		BotChatID:       getenv("BOT_CHAT_ID"),
		PollInterval:    pollInterval,
	}, nil
}
