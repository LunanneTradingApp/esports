package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Match-day tools: moving the rest of the day when a match runs long, and the rules' 15-minute wait for a team.

// lateWait is how long the rules wait for a team after a match's start time («Хоцролт»).
const lateWait = 15 * time.Minute

var errBadShift = errors.New("bad shift")

// adminShift moves every match not played yet from a time on by some minutes, the planned times of matches not
// made yet too, as when an overtime runs the day late. Finished matches and earlier ones keep their time; a
// match's veto deadline follows its time.
func (s *Server) adminShift(c fiber.Ctx) error {
	minutes, err := strconv.Atoi(c.FormValue("minutes"))
	if err != nil || minutes == 0 || minutes < -180 || minutes > 240 {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Минутыг -180-аас 240 хүртэл, 0-ээс өөр тоогоор бичнэ үү.")
	}
	from, err := time.ParseInLocation("2006-01-02T15:04", c.FormValue("from"), ulaanbaatar)
	if err != nil {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Цаг буруу байна.")
	}
	by := time.Duration(minutes) * time.Minute
	moved := 0
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		cup, err := models.CurrentTournament(tx)
		if err != nil {
			return err
		}
		// Times are compared here, not in SQL: SQLite keeps them as text, and a time stored in another zone would
		// sort wrong against the form's.
		var matches []models.Match
		if err := tx.Where("tournament_id = ? AND scheduled_at IS NOT NULL AND status <> ?", cup.ID, models.MatchDone).Find(&matches).Error; err != nil {
			return err
		}
		for _, m := range matches {
			if m.ScheduledAt.Before(from) {
				continue
			}
			if err := tx.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", m.ScheduledAt.In(ulaanbaatar).Add(by)).Error; err != nil {
				return err
			}
			moved++
		}
		var slots []models.SlotTime
		if err := tx.Where("tournament_id = ?", cup.ID).Find(&slots).Error; err != nil {
			return err
		}
		for _, sl := range slots {
			if sl.At.Before(from) {
				continue
			}
			if err := tx.Model(&models.SlotTime{}).Where("id = ?", sl.ID).Update("at", sl.At.In(ulaanbaatar).Add(by)).Error; err != nil {
				return err
			}
			moved++
		}
		return nil
	})
	if err != nil {
		return err
	}
	log.Info().Str("organizer", organizer(c)).Int("minutes", minutes).Time("from", from).Int("moved", moved).Msg("Schedule shifted")
	s.hub.notify(0)
	return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/bracket#shift")
}

// markLate puts the 15-minute wait on each match past its start time that is not under way: ready, both teams
// known, and no map live yet.
func markLate(b *bracketState, now time.Time) {
	b.eachMatch(func(m *matchView) {
		if m.Status != models.MatchReady || m.Team1 == nil || m.Team2 == nil || m.ScheduledAt == nil || now.Before(*m.ScheduledAt) {
			return
		}
		if m.Live != nil && m.Live.Phase == "live" {
			return
		}
		until := m.ScheduledAt.Add(lateWait)
		m.LateUntil, m.LateOver = &until, !now.Before(until)
		left := max(int(until.Sub(now).Round(time.Second)/time.Second), 0)
		m.LateLeft = fmt.Sprintf("%d:%02d", left/60, left%60)
	})
}
