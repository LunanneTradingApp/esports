package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"
	"time"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
)

const (
	sessionCookie = "lunanne_session"
	stateCookie   = "lunanne_state"
	nextCookie    = "lunanne_next" // the page a sign-in comes back to
	sessionLife   = 30 * 24 * time.Hour
)

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Server) newSession(playerID uint) (string, *models.Session, error) {
	token, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	session := &models.Session{
		TokenHash: hashToken(token),
		CSRFToken: csrf,
		PlayerID:  playerID,
		ExpiresAt: s.Now().Add(sessionLife),
	}
	return token, session, s.DB.Create(session).Error
}

func (s *Server) setCookie(c fiber.Ctx, name, value string, life time.Duration) {
	c.Cookie(&fiber.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   int(life.Seconds()),
		HTTPOnly: true,
		Secure:   strings.HasPrefix(s.BaseURL, "https"),
		SameSite: fiber.CookieSameSiteLaxMode,
	})
}

// Current returns the logged-in player and session, or nils.
func (s *Server) Current(c fiber.Ctx) (*models.Player, *models.Session) {
	token := c.Cookies(sessionCookie)
	if token == "" {
		return nil, nil
	}
	var sessions []models.Session
	err := s.DB.Where("token_hash = ? AND expires_at > ?", hashToken(token), s.Now()).Limit(1).Find(&sessions).Error
	if err != nil || len(sessions) == 0 {
		return nil, nil
	}
	var players []models.Player
	if err := s.DB.Where("id = ?", sessions[0].PlayerID).Limit(1).Find(&players).Error; err != nil || len(players) == 0 {
		return nil, nil
	}
	return &players[0], &sessions[0]
}

func (s *Server) checkCSRF(c fiber.Ctx, session *models.Session) bool {
	got := c.Get("X-CSRF-Token")
	if got == "" {
		got = c.FormValue("csrf")
	}
	return session != nil && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(session.CSRFToken)) == 1
}
