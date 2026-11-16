package handlers

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	teamNameMin = 2
	teamNameMax = 24
)

// teamNameErrors are the messages for /register?team=<key>.
var teamNameErrors = map[string]string{
	"length": "Багийн нэр 2–24 тэмдэгт байна.",
	"taken":  "Ийм нэртэй баг байна. Өөр нэр сонгоно уу.",
	"locked": "Зохион байгуулагч багийн нэрийг түгжсэн тул зөвхөн тэр солино.",
}

var (
	errNameLength = errors.New("length")
	errNameTaken  = errors.New("taken")
	errNameLocked = errors.New("locked")
)

// cleanTeamName trims a team name, folds inner whitespace to single spaces, and checks its length.
func cleanTeamName(raw string) (string, error) {
	name := strings.Join(strings.FieldsFunc(raw, unicode.IsSpace), " ")
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", errNameLength
	}
	if n := utf8.RuneCountInString(name); n < teamNameMin || n > teamNameMax {
		return "", errNameLength
	}
	return name, nil
}

// teamsLocked reports whether an organizer has locked team names and logos for the cup. Captains change
// them until then; organizers always can.
func teamsLocked(db *gorm.DB, cup uint) (bool, error) {
	var t models.Tournament
	if err := db.Select("teams_locked_at").First(&t, cup).Error; err != nil {
		return false, err
	}
	return t.TeamsLockedAt != nil, nil
}

// renameTeam saves a team's name, unique per tournament regardless of case.
// A captain cannot rename once an organizer has locked the teams; an organizer (force) can.
func renameTeam(tx *gorm.DB, team models.Team, name string, force bool) error {
	if !force {
		locked, err := teamsLocked(tx, team.TournamentID)
		if err != nil {
			return err
		}
		if locked {
			return errNameLocked
		}
	}
	var clash int64
	err := tx.Model(&models.Team{}).Where("tournament_id = ? AND id <> ? AND lower(name) = lower(?)", team.TournamentID, team.ID, name).Count(&clash).Error
	if err != nil {
		return err
	}
	if clash > 0 {
		return errNameTaken
	}
	return tx.Model(&team).Update("name", name).Error
}

// myTeam is the current tournament's team the player is on, with its members; nil if none.
func myTeam(db *gorm.DB, playerID uint) (*draftTeam, error) {
	state, err := loadDraft(db)
	if err != nil {
		return nil, err
	}
	for _, t := range state.Teams {
		for _, m := range t.Members {
			if m.PlayerID == playerID {
				return &t, nil
			}
		}
	}
	return nil, nil
}

// teamName lets a captain name their team from the registration page.
func (s *Server) teamName(c fiber.Ctx) error {
	player, session := s.Current(c)
	if player == nil || !s.checkCSRF(c, session) {
		return c.SendStatus(fiber.StatusForbidden)
	}

	name, err := cleanTeamName(c.FormValue("name"))
	if err == nil {
		err = s.DB.Transaction(func(tx *gorm.DB) error {
			cup, err := models.CurrentTournament(tx)
			if err != nil {
				return err
			}
			var team models.Team
			if err := tx.Where("tournament_id = ? AND captain_player_id = ?", cup.ID, player.ID).First(&team).Error; err != nil {
				return err
			}
			return renameTeam(tx, team, name, false)
		})
	}

	switch {
	case err == nil:
		log.Info().Uint("player", player.ID).Str("name", name).Msg("Team named by captain")
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusForbidden) // not a captain
	case errors.Is(err, errNameLength), errors.Is(err, errNameTaken), errors.Is(err, errNameLocked):
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register?team=" + err.Error())
	}
	return err
}

// adminTeamName lets an organizer rename any team, also after the bracket is made.
func (s *Server) adminTeamName(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	name, err := cleanTeamName(c.FormValue("name"))
	if err == nil {
		err = s.DB.Transaction(func(tx *gorm.DB) error {
			var team models.Team
			if err := tx.First(&team, id).Error; err != nil {
				return err
			}
			return renameTeam(tx, team, name, true)
		})
	}
	switch {
	case err == nil:
		log.Info().Str("organizer", organizer(c)).Uint("team", id).Str("name", name).Msg("Team renamed")
		back := "/admin/draft"
		if c.FormValue("back") == "bracket" {
			back = "/admin/bracket"
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To(back)
	case errors.Is(err, errNameLength), errors.Is(err, errNameTaken):
		return c.Status(fiber.StatusUnprocessableEntity).SendString(teamNameErrors[err.Error()])
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	}
	return err
}

// adminTeamsLock locks or unlocks team names and logos for captains (lock=1 or 0); organizers keep changing
// them either way. It goes back to the page the button was on.
func (s *Server) adminTeamsLock(c fiber.Ctx) error {
	cup, err := models.CurrentTournament(s.DB)
	if err != nil {
		return err
	}
	var at *time.Time
	if c.FormValue("lock") == "1" {
		now := s.Now()
		at = &now
	}
	if err := s.DB.Model(&models.Tournament{}).Where("id = ?", cup.ID).Update("teams_locked_at", at).Error; err != nil {
		return err
	}
	log.Info().Str("organizer", organizer(c)).Bool("locked", at != nil).Msg("Team names and logos lock")
	back := "/admin/draft#team-lock"
	if c.FormValue("back") == "bracket" {
		back = "/admin/bracket#team-lock"
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To(back)
}

// teamLockView is the organizer's lock button: the CSRF token, whether the teams are locked, and the page.
type teamLockView struct {
	CSRF   string
	Locked bool
	Back   string
}

func teamLock(csrf string, lockedAt *time.Time, back string) teamLockView {
	return teamLockView{CSRF: csrf, Locked: lockedAt != nil, Back: back}
}
