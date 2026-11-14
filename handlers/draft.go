package handlers

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// draftMember is one player on a draft team, as the boards show them.
type draftMember struct {
	PlayerID uint
	Name     string
	Level    *int
	Round    int // 0 is the captain
	Location string
	Pick     int // overall pick number; 0 for captains and the pool
}

type draftTeam struct {
	models.Team
	Members  []draftMember // captain first, then in pick order
	Total    int           // sum of the members' levels
	Upcoming []int         // numbers of the picks still to come for this team
}

// recentPick is one line of the pick ticker.
type recentPick struct {
	PickNo int
	Team   string
	Player string
	Level  *int
	MadeAt time.Time
}

// railStep is one pick in the snake order strip: which team (by wheel order) makes it, and whether it is done.
type railStep struct {
	No, Order  int
	Team       string
	State      string // "done", "now" or "next"
	RoundStart bool
}

// Label is the team's name, or its captain's until the captain names it.
func (t draftTeam) Label() string {
	if t.Name != "" {
		return t.Name
	}
	if len(t.Members) > 0 {
		return t.Members[0].Name + "-ийн баг"
	}
	return fmt.Sprintf("%d-р баг", t.DraftOrder)
}

// draftState is the whole draft as stored: teams in wheel order, the players still to pick, and whose turn it is.
type draftState struct {
	Tournament models.Tournament
	Teams      []draftTeam
	Pool       []draftMember // draft-ready players on no team, strongest first
	Picks      int           // picks made and not undone
	Turn       int           // index into Teams of the team to pick next; -1 when the draft is over
	Round      int           // round of the next pick, from 1
	PickNo     int           // number of the next pick, from 1
	Spread     int           // strongest team's level total minus the weakest's
	Total      int           // picks the whole draft will have
	Queue      []string      // the two teams picking after the current one
	Recent     []recentPick  // newest pick first, at most five
	Rail       []railStep
	FreshPick  int    // number of a pick made seconds ago, which the boards animate; set by the handler
	Version    string // changes whenever anything on the board does, so a poll can skip unchanged boards
}

func (d draftState) Started() bool { return d.Picks > 0 }

func (d draftState) Done() bool { return len(d.Teams) > 0 && d.Turn < 0 }

// TurnTeam is the team picking next, or nil before captains are set and after the last pick.
func (d draftState) TurnTeam() *draftTeam {
	if d.Turn < 0 || d.Turn >= len(d.Teams) {
		return nil
	}
	return &d.Teams[d.Turn]
}

// snakeIndex is the team, by wheel order, that makes pick number pick (from 0):
// A-B-C, then C-B-A, then A-B-C again.
func snakeIndex(pick, teams int) int {
	round, pos := pick/teams, pick%teams
	if round%2 == 1 {
		return teams - 1 - pos
	}
	return pos
}

