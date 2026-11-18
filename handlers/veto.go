package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"slices"
	"strings"
	"time"

	"lunanne-esports/models"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// The web map veto: the two captains ban and pick maps on the match page before the match, each on their
// own turn. When the server loads the match, MatchZy gets the maps and sides and runs no veto of its own.

// vetoTurn is one step of a veto order: which team acts and how.
type vetoTurn struct {
	Side   int    // 1 or 2: the match's team 1 or team 2
	Action string // "order" (the higher seed chooses to start or not), "ban", "pick", or "side": choose CT or T on the map picked just before
}

// vetoOrder is the veto for each best-of the cup plays, after ESL Pro Tour's (FACEIT's «EPT veto»), with Side
// 1 for team A, who starts, and 2 for team B. BO1: A removes one map, B two, A two, B one, and the last map is
// played. BO3: ban, ban, pick (the other team choosing its side on it), pick (the same), ban, ban, and the
// decider. Sides on the last map go to a knife round.
var vetoOrder = map[int][]vetoTurn{
	1: {{1, "ban"}, {2, "ban"}, {2, "ban"}, {1, "ban"}, {1, "ban"}, {2, "ban"}},
	3: {{1, "ban"}, {2, "ban"}, {1, "pick"}, {2, "side"}, {2, "pick"}, {1, "side"}, {1, "ban"}, {2, "ban"}},
}

// vetoChooser is the match's higher seed (1 or 2), who chooses whether to be team A or team B; team 1 when the
// seeds don't say.
func vetoChooser(m *matchView) int {
	if m.Team1 != nil && m.Team2 != nil && m.Team2.Seed > 0 && (m.Team1.Seed == 0 || m.Team2.Seed < m.Team1.Seed) {
		return 2
	}
	return 1
}

// vetoTurns is the whole veto of a match: the higher seed's order choice, then the best-of's order with teams A
// and B as that choice made them (A is the chooser until it is made).
func vetoTurns(bestOf, chooser int, steps []models.VetoStep) []vetoTurn {
	a := chooser
	if len(steps) > 0 && steps[0].Action == "order" && steps[0].Choice == "second" {
		a = 3 - chooser
	}
	out := []vetoTurn{{chooser, "order"}}
	for _, t := range vetoOrder[bestOf] {
		side := a
		if t.Side == 2 {
			side = 3 - a
		}
		out = append(out, vetoTurn{side, t.Action})
	}
	return out
}

// vetoGrace is how long before the start the veto has to be finished, and the least time captains get after
// it opens, before the site makes the remaining steps at random.
const vetoGrace = 10 * time.Minute

// vetoView is a match's web veto as the pages and the MatchZy config use it.
type vetoView struct {
	Steps    []models.VetoStep
	Turn     *vetoTurn // the step to make; nil when the veto is done or locked
	N        int       // the next step's number
	Left     []string  // the pool's maps not banned or picked yet, in pool order
	Done     bool
	Locked   bool // the server loaded the match, or it is over: no more steps
	Served   bool // the server loaded the match
	Deadline *time.Time
	order    []vetoTurn
	now      time.Time
}

