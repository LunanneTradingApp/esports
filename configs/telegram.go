// Package configs holds app configuration and operator alerts.
package configs

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/rs/zerolog/log"
)

// SendTelegram alerts the operators; a failure is only logged.
func SendTelegram(token, chatID, text string) {
	if token == "" || chatID == "" {
		log.Warn().Str("alert", text).Msg("Telegram not configured")
		return
	}

	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.PostForm("https://api.telegram.org/bot"+token+"/sendMessage", url.Values{"chat_id": {chatID}, "text": {text}})
	if err != nil {
		// Drop the *url.Error wrapper: its text includes the URL, which carries the bot token.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		log.Error().Err(err).Msg("Telegram send failed")
		return
	}

	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		log.Error().Int("status", res.StatusCode).Msg("Telegram send failed")
	}
}
