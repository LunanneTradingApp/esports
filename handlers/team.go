package handlers

import (
	"errors"
	"strings"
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
	"locked": "Bracket гарсан тул нэрийг зөвхөн зохион байгуулагч солино.",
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

// renameTeam saves a team's name, unique per tournament regardless of case.
// A captain cannot rename once the bracket exists; an organizer (force) can.
func renameTeam(tx *gorm.DB, team models.Team, name string, force bool) error {
	if !force {
		var matches int64
		if err := tx.Model(&models.Match{}).Where("tournament_id = ?", team.TournamentID).Count(&matches).Error; err != nil {
			return err
		}
		if matches > 0 {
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
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register#team")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusForbidden) // not a captain
	case errors.Is(err, errNameLength), errors.Is(err, errNameTaken), errors.Is(err, errNameLocked):
		return c.Redirect().Status(fiber.StatusSeeOther).To("/register?team=" + err.Error() + "#team")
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
