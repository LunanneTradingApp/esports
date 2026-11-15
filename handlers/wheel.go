package handlers

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	// wheelTurn is how long the wheel turns on screen; the winner is kept back until it stops.
	wheelTurn = 6500 * time.Millisecond
	// wheelSettle is how much longer the winner stays back, to cover the time a page takes to reach a viewer.
	wheelSettle = 500 * time.Millisecond
	wheelR      = 190.0
	wheelC      = 200.0
)

// wheelSeg is one captain's slice of the wheel, drawn in SVG user units around (200, 200).
type wheelSeg struct {
	Label     string
	Path      string
	TX, TY    string
	Rot       string
	Win       bool
	FontSize  int
	Whole     bool // a wheel with one captain left is a full circle
	Alternate bool
}

// wheelView is the captains' wheel as the boards draw it: still, waiting for a spin, or turned to the
// captain it landed on.
type wheelView struct {
	Segs    []wheelSeg
	End     string // the turn that stops the winner under the pointer, in degrees
	SpinID  uint
	SpunAt  time.Time
	Order   int    // the place the last spin decided
	Winner  string // that team's label
	Animate bool   // turn on screen now; set by applySpin while the spin is recent
	Elapsed int    // milliseconds of the turn already gone when the page was made, so a late viewer joins part-way
}

// ReloadMS is how long the organizer's page waits before it reloads to show the result.
func (w wheelView) ReloadMS() int {
	return int((wheelTurn+wheelSettle)/time.Millisecond) + 300 - w.Elapsed
}

// Placed lists captains by the place the wheel gave them, for the boards' side list.
func (d draftState) Placed() []draftTeam {
	var out []draftTeam
	for _, t := range d.Teams {
		if t.DraftOrder != nil && !t.Hidden {
			out = append(out, t)
		}
	}
	return out
}

// loadWheel shows the wheel while round one still needs it: waiting for the next spin, or turned to
// the captain it just named until that captain makes the first pick of their turn.
func (d *draftState) loadWheel(db *gorm.DB) error {
	n := len(d.Teams)
	if n == 0 || d.Picks >= n {
		return nil
	}
	byID := map[uint]draftTeam{}
	for _, t := range d.Teams {
		byID[t.ID] = t
	}

	var spin models.WheelSpin
	err := db.Where("tournament_id = ?", d.Tournament.ID).Order("id DESC").First(&spin).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && spin.Order == d.Spun && d.Picks < spin.Order {
		var labels []string
		win := -1
		for i, raw := range strings.Split(spin.Candidates, ",") {
			id, _ := strconv.ParseUint(raw, 10, 64)
			labels = append(labels, byID[uint(id)].Captain())
			if uint(id) == spin.TeamID {
				win = i
			}
		}
		d.Wheel = buildWheel(labels, win)
		d.Wheel.SpinID, d.Wheel.SpunAt, d.Wheel.Order, d.Wheel.Winner = spin.ID, spin.SpunAt, spin.Order, byID[spin.TeamID].Label()
		return nil
	}
	if d.NeedSpin {
		var labels []string
		for _, t := range unplaced(d.Teams) {
			labels = append(labels, t.Captain())
		}
		d.Wheel = buildWheel(labels, -1)
	}
	return nil
}

// unplaced lists the teams the wheel has not named yet, in a fixed order so every viewer's wheel matches.
func unplaced(teams []draftTeam) []draftTeam {
	var out []draftTeam
	for _, t := range teams {
		if t.DraftOrder == nil {
			out = append(out, t)
		}
	}
	return out
}

// applySpin hides the result of a spin made in the last few seconds, while the wheel is still turning on
// viewers' screens: the named team shows no place or turn yet, and nobody can pick for it from the board.
// Pages reach viewers at different moments, so each is told how far into the turn it was made: every
// screen's wheel then stops together, wheelTurn after the spin, whenever the page arrived.
func (d *draftState) applySpin(now time.Time) {
	if d.Wheel == nil || d.Wheel.SpinID == 0 {
		return
	}
	elapsed := now.Sub(d.Wheel.SpunAt)
	if elapsed >= wheelTurn+wheelSettle {
		return
	}
	d.Spinning, d.Wheel.Animate = true, true
	d.Wheel.Elapsed = int(max(elapsed, 0) / time.Millisecond)
	for i := range d.Teams {
		if t := d.Teams[i]; t.DraftOrder != nil && *t.DraftOrder == d.Wheel.Order {
			d.Teams[i].Hidden = true
			// Its picks to come would mark its card out among the unplaced ones.
			d.Teams[i].Upcoming = nil
		}
	}
	// The rail's steps for the new place stay unknown too: their numbers and tooltips name the team.
	for i := range d.Rail {
		if d.Rail[i].Order == d.Wheel.Order {
			d.Rail[i].Order, d.Rail[i].Team = 0, "?"
		}
	}
	d.Turn = -1
	d.Version += ".spin"
	// Columns follow the wheel order, so keep the named team among the unplaced ones until the wheel stops.
	slices.SortStableFunc(d.Teams, func(a, b draftTeam) int {
		placed := func(t draftTeam) int {
			if t.DraftOrder == nil || t.Hidden {
				return 1
			}
			return 0
		}
		if c := cmp.Compare(placed(a), placed(b)); c != 0 || placed(a) == 1 {
			return cmp.Or(c, cmp.Compare(a.ID, b.ID))
		}
		return cmp.Compare(*a.DraftOrder, *b.DraftOrder)
	})
}

