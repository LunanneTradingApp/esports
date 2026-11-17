package handlers

import (
	"cmp"
	"errors"
	"fmt"
	"math"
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
	Name     string // the server name, else the Discord username
	Level    *int
	Round    int // 0 is the captain
	Location string
	Pick     int    // overall pick number; 0 for captains and the pool
	Username string // Discord username
	Steam    string // Steam name
	Avatar   string // image URL, Discord's first; "" shows the initial
	SteamURL string // Steam profile link
	Faceit   string // FACEIT profile link; "" when unknown
	Pot      int    // the player's pot while unpicked: 1 = strongest; 0 = no pot (ready only after the first spin)
}

// memberOf builds a board entry from a player's stored names and pictures.
func memberOf(p models.Player, round int) draftMember {
	return draftMember{
		PlayerID: p.ID, Name: shownName(p.DiscordName, p.DiscordUsername), Level: p.Level, Round: round,
		Location: rules.RegionLabel(p.Abroad, p.Region, p.Country),
		Username: p.DiscordUsername, Steam: p.SteamName, Avatar: shownAvatar(p.DiscordAvatar, p.SteamAvatar, p.DiscordID),
		SteamURL: savedSteam(&p), Faceit: faceitURL(p.FaceitNick), Pot: p.DraftPot,
	}
}

// potFor is the pot of the player at index in the pool, strongest first: the pool is cut into pots of one
// player per team, one pot per pick round. Players past the last full pot join the last pot, so the draft
// itself decides who is left over: nobody is set aside before it.
func potFor(index, teams, pots int) int {
	if teams <= 0 || pots <= 0 {
		return 0
	}
	return min(index/teams+1, pots)
}

// Pots is how many pots the draft has: one per pick round.
func (d draftState) Pots() int { return max(d.Tournament.TeamSize-1, 0) }

// PotLimit is the weakest pot a captain may pick from now: the round's pot, which also lets them take a
// player left over in an earlier pot (only an out-of-pot pick by the organizer leaves one). When those pots
// are all empty it is the next pot that still has players; 0 when only reserve players are left.
func (d draftState) PotLimit() int {
	has := func(lo, hi int) bool {
		return slices.ContainsFunc(d.Pool, func(m draftMember) bool { return m.Pot >= lo && m.Pot <= hi })
	}
	if d.Round > 0 && has(1, d.Round) {
		return d.Round
	}
	for pot := d.Round + 1; pot <= d.Pots(); pot++ {
		if has(pot, pot) {
			return pot
		}
	}
	return 0
}

// CaptainMay reports whether a captain may pick m now; the organizer may pick anyone.
func (d draftState) CaptainMay(m draftMember) bool {
	limit := d.PotLimit()
	return limit == 0 || (m.Pot >= 1 && m.Pot <= limit)
}

// potGroup is one pot of unpicked players as the boards list them; No 0 is the reserve.
type potGroup struct {
	No      int
	Players []draftMember
	Current bool // the pot captains pick from now
}

