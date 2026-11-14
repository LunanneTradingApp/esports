package handlers

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

// steamOpenID is a var so tests can point it at a fake Steam.
var steamOpenID = "https://steamcommunity.com/openid/login"

var (
	steamClaimed = regexp.MustCompile(`^https://steamcommunity\.com/openid/id/(\d{17})$`)
	steamHTTP    = &http.Client{Timeout: 15 * time.Second}
)

// steamLogin sends a paid player to Steam's OpenID 2.0 sign-in; it only prefills the
// details form, so the player still confirms and submits it themselves.
func (s *Server) steamLogin(c fiber.Ctx) error {
	q := url.Values{
		"openid.ns":         {"http://specs.openid.net/auth/2.0"},
		"openid.mode":       {"checkid_setup"},
		"openid.return_to":  {s.BaseURL + "/auth/steam/callback"},
		"openid.realm":      {s.BaseURL},
		"openid.identity":   {"http://specs.openid.net/auth/2.0/identifier_select"},
		"openid.claimed_id": {"http://specs.openid.net/auth/2.0/identifier_select"},
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To(steamOpenID + "?" + q.Encode())
}

func (s *Server) steamCallback(c fiber.Ctx) error {
	player, _ := s.Current(c)
	if player == nil {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/auth/discord")
	}
	if player.Status != rules.StatusPaid {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
	}

	id, err := s.verifySteam(c)
	if err != nil {
		log.Warn().Err(err).Str("discord_id", player.DiscordID).Msg("Steam login failed")
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register?steam=failed")
	}
	// Saved straight away (Steam's reply works only once); the status guard keeps a finished registration locked.
	steamURL := "https://steamcommunity.com/profiles/" + id
	err = s.DB.Model(&models.Player{}).Where("id = ? AND status = ?", player.ID, rules.StatusPaid).Update("steam_url", steamURL).Error
	if isUnique(err) {
		log.Warn().Str("discord_id", player.DiscordID).Str("steam_url", steamURL).Msg("Steam URL already registered")
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register?steam=taken")
	}
	if err != nil {
		return err
	}
	go s.refreshSteamPlayer(player.ID)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
}

// verifySteam asks Steam whether the signed reply is genuine and returns the 64-bit Steam ID.
func (s *Server) verifySteam(c fiber.Ctx) (string, error) {
	params := url.Values{}
	for k, v := range c.Queries() {
		if strings.HasPrefix(k, "openid.") {
			params.Set(k, v)
		}
	}
	m := steamClaimed.FindStringSubmatch(params.Get("openid.claimed_id"))
	if m == nil || params.Get("openid.mode") != "id_res" || params.Get("openid.return_to") != s.BaseURL+"/auth/steam/callback" {
		return "", errSteam("bad reply")
	}
	params.Set("openid.mode", "check_authentication")
	res, err := steamHTTP.PostForm(steamOpenID, params)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<12))
	if err != nil {
		return "", err
	}
	if !strings.Contains(string(body), "is_valid:true") {
		return "", errSteam("not valid")
	}
	return m[1], nil
}

type errSteam string

func (e errSteam) Error() string { return "steam: " + string(e) }