// Remain is the time left before the deadline, written as the page's clock writes it: 12:05, 2:03:04, or
// 1 өдөр 3 цаг; "" without a deadline.
func (v *vetoView) Remain() string {
	if v.Deadline == nil {
		return ""
	}
	s := max(int(v.Deadline.Sub(v.now).Round(time.Second)/time.Second), 0)
	d, h, m := s/86400, s%86400/3600, s%3600/60
	s %= 60
	switch {
	case d > 0:
		return fmt.Sprintf("%d өдөр %d цаг", d, h)
	case h > 0:
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// MatchZy is the finished veto as MatchZy takes it: the maps in play order and each map's sides.
func (v *vetoView) MatchZy() (maps, sides []string) {
	for _, s := range v.Steps {
		switch s.Action {
		case "pick":
			maps = append(maps, s.Map)
		case "side":
			sides = append(sides, fmt.Sprintf("team%d_%s", s.Side, s.Choice))
		}
	}
	return append(maps, v.Left...), append(sides, "knife")
}

// LastAction is the latest step's action ("ban", "pick" or "side"), "" before the first; the page plays its
// sound when a new step arrives.
func (v *vetoView) LastAction() string {
	if len(v.Steps) == 0 {
		return ""
	}
	return v.Steps[len(v.Steps)-1].Action
}

// Plays is the finished veto's maps in play order.
func (v *vetoView) Plays() []string {
	maps, _ := v.MatchZy()
	return maps
}

// fill works out what is left and whose turn it is from the steps.
func (v *vetoView) fill() {
	used := map[string]bool{}
	for _, s := range v.Steps {
		if s.Action == "ban" || s.Action == "pick" {
			used[s.Map] = true
		}
	}
	v.Left = nil
	for _, m := range mapPool {
		if !used[m] {
			v.Left = append(v.Left, m)
		}
	}
	v.N = len(v.Steps)
	v.Done = v.N >= len(v.order)
	v.Turn = nil
	if !v.Done && !v.Locked {
		t := v.order[v.N]
		v.Turn = &t
	}
}

// loadVeto is the match's web veto; nil when the match has none (not best of 1 or 3, or a team missing).
// It opens the veto the first time it sees the match with both teams, starts it over when the teams changed,
// and past the deadline makes the remaining steps at random.
func (s *Server) loadVeto(tx *gorm.DB, m *matchView) (*vetoView, error) {
	if m == nil || m.Team1 == nil || m.Team2 == nil || (m.Status != models.MatchReady && m.Status != models.MatchDone) {
		return nil, nil
	}
	if _, ok := vetoOrder[m.BestOf]; !ok {
		return nil, nil
	}
	chooser := vetoChooser(m)
	now := s.Now()
	var rows []models.MatchVeto
	if err := tx.Where("match_id = ?", m.ID).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	var row models.MatchVeto
	switch {
	case len(rows) == 0:
		row = models.MatchVeto{MatchID: m.ID, Team1ID: m.Team1.ID, Team2ID: m.Team2.ID, OpenedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			return nil, err
		}
	case rows[0].Team1ID != m.Team1.ID || rows[0].Team2ID != m.Team2.ID:
		row = rows[0]
		if err := tx.Where("match_id = ?", m.ID).Delete(&models.VetoStep{}).Error; err != nil {
			return nil, err
		}
		row.Team1ID, row.Team2ID, row.OpenedAt, row.ServedAt = m.Team1.ID, m.Team2.ID, now, nil
		if err := tx.Select("*").Save(&row).Error; err != nil {
			return nil, err
		}
	default:
		row = rows[0]
	}
	v := &vetoView{Served: row.ServedAt != nil, now: now}
	v.Locked = v.Served || m.Status == models.MatchDone
	if err := tx.Where("match_id = ?", m.ID).Order("n").Find(&v.Steps).Error; err != nil {
		return nil, err
	}
	v.order = vetoTurns(m.BestOf, chooser, v.Steps)
	if m.ScheduledAt != nil {
		d := m.ScheduledAt.Add(-vetoGrace)
		if open := row.OpenedAt.Add(vetoGrace); open.After(d) {
			d = open
		}
		v.Deadline = &d
	}
	v.fill()
	if v.Locked || v.Done || v.Deadline == nil || !now.After(*v.Deadline) {
		return v, nil
	}
	for !v.Done {
		turn := v.order[v.N]
		step := models.VetoStep{MatchID: m.ID, N: v.N, Side: turn.Side, Action: turn.Action, By: "random"}
		switch turn.Action {
		case "order":
			step.Choice = []string{"first", "second"}[s.random(2)]
		case "side":
			step.Map, step.Choice = v.Steps[v.N-1].Map, []string{"ct", "t"}[s.random(2)]
		default:
			step.Map = v.Left[s.random(len(v.Left))]
		}
		if err := tx.Create(&step).Error; err != nil {
			return nil, stepConflict(err)
		}
		v.Steps = append(v.Steps, step)
		v.order = vetoTurns(m.BestOf, chooser, v.Steps)
		v.fill()
	}
	return v, nil
}

// vetoMove makes step n for side: a map to ban or pick, or "ct" / "t" on a side step. A stale or locked
// veto, or a choice the step cannot take, is errConflict; the other team's turn is errNotYourTurn.
func (s *Server) vetoMove(tx *gorm.DB, m *matchView, side, n int, choice, by string) error {
	v, err := s.loadVeto(tx, m)
	if err != nil {
		return err
	}
	if v == nil || v.Turn == nil || n != v.N {
		return errConflict
	}
	if side != v.Turn.Side {
		return errNotYourTurn
	}
	step := models.VetoStep{MatchID: m.ID, N: n, Side: side, Action: v.Turn.Action, By: by}
	switch v.Turn.Action {
	case "order":
		if choice != "first" && choice != "second" {
			return errConflict
		}
		step.Choice = choice
	case "side":
		if choice != "ct" && choice != "t" {
			return errConflict
		}
		step.Map, step.Choice = v.Steps[n-1].Map, choice
	default:
		if !slices.Contains(v.Left, choice) {
			return errConflict
		}
		step.Map = choice
	}
	return stepConflict(tx.Create(&step).Error)
}

// vetoRestart deletes the match's steps and opens its veto again, unlocked; the server has to load the match
// again to get the new veto.
func (s *Server) vetoRestart(tx *gorm.DB, m *matchView) error {
	v, err := s.loadVeto(tx, m)
	if err != nil {
		return err
	}
	if v == nil || m.Status == models.MatchDone {
		return errConflict
	}
	if err := tx.Where("match_id = ?", m.ID).Delete(&models.VetoStep{}).Error; err != nil {
		return err
	}
	return tx.Model(&models.MatchVeto{}).Where("match_id = ?", m.ID).
		Updates(map[string]any{"opened_at": s.Now(), "served_at": nil}).Error
}

// stepConflict turns a second step with the same number, made by a racing request, into errConflict.
func stepConflict(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return errConflict
	}
	return err
}

// attachVeto puts each match's web veto on the bracket; reading it opens a new veto and makes any random
// steps that are due. The version changes with every step, so the polling pages refresh.
func (s *Server) attachVeto(b *bracketState) error {
	var err error
	var stamp strings.Builder
	b.eachMatch(func(m *matchView) {
		if err != nil || m.Team1 == nil || m.Team2 == nil {
			return
		}
		err = s.DB.Transaction(func(tx *gorm.DB) error {
			v, err := s.loadVeto(tx, m)
			m.Veto = v
			return err
		})
		if m.Veto != nil {
			fmt.Fprintf(&stamp, ".v%d:%d:%t", m.ID, m.Veto.N, m.Veto.Served)
		}
	})
	b.Version += stamp.String()
	return err
}

// captainSide is 1 or 2 when player captains that team of the match; 0 otherwise.
func (s *Server) captainSide(m *matchView, player uint) (int, error) {
	if m.Team1 == nil || m.Team2 == nil {
		return 0, nil
	}
	var teams []models.Team
	if err := s.DB.Where("id IN ?", []uint{m.Team1.ID, m.Team2.ID}).Find(&teams).Error; err != nil {
		return 0, err
	}
	for _, t := range teams {
		if t.CaptainPlayerID == player {
			if t.ID == m.Team1.ID {
				return 1, nil
			}
			return 2, nil
		}
	}
	return 0, nil
}

// captainVeto makes the step the form names for the signed-in captain whose turn it is.
func (s *Server) captainVeto(c fiber.Ctx) error {
	me, session := s.Current(c)
	if me == nil || !s.checkCSRF(c, session) {
		return c.SendStatus(fiber.StatusForbidden)
	}
	b, err := loadBracket(s.DB)
	if err != nil {
		return err
	}
	m := b.findMatch(fiber.Params[uint](c, "id"))
	if m == nil {
		return c.SendStatus(fiber.StatusNotFound)
	}
	side, err := s.captainSide(m, me.ID)
	if err != nil {
		return err
	}
	admin := s.Admins[me.DiscordID]
	if side == 0 && !admin {
		return c.Status(fiber.StatusForbidden).SendString("Та энэ тоглолтын ахлагч биш.")
	}
	n, _ := strconv.Atoi(c.FormValue("n"))
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if side == 0 { // an organizer acts for the team on turn
			v, err := s.loadVeto(tx, m)
			if err != nil {
				return err
			}
			if v == nil || v.Turn == nil {
				return errConflict
			}
			side = v.Turn.Side
		}
		return s.vetoMove(tx, m, side, n, c.FormValue("choice"), me.DiscordID)
	})
	switch {
	case err == nil:
		s.hub.notify(m.ID)
	case errors.Is(err, errNotYourTurn):
		return c.Status(fiber.StatusForbidden).SendString("Одоо таны ээлж биш байна.")
	case errors.Is(err, errConflict):
		// A double click or a stale page: the step is made or the veto moved on; the page shows where it is.
	default:
		return err
	}
	if c.Get("HX-Request") == "" {
		return c.Redirect().Status(fiber.StatusSeeOther).To(fmt.Sprintf("/matches/%d", m.ID))
	}
	page, err := s.loadMatchPage(m.ID, me)
	if err != nil {
		return err
	}
	page.CSRF = session.CSRFToken
	c.Set("Cache-Control", "no-store")
	return s.render(c, "matchboard", page)
}

