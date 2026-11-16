package handlers

import (
	"errors"
	"net/url"
	"slices"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

func (s *Server) login(c fiber.Ctx) error {
	// The state cookie must be set on the host Discord redirects back to; "moved" stops a loop if a proxy rewrites Host.
	next := c.Query("next")
	if !returnPages[next] {
		next = ""
	}
	if base, err := url.Parse(s.BaseURL); err == nil && base.Host != "" && c.Host() != base.Host && c.Query("moved") == "" {
		to := s.BaseURL + "/auth/discord?moved=1"
		if next != "" {
			to += "&next=" + next
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To(to)
	}
	state, err := randomToken()
	if err != nil {
		return err
	}
	s.setCookie(c, stateCookie, state, 10*time.Minute)
	if next != "" {
		s.setCookie(c, nextCookie, next, 10*time.Minute)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To(s.Discord.AuthURL(state))
}

// returnPages are the pages a sign-in may come back to instead of /register; anything else in ?next= is
// ignored, so a link cannot send a fresh session off the site.
var returnPages = map[string]bool{"/draft": true}

func (s *Server) callback(c fiber.Ctx) error {
	state := c.Cookies(stateCookie)
	if state == "" || c.Query("state") != state {
		log.Warn().Bool("cookie", state != "").Str("host", c.Host()).Msg("Discord state mismatch")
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
	joinedAt, roles, err := s.Discord.Member(token)
	if err != nil {
		log.Error().Err(err).Msg("Discord member check failed")
		return s.loginFailed(c, fiber.StatusBadGateway)
	}

	player, err := s.upsertPlayer(id, username, joinedAt, slices.Contains(roles, rules.RequiredRole))
	if err != nil {
		return err
	}
	go s.refreshProfile(*player) // pick up a name or avatar changed since the last refresh
	cookie, _, err := s.newSession(player.ID)
	if err != nil {
		return err
	}
	s.setCookie(c, sessionCookie, cookie, sessionLife)
	to := "/register"
	if next := c.Cookies(nextCookie); returnPages[next] {
		to = next
	}
	if c.Cookies(nextCookie) != "" {
		s.setCookie(c, nextCookie, "", -time.Hour)
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To(to)
}

// upsertPlayer never rewrites a whole row: an admin may mark this player paid
// at any moment, and the status update below is guarded against overwriting that.
func (s *Server) upsertPlayer(id, username string, joinedAt *time.Time, hasRole bool) (*models.Player, error) {
	var player models.Player
	err := s.DB.Where("discord_id = ?", id).First(&player).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		player = models.Player{DiscordID: id, DiscordUsername: username, Status: rules.StatusIneligible}
		err = s.DB.Create(&player).Error
	}
	if err != nil {
		return nil, err
	}
	identity := map[string]any{"discord_username": username, "joined_at": joinedAt, "has_role": hasRole}
	if err := s.DB.Model(&models.Player{}).Where("id = ?", player.ID).Updates(identity).Error; err != nil {
		return nil, err
	}
	player.JoinedAt, player.HasRole = joinedAt, hasRole
	if err := assignStatus(&player, s.Now()); err != nil {
		return nil, err
	}
	return &player, s.DB.Model(&models.Player{}).
		Where("id = ? AND status NOT IN ?", player.ID, []string{rules.StatusPaid, rules.StatusCompleted}).
		Updates(map[string]any{"status": player.Status, "pay_code": player.PayCode}).Error
}

// assignStatus refreshes eligibility; paid players never go back.
func assignStatus(player *models.Player, now time.Time) error {
	if player.Status == rules.StatusPaid || player.Status == rules.StatusCompleted {
		return nil
	}
	player.Status = rules.StatusIneligible
	if !rules.IsEligible(player.JoinedAt, player.HasRole, player.EligibilityOverride, now) {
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
	c.Status(status)
	return s.render(c, "error", nil)
}
