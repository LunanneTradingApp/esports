package handlers

import (
	"errors"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

func (s *Server) login(c fiber.Ctx) error {
	state, err := randomToken()
	if err != nil {
		return err
	}
	s.setCookie(c, stateCookie, state, 10*time.Minute)
	return c.Redirect().Status(fiber.StatusSeeOther).To(s.Discord.AuthURL(state))
}

func (s *Server) callback(c fiber.Ctx) error {
	state := c.Cookies(stateCookie)
	if state == "" || c.Query("state") != state {
		return s.loginFailed(c, fiber.StatusBadRequest)
	}
	s.setCookie(c, stateCookie, "", -time.Hour)

	token, err := s.Discord.Exchange(c.Query("code"))
	if err != nil {
		log.Error().Err(err).Msg("Discord exchange failed")
		return s.loginFailed(c, fiber.StatusBadGateway)
	}
	id, username, err := s.Discord.User(token)
	if err != nil {
		log.Error().Err(err).Msg("Discord user failed")
		return s.loginFailed(c, fiber.StatusBadGateway)
	}
	joinedAt, err := s.Discord.JoinedAt(token)
	if err != nil {
		log.Error().Err(err).Msg("Discord member check failed")
		return s.loginFailed(c, fiber.StatusBadGateway)
	}

	player, err := s.upsertPlayer(id, username, joinedAt)
	if err != nil {
		return err
	}
	cookie, _, err := s.newSession(player.ID)
	if err != nil {
		return err
	}
	s.setCookie(c, sessionCookie, cookie, sessionLife)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
}

func (s *Server) upsertPlayer(id, username string, joinedAt *time.Time) (*models.Player, error) {
	var player models.Player
	err := s.DB.Where("discord_id = ?", id).First(&player).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		player = models.Player{DiscordID: id}
	} else if err != nil {
		return nil, err
	}
	player.DiscordUsername = username
	player.JoinedAt = joinedAt
	if err := assignStatus(&player); err != nil {
		return nil, err
	}
	return &player, s.DB.Save(&player).Error
}

// assignStatus refreshes eligibility; paid players never go back.
func assignStatus(player *models.Player) error {
	if player.Status == rules.StatusPaid || player.Status == rules.StatusCompleted {
		return nil
	}
	player.Status = rules.StatusIneligible
	if !rules.IsEligible(player.JoinedAt, player.EligibilityOverride) {
		return nil
	}
	player.Status = rules.StatusEligible
	if player.PayCode != nil {
		return nil
	}
	code, err := rules.NewPayCode()
	if err != nil {
		return err
	}
	player.PayCode = &code
	return nil
}

func (s *Server) logout(c fiber.Ctx) error {
	_, session := s.Current(c)
	if session != nil {
		if !s.checkCSRF(c, session) {
			return c.SendStatus(fiber.StatusForbidden)
		}
		if err := s.DB.Delete(session).Error; err != nil {
			return err
		}
	}
	s.setCookie(c, sessionCookie, "", -time.Hour)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/")
}

func (s *Server) loginFailed(c fiber.Ctx, status int) error {
	c.Status(status).Type("html")
	return c.SendString(`<!doctype html><meta charset="utf-8"><p>Нэвтэрч чадсангүй. <a href="/auth/discord">Дахин оролдох</a></p>`)
}