// loadDraft reads the current tournament's draft; inside a transaction pass tx.
func loadDraft(db *gorm.DB) (draftState, error) {
	cup, err := models.CurrentTournament(db)
	if err != nil {
		return draftState{}, err
	}
	state := draftState{Tournament: cup, Turn: -1}

	var teams []models.Team
	if err := db.Where("tournament_id = ?", cup.ID).Order("draft_order").Find(&teams).Error; err != nil {
		return state, err
	}

	var members []struct {
		TeamID, PlayerID uint
		PickedRound      int
		DiscordUsername  string
		Level            *int
		Abroad           bool
		Region, Country  string
	}
	err = db.Table("team_members").
		Select("team_members.team_id, team_members.player_id, team_members.picked_round, players.discord_username, players.level, players.abroad, players.region, players.country").
		Joins("JOIN players ON players.id = team_members.player_id").
		Where("team_members.tournament_id = ?", cup.ID).
		Order("team_members.picked_round, team_members.id").
		Scan(&members).Error
	if err != nil {
		return state, err
	}

	for _, t := range teams {
		team := draftTeam{Team: t}
		for _, m := range members {
			if m.TeamID != t.ID {
				continue
			}
			team.Members = append(team.Members, draftMember{m.PlayerID, m.DiscordUsername, m.Level, m.PickedRound, rules.RegionLabel(m.Abroad, m.Region, m.Country), 0})
			if m.Level != nil {
				team.Total += *m.Level
			}
		}
		state.Teams = append(state.Teams, team)
	}

	var picks []models.DraftPick
	if err := db.Where("tournament_id = ?", cup.ID).Order("pick_no, id").Find(&picks).Error; err != nil {
		return state, err
	}
	pickOf := map[uint]models.DraftPick{}
	for _, p := range picks {
		if p.UndoneAt == nil {
			pickOf[p.PlayerID] = p
		}
	}
	state.Picks = len(pickOf)
	for t := range state.Teams {
		for m := range state.Teams[t].Members {
			member := &state.Teams[t].Members[m]
			if p, ok := pickOf[member.PlayerID]; ok && member.Round > 0 {
				member.Pick = p.PickNo
			}
		}
	}

	var pool []models.Player
	err = db.Where("status = ? AND review = ? AND level IS NOT NULL", rules.StatusCompleted, rules.ReviewOK).
		Where("id NOT IN (?)", db.Model(&models.TeamMember{}).Select("player_id").Where("tournament_id = ?", cup.ID)).
		Order("level DESC, discord_username").
		Find(&pool).Error
	if err != nil {
		return state, err
	}
	for _, p := range pool {
		state.Pool = append(state.Pool, draftMember{p.ID, p.DiscordUsername, p.Level, 0, rules.RegionLabel(p.Abroad, p.Region, p.Country), 0})
	}

	if n := len(state.Teams); n > 0 {
		lo, hi := state.Teams[0].Total, state.Teams[0].Total
		for _, t := range state.Teams {
			lo, hi = min(lo, t.Total), max(hi, t.Total)
		}
		state.Spread = hi - lo

		// Every round gives each team one player, so teams fill together; a short pool ends the draft early.
		state.Total = min(n*(cup.TeamSize-1), state.Picks+len(state.Pool))
		if state.Picks < state.Total {
			state.Turn = snakeIndex(state.Picks, n)
			state.Round = state.Picks/n + 1
			state.PickNo = state.Picks + 1
		}
		for k := range state.Total {
			team := snakeIndex(k, n)
			step := railStep{No: k + 1, Order: team + 1, Team: state.Teams[team].Label(), State: "next", RoundStart: k > 0 && k%n == 0}
			switch {
			case k < state.Picks:
				step.State = "done"
			case k == state.Picks:
				step.State = "now"
			}
			if k >= state.Picks {
				state.Teams[team].Upcoming = append(state.Teams[team].Upcoming, k+1)
			}
			if k > state.Picks && k <= state.Picks+2 {
				state.Queue = append(state.Queue, state.Teams[team].Label())
			}
			state.Rail = append(state.Rail, step)
		}
	}

	byPlayer := map[uint]draftMember{}
	teamOf := map[uint]string{}
	var newest time.Time
	for _, t := range state.Teams {
		for _, m := range t.Members {
			byPlayer[m.PlayerID], teamOf[m.PlayerID] = m, t.Label()
		}
		if t.UpdatedAt.After(newest) {
			newest = t.UpdatedAt
		}
	}
	for i := len(picks) - 1; i >= 0 && len(state.Recent) < 5; i-- {
		p := picks[i]
		if p.UndoneAt != nil {
			continue
		}
		m := byPlayer[p.PlayerID]
		state.Recent = append(state.Recent, recentPick{p.PickNo, teamOf[p.PlayerID], m.Name, m.Level, p.MadeAt})
	}
	state.Version = fmt.Sprintf("%d.%d.%d.%d", len(picks), len(state.Teams), len(state.Pool), newest.UnixNano())
	return state, nil
}