// adminVeto makes the current step for the team whose turn it is, for a captain who cannot.
func (s *Server) adminVeto(c fiber.Ctx) error {
	n, _ := strconv.Atoi(c.FormValue("n"))
	err := s.adminVetoDo(c, func(tx *gorm.DB, m *matchView, v *vetoView) error {
		if v.Turn == nil {
			return errConflict
		}
		return s.vetoMove(tx, m, v.Turn.Side, n, c.FormValue("choice"), organizer(c))
	})
	if err == nil {
		s.hub.notify(fiber.Params[uint](c, "id"))
	}
	return s.vetoResult(c, err)
}

// vetoResult answers an organizer's veto form: a stale page says the veto moved on, not the bracket.
func (s *Server) vetoResult(c fiber.Ctx, err error) error {
	if errors.Is(err, errConflict) {
		return c.Status(fiber.StatusConflict).SendString("Veto өөрчлөгдсөн байна. Хуудсаа шинэчилнэ үү.")
	}
	return s.bracketResult(c, err)
}

// adminVetoRestart deletes a match's veto steps and opens it again; it needs a note, like clearing a result.
func (s *Server) adminVetoRestart(c fiber.Ctx) error {
	note := strings.TrimSpace(c.FormValue("note"))
	if note == "" {
		return s.bracketResult(c, errNoteRequired)
	}
	err := s.adminVetoDo(c, func(tx *gorm.DB, m *matchView, _ *vetoView) error { return s.vetoRestart(tx, m) })
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("match", fiber.Params[uint](c, "id")).Str("note", note).Msg("Veto restarted")
		s.hub.notify(fiber.Params[uint](c, "id"))
	}
	return s.vetoResult(c, err)
}

