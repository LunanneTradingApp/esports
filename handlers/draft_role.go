package handlers

import (
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/rs/zerolog/log"
)

// DraftRoleLoop retries grants that failed, such as when Discord was down.
func (s *Server) DraftRoleLoop() {
	for range time.Tick(30 * time.Second) {
		s.GrantDraftRoles()
	}
}

// GrantDraftRoles gives the draft room role to every paid player who doesn't have it yet.
// Overlapping runs are harmless: adding a role twice is a no-op on Discord.
func (s *Server) GrantDraftRoles() {
	var players []models.Player
	err := s.DB.Where("status IN ? AND draft_role_at IS NULL", []string{rules.StatusPaid, rules.StatusCompleted}).Find(&players).Error
	if err != nil {
		log.Error().Err(err).Msg("Draft role query failed")
		return
	}

	for _, p := range players {
		if err := s.Discord.AddRole(p.DiscordID, rules.DraftRole); err != nil {
			log.Error().Err(err).Str("discord_id", p.DiscordID).Msg("Draft role grant failed")
			continue
		}
		if err := s.DB.Model(&p).Update("draft_role_at", s.Now()).Error; err != nil {
			log.Error().Err(err).Str("discord_id", p.DiscordID).Msg("Draft role save failed")
			continue
		}
		log.Info().Str("discord_id", p.DiscordID).Msg("Draft role granted")
	}
}
