package configs

import (
	"fmt"
	"strings"
)

// Required lists every environment variable the app needs.
var Required = []string{
	"PORT",
	"BASE_URL",
	"DISCORD_CLIENT_ID",
	"DISCORD_CLIENT_SECRET",
	"DISCORD_GUILD_ID",
	"DISCORD_BOT_TOKEN",
	"ADMIN_DISCORD_IDS",
	"WORKER_HMAC_SECRET",
	"BANK_ACCOUNT_NAME",
	"BANK_ACCOUNT_NUMBER",
	"BOT_TOKEN",
	"BOT_CHAT_ID",
}

type Config struct {
	Port, BaseURL                                string
	DiscordClientID, DiscordSecret, DiscordGuild string
	DiscordBotToken                              string
	Admins                                       map[string]bool
	WorkerSecret, BankName, BankNumber           string
	BotToken, BotChatID                          string
	SteamKey                                     string // optional
	// DraftChannelID is the Discord text channel the bot posts each draft pick to; optional.
	DraftChannelID string
	// FaceitKey is the FACEIT Data API key for finding players' FACEIT profiles; optional.
	FaceitKey string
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
		DiscordBotToken: getenv("DISCORD_BOT_TOKEN"),
		Admins:          admins,
		WorkerSecret:    getenv("WORKER_HMAC_SECRET"),
		BankName:        getenv("BANK_ACCOUNT_NAME"),
		BankNumber:      getenv("BANK_ACCOUNT_NUMBER"),
		BotToken:        getenv("BOT_TOKEN"),
		BotChatID:       getenv("BOT_CHAT_ID"),
		SteamKey:        getenv("STEAM_API_KEY"),
		DraftChannelID:  getenv("DISCORD_DRAFT_CHANNEL_ID"),
		FaceitKey:       getenv("FACEIT_API_KEY"),
	}, nil
}