// adminVetoDo runs act on the form's match and its veto in one transaction.
func (s *Server) adminVetoDo(c fiber.Ctx, act func(tx *gorm.DB, m *matchView, v *vetoView) error) error {
	b, err := loadBracket(s.DB)
	if err != nil {
		return err
	}
	m := b.findMatch(fiber.Params[uint](c, "id"))
	if m == nil {
		return gorm.ErrRecordNotFound
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		v, err := s.loadVeto(tx, m)
		if err != nil {
			return err
		}
		if v == nil {
			return errConflict
		}
		return act(tx, m, v)
	})
}

// vetoCard is one pool map on the veto board: still open, banned, picked (with the side the other team took
// on it), or the map left to play.
type vetoCard struct {
	Map        string
	State      string // "open", "ban", "pick" or "decider"
	N          int    // the step that banned or picked it, from 1; 0 when open
	Side       int    // the team that banned or picked it
	Random     bool   // the site made that step at the deadline
	SideBy     int    // on a picked map: the team that chose its side
	SideChoice string // "ct" or "t"
	New        bool   // the latest step touched it: the board flashes it once
}

// Cards is the pool in pool order with what the veto did to each map.
func (v *vetoView) Cards() []vetoCard {
	cards := make([]vetoCard, len(mapPool))
	at := map[string]int{}
	for i, m := range mapPool {
		cards[i] = vetoCard{Map: m, State: "open"}
		at[m] = i
	}
	first := 0 // the order choice is no ban or pick: the board counts from the step after it
	if len(v.Steps) > 0 && v.Steps[0].Action == "order" {
		first = 1
	}
	for n, s := range v.Steps {
		i, ok := at[s.Map]
		if !ok {
			continue
		}
		c := &cards[i]
		c.New = n == len(v.Steps)-1
		if s.Action == "side" {
			c.SideBy, c.SideChoice = s.Side, s.Choice
			continue
		}
		c.State, c.N, c.Side, c.Random = s.Action, s.N+1-first, s.Side, s.By == "random"
	}
	if v.Done {
		for _, m := range v.Left {
			cards[at[m]].State = "decider"
		}
	}
	return cards
}

// mapHue tints each map's card on the veto board, after the colours its setting is known by.
func mapHue(name string) int {
	return map[string]int{"de_ancient": 150, "de_anubis": 38, "de_cache": 95, "de_dust2": 30, "de_inferno": 12,
		"de_mirage": 48, "de_nuke": 200}[name]
}