// markFresh flags the newest pick if it was made in the last few seconds, so only that pick animates in.
func (d *draftState) markFresh(now time.Time) {
	if len(d.Recent) > 0 && now.Sub(d.Recent[0].MadeAt) < 10*time.Second {
		d.FreshPick = d.Recent[0].PickNo
	}
}

// levelBand groups levels for the badge colour: 1–3, 4–6, 7–8, 9–10.
func levelBand(level *int) int {
	switch {
	case level == nil:
		return 0
	case *level >= 9:
		return 4
	case *level >= 7:
		return 3
	case *level >= 4:
		return 2
	}
	return 1
}

// adminDraftPage is the organizers' draft board.
type adminDraftPage struct {
	CSRF       string
	Draft      draftState
	Candidates []draftMember // players who can captain: draft-ready and not picked
	Captains   []uint        // captain choice per row, in wheel order
	Levels     []int
	Locations  []string
	Level      string
	Location   string
	Pool       []draftMember // the pool after the level and location filters
}

func (s *Server) adminDraft(c fiber.Ctx) error {
	csrf, _ := c.Locals("csrf").(string)
	state, err := loadDraft(s.DB)
	if err != nil {
		return err
	}
	page := adminDraftPage{CSRF: csrf, Draft: state, Level: c.Query("lvl"), Location: c.Query("loc")}
	for level := rules.LevelMax; level >= rules.LevelMin; level-- {
		page.Levels = append(page.Levels, level)
	}

	// Captains can be chosen from anyone draft-ready, marked captains first.
	var ready []models.Player
	err = s.DB.Where("status = ? AND review = ? AND level IS NOT NULL", rules.StatusCompleted, rules.ReviewOK).
		Order("captain DESC, level DESC, discord_username").Find(&ready).Error
	if err != nil {
		return err
	}
	marked := 0
	for _, p := range ready {
		page.Candidates = append(page.Candidates, draftMember{p.ID, p.DiscordUsername, p.Level, 0, rules.RegionLabel(p.Abroad, p.Region, p.Country), 0})
		if p.Captain {
			marked++
		}
	}
	if len(state.Teams) > 0 {
		for _, t := range state.Teams {
			page.Captains = append(page.Captains, t.CaptainPlayerID)
		}
	} else {
		rows := len(ready) / state.Tournament.TeamSize
		if n, err := strconv.Atoi(c.Query("n")); err == nil && n >= 2 && n <= len(ready) {
			rows = n
		}
		for i := range max(rows, 2) {
			id := uint(0)
			if i < marked {
				id = ready[i].ID
			}
			page.Captains = append(page.Captains, id)
		}
	}

	seen := map[string]bool{}
	for _, p := range state.Pool {
		if !seen[p.Location] {
			seen[p.Location] = true
			page.Locations = append(page.Locations, p.Location)
		}
		if page.Level != "" && (p.Level == nil || strconv.Itoa(*p.Level) != page.Level) {
			continue
		}
		if page.Location != "" && p.Location != page.Location {
			continue
		}
		page.Pool = append(page.Pool, p)
	}
	slices.Sort(page.Locations)

	return s.render(c, "admindraft", page)
}