// buildWheel lays out one slice per label, the first at the top, going clockwise. win is the slice the
// wheel stops on, or -1 for a still wheel.
func buildWheel(labels []string, win int) *wheelView {
	n := len(labels)
	w := &wheelView{End: "0"}
	if n == 0 {
		return w
	}
	seg := 360.0 / float64(n)
	size := 18
	switch {
	case n > 8:
		size = 12
	case n > 4:
		size = 15
	}
	point := func(deg, r float64) (float64, float64) {
		rad := deg * math.Pi / 180
		return wheelC + r*math.Cos(rad), wheelC + r*math.Sin(rad)
	}
	for i, label := range labels {
		a0 := -90 + float64(i)*seg
		mid := a0 + seg/2
		x0, y0 := point(a0, wheelR)
		x1, y1 := point(a0+seg, wheelR)
		large := 0
		if seg > 180 {
			large = 1
		}
		tx, ty := point(mid, wheelR*0.6)
		rot := mid
		if mid > 90 && mid < 270 {
			rot += 180 // keep labels on the left half upright
		}
		if utf8.RuneCountInString(label) > 14 {
			label = string([]rune(label)[:13]) + "…"
		}
		w.Segs = append(w.Segs, wheelSeg{
			Label: label,
			Path:  fmt.Sprintf("M200 200 L%.2f %.2f A190 190 0 %d 1 %.2f %.2f Z", x0, y0, large, x1, y1),
			TX:    fmt.Sprintf("%.2f", tx), TY: fmt.Sprintf("%.2f", ty), Rot: fmt.Sprintf("%.2f", rot),
			Win: i == win, FontSize: size, Whole: n == 1, Alternate: i%2 == 1,
		})
	}
	if win >= 0 {
		// Six full turns, then stop with the winner's middle under the pointer at the top.
		w.End = fmt.Sprintf("%.2f", 6*360-(float64(win)+0.5)*seg)
	}
	return w
}

// random picks a number in [0, n); tests replace Server.Random to make spins predictable.
func (s *Server) random(n int) int {
	if s.Random != nil {
		return s.Random(n)
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err) // the OS random source failing is not something to carry on from
	}
	return int(v.Int64())
}

// adminDraftSpin spins the captains' wheel: it lands on one of the captains the wheel has not named yet,
// who takes the next place in the order and picks next. The form carries how many places were decided,
// so a double click spins once.
func (s *Server) adminDraftSpin(c fiber.Ctx) error {
	expect, _ := strconv.Atoi(c.FormValue("spun"))
	var spin models.WheelSpin
	var label string
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		state, err := loadDraft(tx)
		if err != nil {
			return err
		}
		if !state.NeedSpin || expect != state.Spun {
			return errConflict
		}
		left := unplaced(state.Teams)
		won := left[s.random(len(left))]
		ids := make([]string, len(left))
		for i, t := range left {
			ids[i] = strconv.FormatUint(uint64(t.ID), 10)
		}
		order := state.Spun + 1
		if err := tx.Model(&models.Team{}).Where("id = ?", won.ID).Update("draft_order", order).Error; err != nil {
			return err
		}
		// The first spin starts the draft: the pots are cut from the pool as it is now, for the teams there
		// are, and kept, so later registrations and level changes do not move anyone.
		if state.Spun == 0 {
			if err := tx.Model(&models.Player{}).Where("draft_pot <> 0").Update("draft_pot", 0).Error; err != nil {
				return err
			}
			for i, m := range state.Pool {
				if pot := potFor(i, len(state.Teams), state.Pots()); pot > 0 {
					if err := tx.Model(&models.Player{}).Where("id = ?", m.PlayerID).Update("draft_pot", pot).Error; err != nil {
						return err
					}
				}
			}
		}
		spin = models.WheelSpin{TournamentID: state.Tournament.ID, TeamID: won.ID, Order: order, Candidates: strings.Join(ids, ","), SpunBy: organizer(c), SpunAt: s.Now()}
		label = won.Label()
		return tx.Create(&spin).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("team", spin.TeamID).Int("order", spin.Order).Msg("Wheel spun")
		// Post once the wheel has stopped on every screen, so Discord does not give the result away.
		go func() {
			time.Sleep(wheelTurn + wheelSettle)
			s.postDraft(fmt.Sprintf("🎡 Хүрд: **%d-р ээлж** → %s", spin.Order, discordEscape(label)))
		}()
	}
	if err == nil {
		return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/draft")
	}
	return s.draftResult(c, err)
}
