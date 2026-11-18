package handlers

import (
	"errors"
	"fmt"
	"time"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Planned times: in the second-chance format the second chance and the playoff are made only once the
// stage before is played, but the day's schedule is known in advance. An organizer gives each of those places
// its start time beforehand; the bracket pages show it on the empty card, and the match takes it when made.

// slotKey is a match's place in the bracket.
type slotKey struct {
	Stage           string
	Round, Position int
}

type slotSpec struct {
	slotKey
	Code, Hint1, Hint2 string
}

// chanceSlots are the second-chance format's matches made after round 1, in playing order, with the codes and
// hints the flow shows on their empty cards.
var chanceSlots = []slotSpec{
	{slotKey{models.StageChance, 1, 1}, chanceCode(0), "Эрэмбэ 2", "Эрэмбэ 5"},
	{slotKey{models.StageChance, 1, 2}, chanceCode(1), "Эрэмбэ 3", "Эрэмбэ 4"},
	{slotKey{models.StagePlayoff, 1, 1}, "A", "Ялагч 1", "Буцаж ирсэн 3"},
	{slotKey{models.StagePlayoff, 1, 2}, "B", "Ялагч 4", "Ялагч 5"},
	{slotKey{models.StagePlayoff, 1, 3}, "C", "Ялагч 2", "Буцаж ирсэн 2"},
	{slotKey{models.StagePlayoff, 1, 4}, "D", "Ялагч 3", "Буцаж ирсэн 1"},
	{slotKey{models.StagePlayoff, 2, 1}, "E", "A-ийн ялагч", "B-ийн ялагч"},
	{slotKey{models.StagePlayoff, 2, 2}, "F", "C-ийн ялагч", "D-ийн ялагч"},
	{slotKey{models.StageThird, 1, 1}, "H", "E-ийн хожигдогч", "F-ийн хожигдогч"},
	{slotKey{models.StagePlayoff, 3, 1}, "G", "E-ийн ялагч", "F-ийн ялагч"},
}

var errBadTime = errors.New("bad time")

// plannedAt is the planned start of the place with this code while it has no match; nil otherwise.
func (b bracketState) plannedAt(code string) *time.Time {
	if !b.IsChance() {
		return nil
	}
	for _, s := range chanceSlots {
		if s.Code != code || b.made[s.slotKey] {
			continue
		}
		if at, ok := b.Plans[s.slotKey]; ok {
			return &at
		}
	}
	return nil
}

// PlannedSlots are the places not made yet that have a planned start, as empty cards in playing order; the
// narrow pages list them, since they do not show the flow.
func (b bracketState) PlannedSlots() []matchView {
	var out []matchView
	for _, s := range chanceSlots {
		if at := b.plannedAt(s.Code); at != nil {
			m := placeholder(s.Code, s.Hint1, s.Hint2)
			m.ScheduledAt = at
			out = append(out, m)
		}
	}
	return out
}

type slotRow struct {
	Code, Hint1, Hint2, Field, At string
}

// SlotForms are the organizer's rows for planning the places not made yet; nil outside the second-chance format.
func (b bracketState) SlotForms() []slotRow {
	if !b.IsChance() {
		return nil
	}
	var out []slotRow
	for i, s := range chanceSlots {
		if b.made[s.slotKey] {
			continue
		}
		r := slotRow{Code: s.Code, Hint1: s.Hint1, Hint2: s.Hint2, Field: fmt.Sprintf("at%d", i)}
		if at, ok := b.Plans[s.slotKey]; ok {
			r.At = at.In(ulaanbaatar).Format("2006-01-02T15:04")
		}
		out = append(out, r)
	}
	return out
}

// adminSlotTimes saves the planned starts sent, in Ulaanbaatar time; an empty field clears its plan.
func (s *Server) adminSlotTimes(c fiber.Ctx) error {
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if !b.IsChance() {
			return errConflict
		}
		for i, sp := range chanceSlots {
			field := fmt.Sprintf("at%d", i)
			if !c.Request().PostArgs().Has(field) {
				continue
			}
			raw := c.FormValue(field)
			if raw == "" {
				if err := tx.Where("tournament_id = ? AND stage = ? AND round = ? AND position = ?", b.Tournament.ID, sp.Stage, sp.Round, sp.Position).
					Delete(&models.SlotTime{}).Error; err != nil {
					return err
				}
				continue
			}
			at, err := time.ParseInLocation("2006-01-02T15:04", raw, ulaanbaatar)
			if err != nil {
				return errBadTime
			}
			row := models.SlotTime{TournamentID: b.Tournament.ID, Stage: sp.Stage, Round: sp.Round, Position: sp.Position, At: at}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "tournament_id"}, {Name: "stage"}, {Name: "round"}, {Name: "position"}},
				DoUpdates: clause.AssignmentColumns([]string{"at", "updated_at"}),
			}).Create(&row).Error; err != nil {
				return err
			}
		}
		return applySlotTimes(tx, b.Tournament.ID)
	})
	if errors.Is(err, errBadTime) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Цаг буруу байна.")
	}
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Msg("Planned match times saved")
	}
	return s.bracketResult(c, err)
}

// applySlotTimes gives the matches without a start time the time planned for their place.
func applySlotTimes(tx *gorm.DB, cup uint) error {
	const plan = `FROM slot_times s WHERE s.tournament_id = matches.tournament_id AND s.stage = matches.stage AND s.round = matches.round AND s.position = matches.position`
	return tx.Exec(`UPDATE matches SET scheduled_at = (SELECT s.at `+plan+`) WHERE tournament_id = ? AND scheduled_at IS NULL AND EXISTS (SELECT 1 `+plan+`)`, cup).Error
}
