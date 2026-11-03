package configs

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestSendTelegramDoesNotLogToken(t *testing.T) {
	var out bytes.Buffer
	saved := log.Logger
	log.Logger = zerolog.New(&out)
	defer func() { log.Logger = saved }()

	// A control character makes the URL fail to parse, so the request errors offline.
	SendTelegram("SECRET\x7f", "1", "hi")

	if !strings.Contains(out.String(), "Telegram send failed") {
		t.Fatalf("no failure logged: %s", out.String())
	}
	if strings.Contains(out.String(), "SECRET") {
		t.Fatalf("token leaked: %s", out.String())
	}
}
