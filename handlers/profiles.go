package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/rs/zerolog/log"
)

// profilePause spaces the bot's calls so a refresh stays inside Discord's rate limits.
var profilePause = 300 * time.Millisecond

// ProfileLoop keeps every player's Discord name and avatar current, as people change them.
func (s *Server) ProfileLoop() {
	s.RefreshProfiles()
	for range time.Tick(30 * time.Minute) {
		s.RefreshProfiles()
	}
}

// RefreshProfiles reads every player's Discord name and avatar with the bot, paid or not, and looks
// up the FACEIT nickname of any paid player with a Steam ID who has none yet.
func (s *Server) RefreshProfiles() {
	var players []models.Player
	if err := s.DB.Find(&players).Error; err != nil {
		log.Error().Err(err).Msg("Profile refresh query failed")
		return
	}
	updated := 0
	for _, p := range players {
		if s.refreshProfile(p) {
			updated++
		}
		time.Sleep(profilePause)
	}
	log.Info().Int("players", len(players)).Int("updated", updated).Msg("Discord profiles refreshed")

	if s.FaceitKey == "" {
		return
	}
	found := 0
	for _, p := range players {
		if p.Status != rules.StatusPaid && p.Status != rules.StatusCompleted {
			continue
		}
		if p.SteamID == "" || p.FaceitNick != "" || p.FaceitCheckedAt != nil {
			continue
		}
		nick, err := s.faceitNick(p.SteamID)
		if err != nil {
			log.Warn().Err(err).Str("steam_id", p.SteamID).Msg("FACEIT lookup failed")
			continue
		}
		if nick != "" {
			found++
		}
		// A player with no FACEIT account is marked checked too, so they are not asked about again.
		s.DB.Model(&models.Player{}).Where("id = ?", p.ID).Updates(map[string]any{"faceit_nick": nick, "faceit_checked_at": s.Now()})
		time.Sleep(profilePause)
	}
	log.Info().Int("found", found).Msg("FACEIT nicknames looked up")
}

// faceitAPI is the FACEIT Data API; tests point it at a fake server.
var faceitAPI = "https://open.faceit.com/data/v4"

// faceitNick finds the CS2 FACEIT nickname linked to a Steam ID; "" when there is none.
func (s *Server) faceitNick(steamID string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, faceitAPI+"/players?game=cs2&game_player_id="+url.QueryEscape(steamID), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.FaceitKey)
	client := &http.Client{Timeout: 10 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return "", nil
	default:
		return "", fmt.Errorf("faceit returned %d", res.StatusCode)
	}
	var out struct {
		Nickname string `json:"nickname"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.Nickname, nil
}

func (s *Server) refreshProfile(p models.Player) bool {
	name, avatar, err := s.Discord.Profile(p.DiscordID)
	if errors.Is(err, errNotMember) {
		return false // Discord no longer knows the account: keep what we had
	}
	if err != nil {
		log.Warn().Err(err).Str("discord_id", p.DiscordID).Msg("Discord profile failed")
		return false
	}
	err = s.DB.Model(&models.Player{}).Where("id = ?", p.ID).
		Updates(map[string]any{"discord_name": name, "discord_avatar": avatar, "discord_checked_at": s.Now()}).Error
	if err != nil {
		log.Error().Err(err).Str("discord_id", p.DiscordID).Msg("Discord profile save failed")
		return false
	}
	return true
}

// shownName is the name boards show: the server name when known, else the username.
func shownName(discordName, username string) string {
	if discordName != "" {
		return discordName
	}
	return username
}

// shownAvatar prefers the Discord avatar, as the community knows players by it; someone on Discord's
// default picture shows their Steam avatar instead. With neither, it is the coloured default logo Discord shows
// for them: the one Discord sent (old rows stored it as the Steam picture too), else the one Discord picks
// from their ID.
func shownAvatar(discordAvatar, steamAvatar, discordID string) string {
	fallback := ""
	for _, a := range []string{discordAvatar, steamAvatar} {
		switch {
		case a == "":
		case !strings.Contains(a, "/embed/avatars/"):
			return a
		case fallback == "":
			fallback = a
		}
	}
	if fallback != "" {
		return fallback
	}
	id, _ := strconv.ParseUint(discordID, 10, 64)
	return fmt.Sprintf("https://cdn.discordapp.com/embed/avatars/%d.png", (id>>22)%6)
}

// faceitURL is a FACEIT profile link, or "" without a nickname.
func faceitURL(nick string) string {
	if nick == "" {
		return ""
	}
	return "https://www.faceit.com/en/players/" + url.PathEscape(nick)
}

// initial is the letter a missing avatar shows.
func initial(name string) string {
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r))
		}
	}
	if r, _ := utf8.DecodeRuneInString(name); r != utf8.RuneError {
		return string(r)
	}
	return "?"
}

// steamAlt is the Steam name to show small under a player's name, or "" when it is the same name.
func steamAlt(name, steam string) string {
	steam = strings.TrimSpace(steam)
	if steam == "" || strings.EqualFold(steam, strings.TrimSpace(name)) {
		return ""
	}
	return steam
}
