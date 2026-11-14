package handlers

import (
	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/rs/zerolog/log"
)

// codeAttempts bounds retries when a fresh pay code collides with an existing one.
const codeAttempts = 5

// AssignMissingPayCodes gives a pay code to every unpaid player who passes the rules
// on their stored Discord data but has none, such as after an eligibility flag is turned off.
// It only promotes: a player who no longer passes keeps their status until they next log in.
func (s *Server) AssignMissingPayCodes() {
	var players []models.Player
	err := s.DB.Where("pay_code IS NULL AND status NOT IN ?", []string{rules.StatusPaid, rules.StatusCompleted}).Find(&players).Error
	if err != nil {
		log.Error().Err(err).Msg("Missing pay code query failed")
		return
	}

	now := s.Now()
	assigned := 0
	for _, p := range players {
		if !rules.IsEligible(p.JoinedAt, p.HasRole, p.EligibilityOverride, now) {
			continue
		}
		ok, err := s.assignPayCode(p.ID)
		if err != nil {
			log.Error().Err(err).Str("discord_id", p.DiscordID).Msg("Pay code assign failed")
			continue
		}
		if ok {
			assigned++
		}
	}
	log.Info().Int("assigned", assigned).Msg("Missing pay codes assigned")
}

// assignPayCode reports false when the player got a code or paid since the query.
func (s *Server) assignPayCode(id uint) (bool, error) {
	var err error
	for range codeAttempts {
		var code string
		if code, err = rules.NewPayCode(); err != nil {
			return false, err
		}
		res := s.DB.Model(&models.Player{}).
			Where("id = ? AND pay_code IS NULL AND status NOT IN ?", id, []string{rules.StatusPaid, rules.StatusCompleted}).
			Updates(map[string]any{"status": rules.StatusEligible, "pay_code": code})
		if err = res.Error; !isUnique(err) {
			return res.RowsAffected > 0, err
		}
	}
	return false, err
}