// adminDraftCaptains sets the captains in the wheel's order, which makes one team each.
// It replaces earlier captains, but only until the first pick.
func (s *Server) adminDraftCaptains(c fiber.Ctx) error {
	var ids []uint
	seen := map[uint]bool{}
	for _, raw := range c.Request().PostArgs().PeekMulti("captain") {
		id := parseID(string(raw))
		if id == 0 {
			continue
		}
		if seen[id] {
			return c.Status(fiber.StatusUnprocessableEntity).SendString("Нэг тоглогчийг хоёр удаа ахлагч болгосон байна.")
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) < 2 {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Дор хаяж 2 ахлагч сонгоно уу.")
	}

	err := s.DB.Transaction(func(tx *gorm.DB) error {
		state, err := loadDraft(tx)
		if err != nil {
			return err
		}
		if state.Started() {
			return errConflict
		}
		var captains []models.Player
		if err := tx.Where("id IN ?", ids).Find(&captains).Error; err != nil {
			return err
		}
		if len(captains) != len(ids) || slices.ContainsFunc(captains, func(p models.Player) bool { return !rules.DraftReady(p.Status, p.Review, p.Level) }) {
			return errNotReady
		}

		cup := state.Tournament.ID
		if err := tx.Where("tournament_id = ?", cup).Delete(&models.TeamMember{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tournament_id = ?", cup).Delete(&models.Team{}).Error; err != nil {
			return err
		}
		for i, id := range ids {
			team := models.Team{TournamentID: cup, CaptainPlayerID: id, DraftOrder: i + 1}
			if err := tx.Create(&team).Error; err != nil {
				return err
			}
			if err := tx.Create(&models.TeamMember{TournamentID: cup, TeamID: team.ID, PlayerID: id}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errNotReady) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Ахлагч бүр draft-д бэлэн тоглогч байх ёстой.")
	}
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Any("captains", ids).Msg("Draft captains set")
	}
	return s.draftResult(c, err)
}

var errNotReady = errors.New("not draft ready")

// adminDraftPick gives the player to the team whose turn it is. The form carries the pick number the
// organizer saw, so a double click or a second organizer's stale page cannot make an extra pick.
func (s *Server) adminDraftPick(c fiber.Ctx) error {
	playerID := parseID(c.FormValue("player_id"))
	expect, _ := strconv.Atoi(c.FormValue("pick"))

	var pick models.DraftPick
	var team draftTeam
	var player draftMember
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		state, err := loadDraft(tx)
		if err != nil {
			return err
		}
		turn := state.TurnTeam()
		if turn == nil || expect != state.PickNo {
			return errConflict
		}
		i := slices.IndexFunc(state.Pool, func(p draftMember) bool { return p.PlayerID == playerID })
		if i < 0 {
			return errConflict
		}
		team, player = *turn, state.Pool[i]
		pick = models.DraftPick{
			TournamentID: state.Tournament.ID, Round: state.Round, PickNo: state.PickNo,
			TeamID: turn.ID, PlayerID: playerID, MadeBy: organizer(c), MadeAt: s.Now(),
		}
		if err := tx.Create(&pick).Error; err != nil {
			return err
		}
		return tx.Create(&models.TeamMember{TournamentID: state.Tournament.ID, TeamID: turn.ID, PlayerID: playerID, PickedRound: state.Round}).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Int("pick", pick.PickNo).Uint("team", team.ID).Uint("player", playerID).Msg("Draft pick")
		go s.postDraft(pickMessage(pick.PickNo, team.Label(), player))
	}
	return s.draftResult(c, err)
}

// adminDraftUndo takes back the last pick; the form carries its number, so a double click undoes one pick only.
func (s *Server) adminDraftUndo(c fiber.Ctx) error {
	expect, _ := strconv.Atoi(c.FormValue("pick"))

	var pick models.DraftPick
	var name string
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		cup, err := models.CurrentTournament(tx)
		if err != nil {
			return err
		}
		err = tx.Where("tournament_id = ? AND undone_at IS NULL", cup.ID).Order("pick_no DESC").First(&pick).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && pick.PickNo != expect) {
			return errConflict
		}
		if err != nil {
			return err
		}
		var player models.Player
		if err := tx.Select("discord_username").First(&player, pick.PlayerID).Error; err != nil {
			return err
		}
		name = player.DiscordUsername
		if err := tx.Model(&pick).Update("undone_at", s.Now()).Error; err != nil {
			return err
		}
		return tx.Where("tournament_id = ? AND player_id = ? AND picked_round > 0", cup.ID, pick.PlayerID).Delete(&models.TeamMember{}).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Int("pick", pick.PickNo).Uint("player", pick.PlayerID).Msg("Draft pick undone")
		go s.postDraft(fmt.Sprintf("↩️ %d-р сонголтыг буцаалаа (%s)", pick.PickNo, discordEscape(name)))
	}
	return s.draftResult(c, err)
}

