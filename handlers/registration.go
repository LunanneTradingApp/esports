package handlers

import (
	"strings"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
)

// closeAt is when registration closes. It lives on the tournament row so organizers can move it;
// rules.Close only seeded it.
func (s *Server) closeAt() time.Time {
	cup, err := models.CurrentTournament(s.DB)
	if err != nil {
		log.Error().Err(err).Msg("Read registration close time")
		return rules.Close
	}
	return cup.CloseAt
}

func (s *Server) closed() bool {
	return !s.Now().Before(s.closeAt())
}

// adminRegistration moves the close time: "now" closes registration at once, else close_at is a
// local +08:00 time from the form, which may also reopen it.
func (s *Server) adminRegistration(c fiber.Ctx) error {
	at := s.Now()
	if c.FormValue("now") == "" {
		var err error
		at, err = time.ParseInLocation("2006-01-02T15:04", strings.TrimSpace(c.FormValue("close_at")), rules.Zone)
		if err != nil {
			return c.Status(fiber.StatusUnprocessableEntity).SendString("Хаагдах цагаа зөв оруулна уу.")
		}
	}

	err := s.DB.Model(&models.Tournament{}).Where("slug = ?", rules.TournamentSlug).Update("close_at", at).Error
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Time("close_at", at).Msg("Registration close time set")
	}

	return s.adminResult(c, err)
}
