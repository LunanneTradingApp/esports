package handlers

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Roster changes after the draft: an organizer can take a player off their team (a smurf, say), put a
// reserve or a late sign-up in the free place, and undo a removal. The draft's picks stay as they were, so
// the draft stays done and the boards keep its history; only the team members change.

var (
	errDraftNotDone  = errors.New("draft not done")
	errCaptainStays  = errors.New("captain stays")
	errNoteNeeded    = errors.New("note needed")
	errTeamFull      = errors.New("team full")
	errNotInPool     = errors.New("not in pool")
	errRosterChanged = errors.New("roster changed")
)

const maxRemovedNote = 200

// rosterTeam finds the team in a finished draft; errDraftNotDone before the last pick, when undo is the tool.
func rosterTeam(state draftState, id uint) (*draftTeam, error) {
	if !state.Done() {
		return nil, errDraftNotDone
	}
	i := slices.IndexFunc(state.Teams, func(t draftTeam) bool { return t.ID == id })
	if i < 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &state.Teams[i], nil
}

// adminRosterRemove takes a player off their team after the draft and out of the cup. The captain stays:
// a team needs one, and the captains' form is closed once the wheel has turned.
func (s *Server) adminRosterRemove(c fiber.Ctx) error {
	teamID := fiber.Params[uint](c, "id")
	playerID := parseID(c.FormValue("player_id"))
	note := strings.TrimSpace(c.FormValue("note"))
	var name string
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		if note == "" || utf8.RuneCountInString(note) > maxRemovedNote {
			return errNoteNeeded
		}
		state, err := loadDraft(tx)
		if err != nil {
			return err
		}
		team, err := rosterTeam(state, teamID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(team.Members, func(m draftMember) bool { return m.PlayerID == playerID })
		if i < 0 {
			return errConflict
		}
		if team.Members[i].Round == 0 {
			return errCaptainStays
		}
		name = team.Members[i].Name
		if err := tx.Where("tournament_id = ? AND player_id = ?", state.Tournament.ID, playerID).Delete(&models.TeamMember{}).Error; err != nil {
			return err
		}
		updates := map[string]any{"removed_at": s.Now(), "removed_note": note, "removed_by": organizer(c)}
		if c.FormValue("smurf") == "1" {
			updates["smurf"] = true
		}
		return tx.Model(&models.Player{}).Where("id = ?", playerID).Updates(updates).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("team", teamID).Uint("player", playerID).Str("name", name).Str("note", note).Msg("Player removed from team")
	}
	return s.rosterResult(c, err)
}

// adminRosterAdd puts a reserve, or a late sign-up the organizers rated, in a team's free place. They take
// the lowest pick round the team has free, so the boards list them where the removed player was.
func (s *Server) adminRosterAdd(c fiber.Ctx) error {
	teamID := fiber.Params[uint](c, "id")
	playerID := parseID(c.FormValue("player_id"))
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		state, err := loadDraft(tx)
		if err != nil {
			return err
		}
		team, err := rosterTeam(state, teamID)
		if err != nil {
			return err
		}
		if len(team.Members) >= state.Tournament.TeamSize {
			return errTeamFull
		}
		if !slices.ContainsFunc(state.Pool, func(m draftMember) bool { return m.PlayerID == playerID }) {
			return errNotInPool
		}
		round := 1
		for slices.ContainsFunc(team.Members, func(m draftMember) bool { return m.Round == round }) {
			round++
		}
		return tx.Create(&models.TeamMember{TournamentID: state.Tournament.ID, TeamID: team.ID, PlayerID: playerID, PickedRound: round}).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("team", teamID).Uint("player", playerID).Msg("Player added to team")
	}
	return s.rosterResult(c, err)
}

// adminRosterRestore takes back a removal: the player goes back to the reserve, from where they can be
// added to a team again.
func (s *Server) adminRosterRestore(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	res := s.DB.Model(&models.Player{}).Where("id = ? AND removed_at IS NOT NULL", id).
		Updates(map[string]any{"removed_at": nil, "removed_note": "", "removed_by": ""})
	err := res.Error
	if err == nil && res.RowsAffected == 0 {
		err = errConflict
	}
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("player", id).Msg("Player removal undone")
	}
	return s.rosterResult(c, err)
}

func (s *Server) rosterResult(c fiber.Ctx, err error) error {
	msg := map[error]string{
		errDraftNotDone: "Draft дуусаагүй байна. Draft-ийн үеэр сонголтыг буцааж засна.",
		errCaptainStays: "Ахлагчийг багаас хасах боломжгүй.",
		errNoteNeeded:   "Хасах шалтгаанаа бичнэ үү (200 тэмдэгт хүртэл).",
		errTeamFull:     "Баг бүтэн байна. Эхлээд нэг тоглогчийг хасна уу.",
		errNotInPool:    "Энэ тоглогч нөөцөд байхгүй байна: аль нэг багт орсон, хасагдсан эсвэл түвшин нь тогтоогдоогүй.",
		errConflict:     "Энэ үйлдлийг хийх боломжгүй. Хуудсаа шинэчилнэ үү.",
	}
	for e, m := range msg {
		if errors.Is(err, e) {
			status := fiber.StatusConflict
			if e == errNoteNeeded {
				status = fiber.StatusUnprocessableEntity
			}
			return c.Status(status).SendString(m)
		}
	}
	switch {
	case err == nil:
		return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/draft#roster")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	}
	return err
}

// adminSmurf sets or clears a player's SMURF tag ("smurf" = "1" sets it) and goes back to the page the form
// came from: the player table or the draft page.
func (s *Server) adminSmurf(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	on := c.FormValue("smurf") == "1"
	res := s.DB.Model(&models.Player{}).Where("id = ? AND status IN ?", id, []string{rules.StatusPaid, rules.StatusCompleted}).Update("smurf", on)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return c.SendStatus(fiber.StatusNotFound)
	}
	log.Info().Str("organizer", organizer(c)).Uint("player", id).Bool("smurf", on).Msg("Smurf tag set")
	back := c.FormValue("back")
	if !strings.HasPrefix(back, "/admin") || strings.HasPrefix(back, "//") {
		back = "/admin"
	}
	return c.Redirect().Status(fiber.StatusSeeOther).To(back)
}

// rosterEdited reports whether any team was changed after the draft. Undoing a pick then would take a player
// off a team that has already been mended, so undo is refused.
func rosterEdited(tx *gorm.DB, cup uint) (bool, error) {
	var removed int64
	if err := tx.Model(&models.Player{}).Where("removed_at IS NOT NULL").Count(&removed).Error; err != nil {
		return false, err
	}
	if removed > 0 {
		return true, nil
	}
	var added int64
	err := tx.Model(&models.TeamMember{}).
		Where("tournament_id = ? AND picked_round > 0", cup).
		Where("player_id NOT IN (?)", tx.Model(&models.DraftPick{}).Select("player_id").Where("tournament_id = ? AND undone_at IS NULL", cup)).
		Count(&added).Error
	return added > 0, err
}

// removedPlayer is a player taken out of the cup, as the organizer's draft page lists them.
type removedPlayer struct {
	draftMember
	Note  string
	Smurf bool
}

func loadRemoved(db *gorm.DB) ([]removedPlayer, error) {
	var players []models.Player
	if err := db.Where("removed_at IS NOT NULL").Order("removed_at").Find(&players).Error; err != nil {
		return nil, err
	}
	var out []removedPlayer
	for _, p := range players {
		out = append(out, removedPlayer{draftMember: memberOf(p, 0), Note: p.RemovedNote, Smurf: p.Smurf})
	}
	return out, nil
}