func (s *Server) draftResult(c fiber.Ctx, err error) error {
	switch {
	case err == nil:
		back := "/admin/draft"
		if q := draftFilters(c); q != "" {
			back += "?" + q
		}
		back += "#pool" // land on the pool, under the sticky turn plate
		return c.Redirect().Status(fiber.StatusSeeOther).To(back)
	case errors.Is(err, errConflict):
		return c.Status(fiber.StatusConflict).SendString("Draft өөрчлөгдсөн байна. Хуудсаа шинэчилнэ үү.")
	}
	return err
}

// draftFilters keeps the pool filters across a pick.
func draftFilters(c fiber.Ctx) string {
	var parts []string
	for _, key := range []string{"lvl", "loc"} {
		if v := c.FormValue(key); v != "" {
			parts = append(parts, key+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// postDraft posts to the draft channel; a failure only loses the message, the pick is saved.
func (s *Server) postDraft(content string) {
	if s.DraftChannel == "" {
		return
	}
	if err := s.Discord.PostMessage(s.DraftChannel, content); err != nil {
		log.Error().Err(err).Msg("Draft post failed")
	}
}

// pickMessage is the draft channel's line for one pick.
func pickMessage(pickNo int, team string, player draftMember) string {
	msg := fmt.Sprintf("🎯 **%d-р сонголт** · %s → **%s**", pickNo, discordEscape(team), discordEscape(player.Name))
	if player.Level != nil {
		msg += fmt.Sprintf(" (түвшин %d)", *player.Level)
	}
	return msg
}

// discordEscape stops a username like "glsn._" from turning the rest of a message italic.
var discordEscape = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, ">", `\>`, "#", `\#`, "@", "@​").Replace

// publicDraft is what anyone sees of the draft: names, levels and locations only.
type publicDraft struct {
	Draft draftState
	OBS   bool
}

// draft is the public draft board; ?obs=1 drops the header for a stream overlay.
func (s *Server) draft(c fiber.Ctx) error {
	state, err := loadDraft(s.DB)
	if err != nil {
		return err
	}
	state.markFresh(s.Now())
	c.Set("Cache-Control", "no-cache")
	return s.render(c, "draft", publicDraft{Draft: state, OBS: c.Query("obs") == "1"})
}

// draftBoard is the part of the public board htmx refreshes every few seconds.
func (s *Server) draftBoard(c fiber.Ctx) error {
	state, err := loadDraft(s.DB)
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	// htmx leaves the page alone on 204, so an unchanged board neither flickers nor replays its animation.
	if c.Query("v") == state.Version {
		return c.SendStatus(fiber.StatusNoContent)
	}
	state.markFresh(s.Now())
	return s.render(c, "draftboard", publicDraft{Draft: state, OBS: c.Query("obs") == "1"})
}

// teamCardData is one team card: the team, whether it picks next, and its empty slots.
type teamCardData struct {
	Team   draftTeam
	Turn   bool
	PickNo int // the pick being made now, to mark this team's next slot
	Fresh  int
	Empty  []struct{} // slots no pick will fill
	Power  int        // level total as a percentage of the strongest possible team
}

func teamCard(d draftState, i int) teamCardData {
	t := d.Teams[i]
	size := max(d.Tournament.TeamSize, len(t.Members))
	return teamCardData{
		Team: t, Turn: i == d.Turn, PickNo: d.PickNo, Fresh: d.FreshPick,
		Empty: make([]struct{}, max(size-len(t.Members)-len(t.Upcoming), 0)),
		Power: min(100, t.Total*100/max(size*10, 1)),
	}
}

// teamCardOf is a team card outside a live draft: no turn marker, no empty slots.
func teamCardOf(t *draftTeam) teamCardData {
	return teamCardData{Team: *t, Power: min(100, t.Total*100/max(len(t.Members)*10, 1))}
}

// byTotal orders teams strongest first, then by wheel order; the bracket seeds from it.
func byTotal(a, b draftTeam) int {
	return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.DraftOrder, b.DraftOrder))
}