// PotGroups lists the unpicked players pot by pot, strongest first, then the reserve; empty pots are left out.
func (d draftState) PotGroups() []potGroup {
	current := 0
	if d.Started() {
		current = d.PotLimit()
	}
	var out []potGroup
	for _, pot := range append(seq(d.Pots()), 0) {
		g := potGroup{No: pot, Current: pot != 0 && pot == current}
		for _, m := range d.Pool {
			if m.Pot == pot {
				g.Players = append(g.Players, m)
			}
		}
		if len(g.Players) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// wrongPotError refuses a captain's pick from outside the pots open to them.
type wrongPotError struct{ pot int }

func (e wrongPotError) Error() string {
	return fmt.Sprintf("Энэ тойрогт %d-р савнаас сонгоно.", e.pot)
}

type draftTeam struct {
	models.Team
	Members  []draftMember // captain first, then in pick order
	Total    int           // sum of the members' levels
	Upcoming []int         // numbers of the picks still to come for this team
	Hidden   bool          // the wheel is still turning towards this team, so its order is not shown yet
}

// AvgLevel is the members' mean level rounded to a whole level, for the team card's level badge. Players whose
// level is «?» are left out; a team with no known level gets «?» (LevelUnknown).
func (t draftTeam) AvgLevel() *int {
	sum, n := 0, 0
	for _, m := range t.Members {
		if m.Level != nil && *m.Level != rules.LevelUnknown {
			sum += *m.Level
			n++
		}
	}
	avg := rules.LevelUnknown
	if n > 0 {
		avg = int(math.Round(float64(sum) / float64(n)))
	}
	return &avg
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
	return t.Order() + "-р баг"
}

// Order is the team's place in the wheel order, or "?" before the wheel lands on it.
func (t draftTeam) Order() string {
	if t.DraftOrder == nil || t.Hidden {
		return "?"
	}
	return strconv.Itoa(*t.DraftOrder)
}

// Captain is the captain's username.
func (t draftTeam) Captain() string {
	if len(t.Members) == 0 {
		return ""
	}
	return t.Members[0].Name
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
	Viewer     uint   // the signed-in player looking at the public board, marked on it; 0 otherwise
	Spun       int    // teams the wheel has placed
	NeedSpin   bool   // the next pick waits for the wheel to name the team that makes it
	Spinning   bool   // the wheel was just spun and is still turning on viewers' screens; set by the handler
	Waiting    int    // full teams the ready players make that still wait for a captain, until the wheel turns
	Wheel      *wheelView
}

func (d draftState) Started() bool { return d.Picks > 0 || d.Spun > 0 }

// Columns is how many team cards the board shows: the teams, then an empty card for each one still waiting
// for its captain.
func (d draftState) Columns() int { return len(d.Teams) + d.Waiting }

func (d draftState) Done() bool { return len(d.Teams) > 0 && d.Picks >= d.Total }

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
	if err := db.Where("tournament_id = ?", cup.ID).Order("draft_order IS NULL, draft_order, id").Find(&teams).Error; err != nil {
		return state, err
	}

	var members []struct {
		TeamID, PlayerID                        uint
		PickedRound                             int
		DiscordUsername, DiscordName, SteamName string
		DiscordAvatar, SteamAvatar              string
		SteamURL                                *string
		FaceitNick                              string
		Level                                   *int
		Abroad                                  bool
		Region, Country                         string
	}
	err = db.Table("team_members").
		Select("team_members.team_id, team_members.player_id, team_members.picked_round, players.discord_username, players.discord_name, players.steam_name, players.discord_avatar, players.steam_avatar, players.steam_url, players.faceit_nick, players.level, players.abroad, players.region, players.country").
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
			team.Members = append(team.Members, memberOf(models.Player{
				ID: m.PlayerID, DiscordUsername: m.DiscordUsername, DiscordName: m.DiscordName, DiscordAvatar: m.DiscordAvatar,
				SteamName: m.SteamName, SteamAvatar: m.SteamAvatar, SteamURL: m.SteamURL, FaceitNick: m.FaceitNick, Level: m.Level, Abroad: m.Abroad, Region: m.Region, Country: m.Country,
			}, m.PickedRound))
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
	err = db.Where("status = ? AND review = ? AND level IS NOT NULL AND removed_at IS NULL", rules.StatusCompleted, rules.ReviewOK).
		Where("id NOT IN (?)", db.Model(&models.TeamMember{}).Select("player_id").Where("tournament_id = ?", cup.ID)).
		Order("level DESC, discord_username").
		Find(&pool).Error
	if err != nil {
		return state, err
	}
	for _, p := range pool {
		state.Pool = append(state.Pool, memberOf(p, 0))
	}

	if n := len(state.Teams); n > 0 {
		lo, hi := state.Teams[0].Total, state.Teams[0].Total
		for _, t := range state.Teams {
			lo, hi = min(lo, t.Total), max(hi, t.Total)
		}
		state.Spread = hi - lo

		for _, t := range state.Teams {
			if t.DraftOrder != nil {
				state.Spun++
			}
		}
		// Before the wheel turns, the planned teams are the rows the organizer last saved on the captains'
		// form. Until a number is saved, they are the full teams the ready players make: every captain is a
		// team member and everyone else is in the pool, so (pool + captains) / team size. Every planned team
		// without a captain yet waits.
		if !state.Started() {
			planned := cup.DraftTeams
			if planned == 0 {
				planned = (len(state.Pool) + n) / cup.TeamSize
			}
			state.Waiting = max(planned-n, 0)
			// Until the wheel turns the pots are a preview, cut from today's pool for the teams planned; the
			// first spin stores them (adminDraftSpin), and from then on each player keeps the stored pot.
			for i := range state.Pool {
				state.Pool[i].Pot = potFor(i, state.Columns(), state.Pots())
			}
		}
		// Every round gives each team one player, so teams fill together; a short pool ends the draft early.
		// In round one the wheel names each team just before its pick, so a team the wheel has not placed
		// yet has no known turn: its picks show as "?".
		state.Total = min(n*(cup.TeamSize-1), state.Picks+len(state.Pool))
		if state.Picks < state.Total {
			state.Round = state.Picks/n + 1
			state.PickNo = state.Picks + 1
			if idx := snakeIndex(state.Picks, n); idx < state.Spun {
				state.Turn = idx
			} else {
				state.NeedSpin = true
			}
		}
		for k := range state.Total {
			team := snakeIndex(k, n)
			known := team < state.Spun
			step := railStep{No: k + 1, Team: "?", State: "next", RoundStart: k > 0 && k%n == 0}
			if known {
				step.Order, step.Team = team+1, state.Teams[team].Label()
			}
			switch {
			case k < state.Picks:
				step.State = "done"
			case k == state.Picks:
				step.State = "now"
			}
			if k >= state.Picks && known {
				state.Teams[team].Upcoming = append(state.Teams[team].Upcoming, k+1)
			}
			if k > state.Picks && k <= state.Picks+2 && known {
				state.Queue = append(state.Queue, state.Teams[team].Label())
			}
			state.Rail = append(state.Rail, step)
		}
		if err := state.loadWheel(db); err != nil {
			return state, err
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
	state.Version = fmt.Sprintf("%d.%d.%d.%d.%d", len(picks), len(state.Teams), len(state.Pool), state.Spun, newest.UnixNano())
	return state, nil
}

// markFresh flags the newest pick if it was made in the last few seconds, so only that pick animates in.
func (d *draftState) markFresh(now time.Time) {
	if len(d.Recent) > 0 && now.Sub(d.Recent[0].MadeAt) < 10*time.Second {
		d.FreshPick = d.Recent[0].PickNo
	}
}

// levelText is a level as people read it: the number, "?" for an unknown one, nothing when unrated.
func levelText(level *int) string {
	switch {
	case level == nil:
		return ""
	case *level == rules.LevelUnknown:
		return "?"
	}
	return strconv.Itoa(*level)
}

// levelBand groups levels the way CS players already read them from FACEIT: 1, 2–3, 4–7, 8–9 and 10
// each get their own colour on the badge. An unknown level is band 0, the grey one.
func levelBand(level *int) int {
	switch {
	case level == nil || *level == rules.LevelUnknown:
		return 0
	case *level >= 10:
		return 5
	case *level >= 8:
		return 4
	case *level >= 4:
		return 3
	case *level >= 2:
		return 2
	}
	return 1
}

// levelArc is how much of the badge's gauge a level fills, out of the 80 units the ring shows.
func levelArc(level *int) int {
	if level == nil || *level == rules.LevelUnknown {
		return 0
	}
	return min(max(*level, 1), 10) * 8
}

// adminDraftPage is the organizers' draft board.
type adminDraftPage struct {
	CSRF       string
	Draft      draftState
	Candidates []draftMember // players who can captain: draft-ready and not picked
	Captains   []uint        // captain choice per row, in wheel order
	Levels     []int
	FullTeams  int // full teams the ready players make, as a hint next to the rows
	Locations  []string
	Level      string
	Location   string
	Pool       []draftMember   // the pool after the level and location filters
	Logos      teamLogos       // logos waiting for approval, and the approved ones
	Removed    []removedPlayer // players taken out of the cup after the draft
}

func (s *Server) adminDraft(c fiber.Ctx) error {
	csrf, _ := c.Locals("csrf").(string)
	state, err := loadDraft(s.DB)
	if err != nil {
		return err
	}
	// The organizer watches the wheel turn here too; the page reloads itself once it stops.
	state.applySpin(s.Now())
	page := adminDraftPage{CSRF: csrf, Draft: state, Level: c.Query("lvl"), Location: c.Query("loc")}
	if page.Logos, err = loadTeamLogos(s.DB, state.Teams); err != nil {
		return err
	}
	if page.Removed, err = loadRemoved(s.DB); err != nil {
		return err
	}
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
		page.Candidates = append(page.Candidates, memberOf(p, 0))
		if p.Captain {
			marked++
		}
	}
	page.FullTeams = len(ready) / state.Tournament.TeamSize
	if len(state.Teams) > 0 {
		for _, t := range state.Teams {
			page.Captains = append(page.Captains, t.CaptainPlayerID)
		}
		// Until the wheel turns the captains can still change. The form keeps a row for every planned team, so
		// a team still waiting for its captain shows as an empty row, and «Мөр нэмэх» and «Мөр хасах» (?n=) add
		// an empty row or drop the last one; saving keeps that number and makes or removes the teams.
		n := max(len(page.Captains), state.Columns())
		if q, err := strconv.Atoi(c.Query("n")); err == nil && q >= 2 && q <= len(ready) {
			n = q
		}
		if !state.Started() {
			for len(page.Captains) < n {
				page.Captains = append(page.Captains, 0)
			}
			page.Captains = page.Captains[:n]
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
	rows := c.Request().PostArgs().PeekMulti("captain")
	if len(rows) > maxTeams {
		return c.Status(fiber.StatusUnprocessableEntity).SendString(fmt.Sprintf("%d-аас олон баг үүсгэхгүй.", maxTeams))
	}
	for _, raw := range rows {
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
		// The rows saved, empty ones included, are the teams the organizer plans for.
		if err := tx.Model(&models.Tournament{}).Where("id = ?", cup).Update("draft_teams", len(rows)).Error; err != nil {
			return err
		}
		for _, table := range []any{&models.TeamMember{}, &models.Team{}, &models.WheelSpin{}} {
			if err := tx.Where("tournament_id = ?", cup).Delete(table).Error; err != nil {
				return err
			}
		}
		// The wheel sets the order later; until then teams have none.
		for _, id := range ids {
			team := models.Team{TournamentID: cup, CaptainPlayerID: id}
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

// maxTeams bounds the rows of the captains' form.
const maxTeams = 64

// adminDraftPick picks for the team whose turn it is, for when a captain cannot pick themselves.
func (s *Server) adminDraftPick(c fiber.Ctx) error {
	return s.draftResult(c, s.makePick(c, organizer(c), nil))
}

var errNotYourTurn = errors.New("not your turn")

// captainPick lets the captain whose turn it is pick from the public board.
func (s *Server) captainPick(c fiber.Ctx) error {
	me, session := s.Current(c)
	if me == nil || !s.checkCSRF(c, session) {
		return c.SendStatus(fiber.StatusForbidden)
	}
	err := s.makePick(c, me.DiscordID, func(state draftState, turn draftTeam, player draftMember) error {
		if turn.CaptainPlayerID != me.ID {
			return errNotYourTurn
		}
		if !state.CaptainMay(player) {
			return wrongPotError{state.PotLimit()}
		}
		return nil
	})
	var wrongPot wrongPotError
	switch {
	case err == nil:
		return c.Redirect().Status(fiber.StatusSeeOther).To("/draft")
	case errors.As(err, &wrongPot):
		return c.Status(fiber.StatusConflict).SendString(wrongPot.Error())
	case errors.Is(err, errNotYourTurn):
		return c.Status(fiber.StatusForbidden).SendString("Одоо таны ээлж биш байна.")
	case errors.Is(err, errConflict):
		return c.Status(fiber.StatusConflict).SendString("Draft өөрчлөгдсөн байна. Хуудсаа шинэчилнэ үү.")
	}
	return err
}

// makePick gives the form's player to the team whose turn it is. The form carries the pick number its page
// showed, so a double click or a stale page cannot make an extra pick; allow can refuse the turn's team or
// the player.
func (s *Server) makePick(c fiber.Ctx, madeBy string, allow func(state draftState, turn draftTeam, player draftMember) error) error {
	playerID := parseID(c.FormValue("player_id"))
	expect, _ := strconv.Atoi(c.FormValue("pick"))

	var pick models.DraftPick
	var team draftTeam
	var player draftMember
	var last *draftTeam // the captain this pick leaves alone on the wheel
	var lastOrder int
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
		if allow != nil {
			if i < 0 {
				if err := allow(state, *turn, draftMember{}); errors.Is(err, errNotYourTurn) {
					return err
				}
				return errConflict
			}
			if err := allow(state, *turn, state.Pool[i]); err != nil {
				return err
			}
		}
		if i < 0 {
			return errConflict
		}
		team, player = *turn, state.Pool[i]
		pick = models.DraftPick{
			TournamentID: state.Tournament.ID, Round: state.Round, PickNo: state.PickNo,
			TeamID: turn.ID, PlayerID: playerID, MadeBy: madeBy, MadeAt: s.Now(),
		}
		if err := tx.Create(&pick).Error; err != nil {
			return err
		}
		// With one captain left the wheel has nothing to decide: they take the last place without a spin.
		if left := unplaced(state.Teams); len(left) == 1 {
			last, lastOrder = &left[0], len(state.Teams)
			if err := tx.Model(&models.Team{}).Where("id = ?", last.ID).Update("draft_order", lastOrder).Error; err != nil {
				return err
			}
		}
		return tx.Create(&models.TeamMember{TournamentID: state.Tournament.ID, TeamID: turn.ID, PlayerID: playerID, PickedRound: state.Round}).Error
	})
	if err == nil {
		log.Info().Str("by", madeBy).Int("pick", pick.PickNo).Uint("team", team.ID).Uint("player", playerID).Msg("Draft pick")
		posts := []string{pickMessage(pick.PickNo, team.Label(), player)}
		if last != nil {
			log.Info().Uint("team", last.ID).Int("order", lastOrder).Msg("Last captain placed without a spin")
			posts = append(posts, fmt.Sprintf("🎡 **%d-р ээлж** → %s (сүүлд үлдсэн ахлагч)", lastOrder, discordEscape(last.Label())))
		}
		go func() {
			for _, post := range posts {
				s.postDraft(post)
			}
		}()
	}
	return err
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
		if edited, err := rosterEdited(tx, cup.ID); err != nil || edited {
			return cmp.Or(err, errRosterChanged)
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
		return c.Redirect().Status(fiber.StatusSeeOther).To(back)
	case errors.Is(err, errConflict):
		return c.Status(fiber.StatusConflict).SendString("Draft өөрчлөгдсөн байна. Хуудсаа шинэчилнэ үү.")
	case errors.Is(err, errRosterChanged):
		return c.Status(fiber.StatusConflict).SendString("Draft-ийн дараа багийн бүрэлдэхүүнийг өөрчилсөн тул сонголтыг буцаах боломжгүй.")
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
		msg += fmt.Sprintf(" (түвшин %s)", levelText(player.Level))
	}
	return msg
}

// discordEscape stops a username like "glsn._" from turning the rest of a message italic.
var discordEscape = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, ">", `\>`, "#", `\#`, "@", "@​").Replace

// publicDraft is what anyone sees of the draft: names, levels and locations only. The captain whose
// turn it is also gets pick buttons.
type publicDraft struct {
	Draft  draftState
	OBS    bool
	MyTurn bool
	CSRF   string
	// SignedOut viewers get a sign-in, since a captain sees the pick buttons only when signed in.
	SignedOut bool
}

// publicBoard loads the board as a viewer sees it now.
func (s *Server) publicBoard(c fiber.Ctx) (publicDraft, error) {
	state, err := loadDraft(s.DB)
	if err != nil {
		return publicDraft{}, err
	}
	now := s.Now()
	state.applySpin(now)
	state.markFresh(now)
	if me, _ := s.Current(c); me != nil && c.Query("obs") != "1" {
		state.Viewer = me.ID // marks their row and team; the overlay marks nobody
	}
	page := publicDraft{Draft: state, OBS: c.Query("obs") == "1"}
	me, session := s.Current(c)
	page.SignedOut = me == nil && !page.OBS
	if me != nil && !page.OBS {
		if turn := state.TurnTeam(); turn != nil && turn.CaptainPlayerID == me.ID {
			page.MyTurn, page.CSRF = true, session.CSRFToken
		}
	}
	return page, nil
}

// draft is the public draft board; ?obs=1 drops the header for a stream overlay.
func (s *Server) draft(c fiber.Ctx) error {
	page, err := s.publicBoard(c)
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return s.render(c, "draft", page)
}

// draftBoard is the part of the public board htmx refreshes every few seconds.
func (s *Server) draftBoard(c fiber.Ctx) error {
	page, err := s.publicBoard(c)
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	// htmx leaves the page alone on 204, so an unchanged board neither flickers nor replays its animation.
	// The version includes the viewer's own turn, so a captain's buttons appear when their turn comes.
	if c.Query("v") == page.Version() {
		return c.SendStatus(fiber.StatusNoContent)
	}
	return s.render(c, "draftboard", page)
}

// Version is the board's version as this viewer sees it.
func (p publicDraft) Version() string {
	if p.MyTurn {
		return p.Draft.Version + ".me"
	}
	return p.Draft.Version
}

// teamCardData is one team card: the team, whether it picks next, and its empty slots.
type teamCardData struct {
	Team   draftTeam
	Turn   bool
	PickNo int // the pick being made now, to mark this team's next slot
	Fresh  int
	Empty  []struct{} // slots no pick will fill
	Size   int        // places on the team, for the «3/5» count on a live card; 0 outside a live draft
	Me     uint       // the signed-in viewer, whose row reads «Та»; 0 for none
	Mine   bool       // the viewer is on this team
}

func teamCard(d draftState, i int) teamCardData {
	t := d.Teams[i]
	size := max(d.Tournament.TeamSize, len(t.Members))
	return teamCardData{
		Team: t, Turn: i == d.Turn, PickNo: d.PickNo, Fresh: d.FreshPick,
		Empty: make([]struct{}, max(size-len(t.Members)-len(t.Upcoming), 0)),
		Size:  size,
		Me:    d.Viewer,
		Mine:  d.Viewer != 0 && slices.ContainsFunc(t.Members, func(m draftMember) bool { return m.PlayerID == d.Viewer }),
	}
}

// teamCardOf is a team card outside a live draft: no turn marker, no empty slots; me's row reads «Та».
func teamCardOf(t *draftTeam, me uint) teamCardData {
	return teamCardData{Team: *t, Me: me}
}

// byTotal orders teams strongest first, then by wheel order; the bracket seeds from it.
func byTotal(a, b draftTeam) int {
	order := func(t draftTeam) int {
		if t.DraftOrder == nil {
			return 1 << 30
		}
		return *t.DraftOrder
	}
	return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(order(a), order(b)), cmp.Compare(a.ID, b.ID))
}
