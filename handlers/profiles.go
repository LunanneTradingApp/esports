package handlers

import (
	"errors"
	"time"
	"unicode"
	"unicode/utf8"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/rs/zerolog/log"
)

// profilePause spaces the bot's calls so a refresh stays inside Discord's rate limits.
var profilePause = 300 * time.Millisecond

// ProfileLoop keeps paid players' Discord names and avatars current, as people change them.
func (s *Server) ProfileLoop() {
	s.RefreshProfiles()
	for range time.Tick(30 * time.Minute) {
		s.RefreshProfiles()
	}
}

// RefreshProfiles reads every paid player's server name and avatar with the bot.
func (s *Server) RefreshProfiles() {
	var players []models.Player
	if err := s.DB.Where("status IN ?", []string{rules.StatusPaid, rules.StatusCompleted}).Find(&players).Error; err != nil {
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
}

func (s *Server) refreshProfile(p models.Player) bool {
	name, avatar, err := s.Discord.Profile(p.DiscordID)
	if errors.Is(err, errNotMember) {
		return false // left the server: keep what we had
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

// shownAvatar prefers the Steam avatar, as players are known by it in game, then the Discord one.
func shownAvatar(steamAvatar, discordAvatar string) string {
	if steamAvatar != "" {
		return steamAvatar
	}
	return discordAvatar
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
