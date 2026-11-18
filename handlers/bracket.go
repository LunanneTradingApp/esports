package handlers

import (
	"cmp"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	formatSingle = "single"
	formatGroups = "groups"
	formatChance = "chance" // 10 teams: round 1, the losers' second chance, quarter-finals and a third-place match
)

var (
	errTooFew       = errors.New("too few teams")
	errNoteRequired = errors.New("note required")
	errLaterPlayed  = errors.New("later match played")
	errPlayoffMade  = errors.New("playoff made")
	errBadResult    = errors.New("bad result")
	errChanceMade   = errors.New("second chance made")
	errQuartersMade = errors.New("quarter-finals made")
	errNeedTen      = errors.New("needs ten teams")
	errBadSettings  = errors.New("bad settings")
	errLoserPlayed  = errors.New("loser played on")
)

// bracketTeam is a team as the bracket shows it.
type bracketTeam struct {
	ID      uint
	Label   string
	Seed    int
	Total   int
	Members []draftMember
	Short   string // the label without «-ийн баг» for an unnamed team
	Mono    string // two letters standing in for a logo
	Logo    string // the approved logo's address; "" shows Mono instead
	Hue     int    // the team's colour on its monogram
	// ChanceRank is the team's place among the round-1 losers in the second-chance format; 0 otherwise.
	ChanceRank int
	// WinRank is the team's place among the round-1 winners in the second-chance format; 0 otherwise.
	WinRank int
}

// teamHues are well-separated colours for monograms; a team keeps its colour on every page.
var teamHues = []int{190, 140, 45, 270, 25, 210, 320, 95, 0, 165, 235, 60}

// monogram takes two letters from a team's name, dropping the "-ийн баг" of an unnamed team:
// the first letters of two words, or the first two letters of one.
func monogram(label string) string {
	name := strings.TrimSuffix(label, "-ийн баг")
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var out []rune
	switch {
	case len(words) >= 2:
		out = []rune{[]rune(words[0])[0], []rune(words[1])[0]}
	case len(words) == 1:
		out = []rune(words[0])
		out = out[:min(2, len(out))]
	default:
		return "?"
	}
	return strings.ToUpper(string(out))
}

type matchView struct {
	models.Match
	Team1, Team2 *bracketTeam
	Games        []models.MatchGame
	Wins1, Wins2 int
	Next         bool   // the next match to be played
	Code         string // a short name for the match, like A or B in the playoff and A·2 in a group
	Tag1, Tag2   string // where each side's team came from, shown in the second-chance flow
	Hint1, Hint2 string // where a side's team will come from while it is empty
	Short        bool   // show team names without «-ийн баг», in the narrow flow columns
	Compact      bool   // the flow card's label: the time alone, its day and format being in the column head
	Live         *liveView // what MatchZy last said while the match is being played; nil otherwise
	Veto         *vetoView // the web map veto; nil for a match without one
	// The rules' 15-minute wait past the start time while the match is not under way: its end, whether it has
	// passed, and the time left as the page first shows it; nil before the start and once a map is live.
	LateUntil *time.Time
	LateOver  bool
	LateLeft  string
}

// stageOrder is the order stages are played in: the second-chance format's round 1 and second chance, the
// groups, then the playoff and its third-place match.
func stageOrder(stage string) int {
	return map[string]int{models.StageOpening: 0, models.StageChance: 1, models.StageGroup: 2, models.StagePlayoff: 3, models.StageThird: 3}[stage]
}

// earlier orders ready matches for "next match": a set start time first, then by stage, then bracket order.
func earlier(a, b models.Match) bool {
	switch {
	case a.ScheduledAt != nil && b.ScheduledAt == nil:
		return true
	case a.ScheduledAt == nil && b.ScheduledAt != nil:
		return false
	case a.ScheduledAt != nil && !a.ScheduledAt.Equal(*b.ScheduledAt):
		return a.ScheduledAt.Before(*b.ScheduledAt)
	case stageOrder(a.Stage) != stageOrder(b.Stage):
		return stageOrder(a.Stage) < stageOrder(b.Stage)
	case a.Round != b.Round:
		return a.Round < b.Round
	case a.GroupNo != b.GroupNo:
		return a.GroupNo < b.GroupNo
	}
	return a.Position < b.Position
}

// sideView is one team's row of a match card.
type sideView struct {
	T              *bracketTeam
	Won, Lost, Bye bool
	Score          string
	Tag, Hint      string
	Short          bool
	LiveScore      string // the map's score while it is played
	Trend          string // "up" for the side leading the map, "down" for the other
	Series         string // maps won so far in a best of three
}

func side(m matchView, n int) sideView {
	t := m.Team1
	if n == 2 {
		t = m.Team2
	}
	won := m.won(n)
	tag, hint := m.Tag1, m.Hint1
	if n == 2 {
		tag, hint = m.Tag2, m.Hint2
	}
	v := sideView{T: t, Won: won, Lost: m.Status == models.MatchDone && !won, Bye: m.Status == models.MatchBye, Score: m.Score(n), Tag: tag, Hint: hint, Short: m.Short}
	// Live, the card shows the map's score, the leader up and the other down, and the maps won in a series.
	if l := m.Live; l != nil && l.Phase == "live" {
		mine, theirs := l.Score1, l.Score2
		if n == 2 {
			mine, theirs = theirs, mine
		}
		v.LiveScore = strconv.Itoa(mine)
		switch {
		case mine > theirs:
			v.Trend = "up"
		case mine < theirs:
			v.Trend = "down"
		}
		if m.BestOf > 1 {
			v.Series = strconv.Itoa(map[int]int{1: m.Wins1, 2: m.Wins2}[n])
		}
	}
	return v
}

// pairs groups a round's matches two by two, the pairs whose winners meet next, so the tree can draw their connector.
func pairs(ms []matchView) [][]matchView {
	var out [][]matchView
	for i := 0; i < len(ms); i += 2 {
		out = append(out, ms[i:min(i+2, len(ms))])
	}
	return out
}

// Score is what the bracket shows for one side: rounds in a one-map match, maps won otherwise.
func (m matchView) Score(side int) string {
	if m.Status != models.MatchDone {
		return ""
	}
	if len(m.Games) == 0 {
		return map[bool]string{true: "W", false: "FF"}[m.won(side)] // forfeit
	}
	if m.BestOf == 1 && len(m.Games) == 1 {
		return strconv.Itoa(map[int]int{1: m.Games[0].Score1, 2: m.Games[0].Score2}[side])
	}
	return strconv.Itoa(map[int]int{1: m.Wins1, 2: m.Wins2}[side])
}

func (m matchView) won(side int) bool {
	if m.WinnerTeamID == nil {
		return false
	}
	id := m.Team1ID
	if side == 2 {
		id = m.Team2ID
	}
	return id != nil && *id == *m.WinnerTeamID
}

// loser is the team that lost a decided match; nil before it is decided.
func (m matchView) loser() *bracketTeam {
	switch {
	case m.Status != models.MatchDone:
		return nil
	case m.won(1):
		return m.Team2
	}
	return m.Team1
}

// roundsWon is how many rounds team took in the match over all its maps; a forfeit counts none.
func (m matchView) roundsWon(team uint) int {
	n := 0
	for _, g := range m.Games {
		if m.Team1ID != nil && *m.Team1ID == team {
			n += g.Score1
		} else {
			n += g.Score2
		}
	}
	return n
}

// Won reports whether side 1 or 2 won the match.
func (m matchView) Won(side int) bool { return m.won(side) }

// Editable reports whether organizers can enter a result: both teams known.
func (m matchView) Editable() bool {
	return m.Team1ID != nil && m.Team2ID != nil && m.Status != models.MatchBye
}

// standing is one row of a group table.
type standing struct {
	Team                     *bracketTeam
	Place                    int
	Played, Wins, Losses     int
	RoundsFor, RoundsAgainst int
}

func (s standing) Diff() int { return s.RoundsFor - s.RoundsAgainst }

type groupView struct {
	No        int
	Name      string
	Standings []standing
	Matches   []matchView
	Done      bool
}

type roundView struct {
	Round   int
	Name    string
	BestOf  int
	Matches []matchView
}

// loserRow is one round-1 loser in the second-chance format's ranking.
type loserRow struct {
	Rank   int
	Team   *bracketTeam
	Rounds int  // rounds won in the round-1 loss
	Drawn  bool // level on rounds with another loser, so the draw set their order
}

// winnerRow is one round-1 winner in the second-chance format's ranking, which seeds the quarter-finals.
type winnerRow struct {
	Rank    int
	Team    *bracketTeam
	Score   string // the round-1 result from the winner's side: 13:5, 2:1 over maps, W for a forfeit
	Diff    int    // map difference in a longer match, else round difference
	Drawn   bool   // level with another winner on everything, so the draw set their order
	Forfeit bool   // won without playing, so ranked below every played winner
	Code    string // the quarter-final it goes to
	Target  string // the same as the flow shows it: → A
}

type placement struct {
	Place string
	Team  *bracketTeam
}

// bracketState is the whole bracket of the current tournament.
type bracketState struct {
	Tournament models.Tournament
	Draft      draftState
	Seeded     []*bracketTeam // by seed once the bracket exists, else by level total
	Groups     []groupView
	Opening    []matchView // second-chance format: round 1
	Losers     []loserRow  // its round-1 losers ranked, once the second chance is made
	Winners    []winnerRow // its round-1 winners ranked, made with the losers' ranking
	Chance     []matchView // its second chance: 2nd v 5th and 3rd v 4th
	Playoff    []roundView
	Third      *matchView // the third-place match, when the playoff has one
	Champion   *bracketTeam
	Placements []placement
	Matches    int
	Results    bool // a result has been entered (byes do not count)
	Next       *matchView
	NextStage  string                // round or group name of the next match
	Roll       int64                 // set while a shuffle draw plays: the pages roll the team names, once for each viewer
	RollMS     int64                 // milliseconds since that draw when the page was made, so every screen's names stop together
	Version    string                // changes whenever anything on the bracket does, so a poll can skip unchanged pages
	Plans      map[slotKey]time.Time // planned start times of matches not made yet (SlotTime)
	made       map[slotKey]bool      // places in the bracket that have a match
}

// PlayoffStarted reports whether a playoff match has been played; byes do not count.
func (b bracketState) PlayoffStarted() bool {
	for _, r := range b.Playoff {
		for _, m := range r.Matches {
			if m.Status == models.MatchDone {
				return true
			}
		}
	}
	return false
}

// ThirdPlace is the third-place match as a list of none or one, for templates.
func (b bracketState) ThirdPlace() []matchView {
	if b.Third == nil {
		return nil
	}
	return []matchView{*b.Third}
}

// IsChance reports whether the bracket is the 10-team second-chance format.
func (b bracketState) IsChance() bool { return len(b.Opening) > 0 }

func allDone(ms []matchView) bool {
	return len(ms) > 0 && !slices.ContainsFunc(ms, func(m matchView) bool { return m.Status != models.MatchDone })
}

// OpeningDone and ChanceDone report whether every match of that stage has a result.
func (b bracketState) OpeningDone() bool { return allDone(b.Opening) }
func (b bracketState) ChanceDone() bool  { return allDone(b.Chance) }

// ChanceStarted reports whether a second-chance result has been entered.
func (b bracketState) ChanceStarted() bool {
	return slices.ContainsFunc(b.Chance, func(m matchView) bool { return m.Status == models.MatchDone })
}

func (b bracketState) GroupsDone() bool {
	if len(b.Groups) == 0 {
		return false
	}
	for _, g := range b.Groups {
		if !g.Done {
			return false
		}
	}
	return true
}

func loadBracket(db *gorm.DB) (bracketState, error) {
	d, err := loadDraft(db)
	if err != nil {
		return bracketState{}, err
	}
	state := bracketState{Tournament: d.Tournament, Draft: d}

	teams := map[uint]*bracketTeam{}
	ordered := slices.Clone(d.Teams)
	slices.SortStableFunc(ordered, func(a, b draftTeam) int {
		if a.Seed != nil && b.Seed != nil {
			return cmp.Compare(*a.Seed, *b.Seed)
		}
		return byTotal(a, b)
	})
	for i, t := range ordered {
		bt := &bracketTeam{ID: t.ID, Label: t.Label(), Seed: i + 1, Total: t.Total, Members: t.Members, Short: strings.TrimSuffix(t.Label(), "-ийн баг"), Mono: monogram(t.Label()), Logo: t.LogoURL(), Hue: teamHues[int(t.ID)%len(teamHues)]}
		if t.ChanceRank != nil {
			bt.ChanceRank = *t.ChanceRank
		}
		if t.WinRank != nil {
			bt.WinRank = *t.WinRank
		}
		teams[t.ID] = bt
		state.Seeded = append(state.Seeded, bt)
	}

	var matches []models.Match
	if err := db.Where("tournament_id = ?", d.Tournament.ID).Order("stage, group_no, round, position").Find(&matches).Error; err != nil {
		return state, err
	}
	state.Matches = len(matches)
	var games []models.MatchGame
	if len(matches) > 0 {
		ids := make([]uint, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		if err := db.Where("match_id IN ?", ids).Order("match_id, n").Find(&games).Error; err != nil {
			return state, err
		}
	}

	var slots []models.SlotTime
	if err := db.Where("tournament_id = ?", d.Tournament.ID).Find(&slots).Error; err != nil {
		return state, err
	}
	state.Plans, state.made = map[slotKey]time.Time{}, map[slotKey]bool{}
	for _, s := range slots {
		state.Plans[slotKey{s.Stage, s.Round, s.Position}] = s.At
	}
	for _, m := range matches {
		state.made[slotKey{m.Stage, m.Round, m.Position}] = true
	}

	team := func(id *uint) *bracketTeam {
		if id == nil {
			return nil
		}
		return teams[*id]
	}
	// The next match is the first one ready to play: earliest start time, then bracket order.
	var next *models.Match
	newest := time.Time{}
	for i, m := range matches {
		if m.UpdatedAt.After(newest) {
			newest = m.UpdatedAt
		}
		if m.Status != models.MatchReady {
			continue
		}
		if next == nil || earlier(m, *next) {
			next = &matches[i]
		}
	}
	for _, t := range d.Teams {
		if t.UpdatedAt.After(newest) {
			newest = t.UpdatedAt
		}
	}
	for _, s := range slots {
		if s.UpdatedAt.After(newest) {
			newest = s.UpdatedAt
		}
	}
	state.Version = fmt.Sprintf("%d.%d.%d.%d", len(matches), len(games), len(slots), newest.UnixNano())

	groups := map[int]*groupView{}
	playoffRounds := 0
	for _, m := range matches {
		v := matchView{Match: m, Team1: team(m.Team1ID), Team2: team(m.Team2ID), Next: next != nil && next.ID == m.ID}
		for _, g := range games {
			if g.MatchID != m.ID {
				continue
			}
			v.Games = append(v.Games, g)
			if g.Score1 > g.Score2 {
				v.Wins1++
			} else {
				v.Wins2++
			}
		}
		if m.Status == models.MatchDone {
			state.Results = true
		}
		switch m.Stage {
		case models.StageOpening:
			state.Opening = append(state.Opening, v)
			continue
		case models.StageChance:
			state.Chance = append(state.Chance, v)
			continue
		case models.StageThird:
			third := v
			state.Third = &third
			continue
		}
		if m.Stage == models.StageGroup {
			g := groups[m.GroupNo]
			if g == nil {
				g = &groupView{No: m.GroupNo, Name: string(rune('A' + m.GroupNo - 1)), Done: true}
				groups[m.GroupNo] = g
			}
			g.Matches = append(g.Matches, v)
			g.Done = g.Done && m.Status == models.MatchDone
			continue
		}
		playoffRounds = max(playoffRounds, m.Round)
		for len(state.Playoff) < m.Round {
			state.Playoff = append(state.Playoff, roundView{Round: len(state.Playoff) + 1})
		}
		state.Playoff[m.Round-1].Matches = append(state.Playoff[m.Round-1].Matches, v)
	}

	for no := 1; no <= len(groups); no++ {
		g := groups[no]
		if g == nil {
			continue
		}
		g.Standings = groupStandings(g.Matches)
		state.Groups = append(state.Groups, *g)
	}
	code := 0
	for r := range state.Playoff {
		for m := range state.Playoff[r].Matches {
			state.Playoff[r].Matches[m].Code = matchCode(code)
			code++
		}
	}
	if state.Third != nil {
		state.Third.Code = matchCode(code)
	}
	for g := range state.Groups {
		for m := range state.Groups[g].Matches {
			state.Groups[g].Matches[m].Code = fmt.Sprintf("%s·%d", state.Groups[g].Name, m+1)
		}
	}
	for i := range state.Opening {
		state.Opening[i].Code = openingCode(i)
	}
	for i := range state.Chance {
		state.Chance[i].Code = chanceCode(i)
	}
	state.Losers = rankedLosers(state)
	state.Winners = rankedWinners(state)
	for i := range state.Playoff {
		state.Playoff[i].Name = roundName(i+1, playoffRounds)
		state.Playoff[i].BestOf = state.Playoff[i].Matches[0].BestOf
	}
	for _, g := range state.Groups {
		for _, m := range g.Matches {
			if m.Next {
				state.Next, state.NextStage = &m, g.Name+" групп"
			}
		}
	}
	for _, r := range state.Playoff {
		for _, m := range r.Matches {
			if m.Next {
				state.Next, state.NextStage = &m, r.Name
			}
		}
	}
	for stage, ms := range map[string][]matchView{"1-р тойрог": state.Opening, "2-р боломж": state.Chance} {
		for _, m := range ms {
			if m.Next {
				state.Next, state.NextStage = &m, stage
			}
		}
	}
	if state.Third != nil && state.Third.Next {
		state.Next, state.NextStage = state.Third, "3-р байр"
	}

	if n := len(state.Playoff); n > 0 && len(state.Playoff[n-1].Matches) == 1 {
		final := state.Playoff[n-1].Matches[0]
		if final.Status == models.MatchDone && final.WinnerTeamID != nil {
			state.Champion = teams[*final.WinnerTeamID]
			// The placings wait for the third-place match when there is one.
			if state.Third == nil || state.Third.Status == models.MatchDone {
				state.Placements = placements(state)
			}
		}
	}
	return state, nil
}

// matchCode names playoff matches A, B, C … in bracket order, then AA, AB … if a bracket ever has more.
// openingMatches is how many matches the second-chance format's round 1 has (ten teams).
const openingMatches = 5

// openingCode and chanceCode number round 1 and the second chance #1… on, the way brackets elsewhere number
// matches; a code like 1·1 read as a map score next to BO1.
func openingCode(i int) string { return fmt.Sprintf("#%d", i+1) }

func chanceCode(i int) string { return fmt.Sprintf("#%d", openingMatches+i+1) }

func matchCode(i int) string {
	if i < 26 {
		return string(rune('A' + i))
	}
	return string(rune('A'+i/26-1)) + string(rune('A'+i%26))
}

func roundName(round, rounds int) string {
	switch rounds - round {
	case 0:
		return "Финал"
	case 1:
		return "Хагас шигшээ"
	case 2:
		return "Шөвгийн 8"
	}
	return fmt.Sprintf("%d-р тойрог", round)
}

// groupStandings ranks a group: wins, then the result between two teams tied on wins,
// then round difference, rounds won and seed.
func groupStandings(matches []matchView) []standing {
	rows := map[uint]*standing{}
	var order []*standing
	add := func(t *bracketTeam) *standing {
		if rows[t.ID] == nil {
			rows[t.ID] = &standing{Team: t}
			order = append(order, rows[t.ID])
		}
		return rows[t.ID]
	}
	for _, m := range matches {
		if m.Team1 == nil || m.Team2 == nil {
			continue
		}
		a, b := add(m.Team1), add(m.Team2)
		if m.Status != models.MatchDone {
			continue
		}
		a.Played++
		b.Played++
		if m.won(1) {
			a.Wins++
			b.Losses++
		} else {
			b.Wins++
			a.Losses++
		}
		for _, g := range m.Games {
			a.RoundsFor += g.Score1
			a.RoundsAgainst += g.Score2
			b.RoundsFor += g.Score2
			b.RoundsAgainst += g.Score1
		}
	}
	slices.SortStableFunc(order, func(x, y *standing) int {
		return cmp.Or(cmp.Compare(y.Wins, x.Wins), cmp.Compare(y.Diff(), x.Diff()), cmp.Compare(y.RoundsFor, x.RoundsFor), cmp.Compare(x.Team.Seed, y.Team.Seed))
	})
	// Two teams level on wins: the one who beat the other goes first.
	for i := 0; i+1 < len(order); i++ {
		w := order[i].Wins
		if order[i+1].Wins != w || (i > 0 && order[i-1].Wins == w) || (i+2 < len(order) && order[i+2].Wins == w) {
			continue
		}
		for _, m := range matches {
			if m.Status == models.MatchDone && m.WinnerTeamID != nil && *m.WinnerTeamID == order[i+1].Team.ID &&
				((m.Team1 == order[i].Team && m.Team2 == order[i+1].Team) || (m.Team2 == order[i].Team && m.Team1 == order[i+1].Team)) {
				order[i], order[i+1] = order[i+1], order[i]
			}
		}
	}
	out := make([]standing, len(order))
	for i, s := range order {
		s.Place = i + 1
		out[i] = *s
	}
	return out
}

// placements lists final places once the final is played: playoff losers share a place by round,
// and teams out in the groups follow by their group place.
func placements(b bracketState) []placement {
	var out []placement
	seen := map[uint]bool{}
	label := func(from, to int) string {
		if from == to {
			return strconv.Itoa(from)
		}
		return fmt.Sprintf("%d–%d", from, to)
	}
	rounds := len(b.Playoff)
	out = append(out, placement{"1", b.Champion})
	seen[b.Champion.ID] = true
	for r := rounds; r >= 1; r-- {
		// The semi-final losers are 3rd and 4th by the third-place match, once it is played.
		if t := b.Third; r == rounds-1 && t != nil && t.Status == models.MatchDone {
			winner := t.Team1
			if t.won(2) {
				winner = t.Team2
			}
			for _, team := range []*bracketTeam{winner, t.loser()} {
				seen[team.ID] = true
				out = append(out, placement{strconv.Itoa(len(out) + 1), team})
			}
			continue
		}
		var losers []*bracketTeam
		for _, m := range b.Playoff[r-1].Matches {
			if m.Status != models.MatchDone || m.Team1 == nil || m.Team2 == nil {
				continue // a bye has no loser
			}
			loser := m.Team1
			if m.won(1) {
				loser = m.Team2
			}
			if !seen[loser.ID] {
				losers = append(losers, loser)
			}
		}
		from := len(out) + 1
		for _, t := range losers {
			seen[t.ID] = true
			out = append(out, placement{label(from, from+len(losers)-1), t})
		}
	}
	// Second-chance losers come after every playoff team.
	var out2 []*bracketTeam
	for _, m := range b.Chance {
		if l := m.loser(); l != nil && !seen[l.ID] {
			out2 = append(out2, l)
		}
	}
	from := len(out) + 1
	for _, t := range out2 {
		seen[t.ID] = true
		out = append(out, placement{label(from, from+len(out2)-1), t})
	}
	next := len(out) + 1
	maxPlace := 0
	for _, g := range b.Groups {
		maxPlace = max(maxPlace, len(g.Standings))
	}
	for place := 1; place <= maxPlace; place++ {
		var tier []*bracketTeam
		for _, g := range b.Groups {
			if place <= len(g.Standings) && !seen[g.Standings[place-1].Team.ID] {
				tier = append(tier, g.Standings[place-1].Team)
			}
		}
		for _, t := range tier {
			seen[t.ID] = true
			out = append(out, placement{label(next, next+len(tier)-1), t})
		}
		next += len(tier)
	}
	return out
}

// rankedLosers lists the second-chance format's round-1 losers by the rank stored when the second chance was
// made, with the rounds each won in its loss.
func rankedLosers(b bracketState) []loserRow {
	var rows []loserRow
	for _, t := range b.Seeded {
		if t.ChanceRank == 0 {
			continue
		}
		row := loserRow{Rank: t.ChanceRank, Team: t}
		for _, m := range b.Opening {
			if l := m.loser(); l != nil && l.ID == t.ID {
				row.Rounds = m.roundsWon(t.ID)
			}
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b loserRow) int { return cmp.Compare(a.Rank, b.Rank) })
	for i := range rows {
		for j := range rows {
			if i != j && rows[i].Rounds == rows[j].Rounds {
				rows[i].Drawn = true
			}
		}
	}
	return rows
}

// averageLevel is the members' mean level, leaving out «?» players; 0 when no level is known.
func averageLevel(members []draftMember) float64 {
	sum, n := 0, 0
	for _, m := range members {
		if m.Level != nil && *m.Level != rules.LevelUnknown {
			sum += *m.Level
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(sum) / float64(n)
}

// buildOpening makes round 1 of the second-chance format from ten teams in seed order: 1 v 10, 2 v 9 … 5 v 6,
// or, for neighbours, 1 v 2, 3 v 4 … 9 v 10.
func buildOpening(tx *gorm.DB, cup uint, teams []uint, bo int, neighbours bool) error {
	if len(teams) != 10 {
		return errNeedTen
	}
	for p := range 5 {
		a, b := teams[p], teams[9-p]
		if neighbours {
			a, b = teams[2*p], teams[2*p+1]
		}
		m := models.Match{TournamentID: cup, Stage: models.StageOpening, Round: 1, Position: p + 1, Team1ID: &a, Team2ID: &b, BestOf: bo, Status: models.MatchReady}
		if err := tx.Create(&m).Error; err != nil {
			return err
		}
	}
	return nil
}

// winnerKey is how a round-1 winner is ranked: a played win before a forfeit, then the map difference,
// the round difference over all maps and the rounds won, each bigger first.
type winnerKey struct {
	forfeit             bool
	maps, rounds, taken int
}

func compareWinners(a, b winnerKey) int {
	forfeit := func(k winnerKey) int {
		if k.forfeit {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(forfeit(a), forfeit(b)), cmp.Compare(b.maps, a.maps), cmp.Compare(b.rounds, a.rounds), cmp.Compare(b.taken, a.taken))
}

// openingWin is a decided round-1 match from its winner's side.
func openingWin(m matchView) (winner, loser *bracketTeam, key winnerKey) {
	winner, loser = m.Team1, m.Team2
	wins, losses := m.Wins1, m.Wins2
	if m.won(2) {
		winner, loser = loser, winner
		wins, losses = losses, wins
	}
	taken, given := m.roundsWon(winner.ID), m.roundsWon(loser.ID)
	return winner, loser, winnerKey{forfeit: len(m.Games) == 0, maps: wins - losses, rounds: taken - given, taken: taken}
}

// rankWinners orders the round-1 winners by winnerKey; winners level on all of it are put in a random
// order, every order equally likely.
func (s *Server) rankWinners(b bracketState) []uint {
	type entry struct {
		id  uint
		key winnerKey
	}
	var es []entry
	for _, m := range b.Opening {
		w, _, k := openingWin(m)
		es = append(es, entry{w.ID, k})
	}
	slices.SortStableFunc(es, func(a, b entry) int { return compareWinners(a.key, b.key) })
	for i := 0; i < len(es); {
		j := i
		for j < len(es) && es[j].key == es[i].key {
			j++
		}
		for k := j - 1; k > i; k-- {
			r := i + s.random(k-i+1)
			es[k], es[r] = es[r], es[k]
		}
		i = j
	}
	ids := make([]uint, len(es))
	for i, e := range es {
		ids[i] = e.id
	}
	return ids
}

func storeWinRanks(tx *gorm.DB, ids []uint) error {
	for i, id := range ids {
		if err := tx.Model(&models.Team{}).Where("id = ?", id).Update("win_rank", i+1).Error; err != nil {
			return err
		}
	}
	return nil
}

// winnerTargets is the quarter-final each winner's rank plays in: seeds 1–8 and 4–5 meet in A and B, 2–7
// and 3–6 in C and D.
var winnerTargets = map[int]string{1: "A", 2: "C", 3: "D", 4: "B", 5: "B"}

// rankedWinners lists the second-chance format's round-1 winners by the rank stored with the losers'.
func rankedWinners(b bracketState) []winnerRow {
	var rows []winnerRow
	keys := map[uint]winnerKey{}
	for _, m := range b.Opening {
		if m.Status != models.MatchDone || m.Team1 == nil || m.Team2 == nil {
			continue
		}
		w, _, k := openingWin(m)
		if w.WinRank == 0 {
			continue
		}
		keys[w.ID] = k
		row := winnerRow{Rank: w.WinRank, Team: w, Forfeit: k.forfeit, Diff: k.rounds, Code: winnerTargets[w.WinRank], Target: "→ " + winnerTargets[w.WinRank]}
		switch {
		case k.forfeit:
			row.Score = "W"
		case m.BestOf == 1 && len(m.Games) == 1:
			row.Score = fmt.Sprintf("%d:%d", k.taken, k.taken-k.rounds)
		default:
			row.Score = fmt.Sprintf("%d:%d", max(m.Wins1, m.Wins2), min(m.Wins1, m.Wins2))
			row.Diff = k.maps
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b winnerRow) int { return cmp.Compare(a.Rank, b.Rank) })
	for i := range rows {
		for j := range rows {
			if i != j && keys[rows[i].Team.ID] == keys[rows[j].Team.ID] {
				rows[i].Drawn = true
			}
		}
	}
	return rows
}

// seedQuarters seats the second-chance format's quarter-finals from round 1. The winners, best first, take
// seeds 1–5; the three teams that came back (the best round-1 loser and the two second-chance winners), by
// the losers' ranking, take 6–8 strongest first; buildPlayoff pairs 1–8, 4–5, 2–7, 3–6. A round-1 rematch is
// never kept: seeds 1, 2 and 3 take the teams that came back in the first order, best seed and weakest
// opponent first, that has none. One always exists, since each winner beat exactly one team.
func seedQuarters(b bracketState, winners []uint) []uint {
	beat := map[uint]uint{} // round-1 loser → the winner who beat them
	for _, m := range b.Opening {
		w, l, _ := openingWin(m)
		beat[l.ID] = w.ID
	}
	back := []*bracketTeam{b.Losers[0].Team}
	for _, m := range b.Chance {
		w := m.Team1
		if m.won(2) {
			w = m.Team2
		}
		back = append(back, w)
	}
	slices.SortFunc(back, func(x, y *bracketTeam) int { return cmp.Compare(x.ChanceRank, y.ChanceRank) })
	weakest := [3]uint{back[2].ID, back[1].ID, back[0].ID}
	pick := weakest
	for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		try := [3]uint{weakest[order[0]], weakest[order[1]], weakest[order[2]]}
		if beat[try[0]] != winners[0] && beat[try[1]] != winners[1] && beat[try[2]] != winners[2] {
			pick = try
			break
		}
	}
	return []uint{winners[0], winners[1], winners[2], winners[3], winners[4], pick[2], pick[1], pick[0]}
}

// addThirdPlace adds the match the semi-final losers play for third place.
func addThirdPlace(tx *gorm.DB, cup uint, bestOf int) error {
	var top int
	if err := tx.Model(&models.Match{}).Where("tournament_id = ? AND stage = ?", cup, models.StagePlayoff).Select("COALESCE(MAX(round), 0)").Scan(&top).Error; err != nil {
		return err
	}
	if top < 2 {
		return nil
	}
	var semis []models.Match
	if err := tx.Where("tournament_id = ? AND stage = ? AND round = ?", cup, models.StagePlayoff, top-1).Order("position").Find(&semis).Error; err != nil {
		return err
	}
	third := models.Match{TournamentID: cup, Stage: models.StageThird, Round: 1, Position: 1, BestOf: bestOf, Status: models.MatchPending}
	if err := tx.Create(&third).Error; err != nil {
		return err
	}
	for i, m := range semis {
		if err := tx.Model(&m).Updates(map[string]any{"loser_match_id": third.ID, "loser_slot": i + 1}).Error; err != nil {
			return err
		}
	}
	return nil
}

// setLoserSlot puts the loser (or nobody) into the side of the match m sends its loser to, if any.
func setLoserSlot(tx *gorm.DB, m models.Match, team *uint) error {
	if m.LoserMatchID == nil {
		return nil
	}
	var next models.Match
	if err := tx.First(&next, *m.LoserMatchID).Error; err != nil {
		return err
	}
	if m.LoserSlot == 1 {
		next.Team1ID = team
	} else {
		next.Team2ID = team
	}
	next.Status = models.MatchPending
	if next.Team1ID != nil && next.Team2ID != nil {
		next.Status = models.MatchReady
	}
	return tx.Save(&next).Error
}

// seedOrder lists seeds in bracket order, so pairs meet 1–8, 4–5, 2–7, 3–6 and the top seeds meet last.
func seedOrder(size int) []int {
	order := []int{1, 2}
	for len(order) < size {
		m := len(order) * 2
		next := make([]int, 0, m)
		for _, s := range order {
			next = append(next, s, m+1-s)
		}
		order = next
	}
	return order
}

// buildPlayoff makes a single-elimination bracket for teams in seed order. Missing seeds become
// byes: the top seeds go through to round 2 without playing. Early rounds play bo, the semi-finals
// semiBo and the final finalBo.
func buildPlayoff(tx *gorm.DB, cup uint, teams []uint, bo, semiBo, finalBo int) error {
	n := len(teams)
	if n < 2 {
		return errTooFew
	}
	size := 1
	for size < n {
		size *= 2
	}
	rounds := bits.TrailingZeros(uint(size))
	ids := make([][]uint, rounds+2)
	for r := rounds; r >= 1; r-- {
		count := size >> r
		ids[r] = make([]uint, count)
		for p := range count {
			m := models.Match{TournamentID: cup, Stage: models.StagePlayoff, Round: r, Position: p + 1, BestOf: bo, Status: models.MatchPending}
			if r == rounds-1 {
				m.BestOf = semiBo
			}
			if r == rounds {
				m.BestOf = finalBo
			} else {
				next := ids[r+1][p/2]
				m.NextMatchID, m.NextSlot = &next, p%2+1
			}
			if err := tx.Create(&m).Error; err != nil {
				return err
			}
			ids[r][p] = m.ID
		}
	}
	order := seedOrder(size)
	team := func(seed int) *uint {
		if seed > n {
			return nil
		}
		id := teams[seed-1]
		return &id
	}
	for p := range size / 2 {
		var m models.Match
		if err := tx.First(&m, ids[1][p]).Error; err != nil {
			return err
		}
		m.Team1ID, m.Team2ID = team(order[2*p]), team(order[2*p+1])
		var through *uint
		switch {
		case m.Team1ID != nil && m.Team2ID != nil:
			m.Status = models.MatchReady
		case m.Team1ID != nil:
			m.Status, m.WinnerTeamID, through = models.MatchBye, m.Team1ID, m.Team1ID
		default:
			m.Status, m.WinnerTeamID, through = models.MatchBye, m.Team2ID, m.Team2ID
		}
		if err := tx.Save(&m).Error; err != nil {
			return err
		}
		if through != nil {
			if err := setSlot(tx, m, through); err != nil {
				return err
			}
		}
	}
	return nil
}

// setSlot puts team (or nobody) into the side of the next match that m feeds.
func setSlot(tx *gorm.DB, m models.Match, team *uint) error {
	if m.NextMatchID == nil {
		return nil
	}
	var next models.Match
	if err := tx.First(&next, *m.NextMatchID).Error; err != nil {
		return err
	}
	if m.NextSlot == 1 {
		next.Team1ID = team
	} else {
		next.Team2ID = team
	}
	next.Status = models.MatchPending
	if next.Team1ID != nil && next.Team2ID != nil {
		next.Status = models.MatchReady
	}
	return tx.Save(&next).Error
}

// roundRobin pairs n teams (by index) so each meets every other once; an odd count gets a rest each round.
func roundRobin(n int) [][][2]int {
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	if n%2 == 1 {
		idx = append(idx, -1)
	}
	m := len(idx)
	var rounds [][][2]int
	for range m - 1 {
		var round [][2]int
		for i := range m / 2 {
			if a, b := idx[i], idx[m-1-i]; a >= 0 && b >= 0 {
				round = append(round, [2]int{a, b})
			}
		}
		rounds = append(rounds, round)
		idx = append([]int{idx[0], idx[m-1]}, idx[1:m-1]...)
	}
	return rounds
}

// buildGroups spreads teams in seed order over the groups in snake order, so each group gets
// a fair mix, and makes every group's round-robin matches.
func buildGroups(tx *gorm.DB, cup uint, teams []uint, groups, bo int) error {
	members := make([][]uint, groups)
	for i, id := range teams {
		g := snakeIndex(i, groups)
		members[g] = append(members[g], id)
	}
	for g, list := range members {
		if len(list) < 2 {
			return errTooFew
		}
		pos := 0
		for r, round := range roundRobin(len(list)) {
			for _, pair := range round {
				a, b := list[pair[0]], list[pair[1]]
				pos++
				m := models.Match{TournamentID: cup, Stage: models.StageGroup, GroupNo: g + 1, Round: r + 1, Position: pos, Team1ID: &a, Team2ID: &b, BestOf: bo, Status: models.MatchReady}
				if err := tx.Create(&m).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// semiBestOf reads the semi-finals' best-of; a form without the field plays them like the early rounds.
func semiBestOf(c fiber.Ctx, bo int) (int, bool) {
	if c.FormValue("semi_bo") == "" {
		return bo, true
	}
	return formInt(c, "semi_bo", 1, 3, 5)
}

func formInt(c fiber.Ctx, key string, allowed ...int) (int, bool) {
	n, err := strconv.Atoi(c.FormValue(key))
	return n, err == nil && slices.Contains(allowed, n)
}

// adminBracketCreate makes the bracket once the draft is over: seeds by level total, strongest first.
func (s *Server) adminBracketCreate(c fiber.Ctx) error {
	format := c.FormValue("format")
	bo, okBo := formInt(c, "bo", 1, 3)
	finalBo, okFinal := formInt(c, "final_bo", 1, 3, 5)
	semiBo, okSemi := semiBestOf(c, bo)
	groups, okGroups := formInt(c, "groups", 2, 3, 4)
	if !okBo || !okFinal || !okSemi || (format != formatSingle && format != formatGroups && format != formatChance) || (format == formatGroups && !okGroups) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Формат буруу байна.")
	}
	shuffle := c.FormValue("order") == "shuffle"
	// Close levels: teams ordered by average level with ties drawn, then neighbours meet in round 1.
	closeLevels := c.FormValue("order") == "close"
	if closeLevels && format != formatChance {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("«Ойролцоо түвшинтэй нь» хослол зөвхөн 10 багийн 2-р боломжтой форматад.")
	}

	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if b.Matches > 0 || !b.Draft.Done() {
			return errConflict
		}
		order := slices.Clone(b.Seeded)
		var drawnAt *time.Time
		if shuffle || closeLevels {
			// A fair shuffle: every order of the teams is equally likely.
			for i := len(order) - 1; i > 0; i-- {
				j := s.random(i + 1)
				order[i], order[j] = order[j], order[i]
			}
			now := s.Now()
			drawnAt = &now
		}
		if closeLevels {
			// Strongest average first; the shuffle above leaves teams level on average in a random order.
			slices.SortStableFunc(order, func(a, b *bracketTeam) int {
				return cmp.Compare(averageLevel(b.Members), averageLevel(a.Members))
			})
		}
		if err := tx.Model(&b.Tournament).Update("bracket_drawn_at", drawnAt).Error; err != nil {
			return err
		}
		var ids []uint
		for i, t := range order {
			if err := tx.Model(&models.Team{}).Where("id = ?", t.ID).Update("seed", i+1).Error; err != nil {
				return err
			}
			ids = append(ids, t.ID)
		}
		if format == formatChance {
			return buildOpening(tx, b.Tournament.ID, ids, bo, closeLevels)
		}
		if format == formatGroups {
			if len(ids) < groups*2 {
				return errTooFew
			}
			return buildGroups(tx, b.Tournament.ID, ids, groups, bo)
		}
		return buildPlayoff(tx, b.Tournament.ID, ids, bo, semiBo, finalBo)
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Str("format", format).Bool("shuffle", shuffle).Msg("Bracket created")
	}
	return s.bracketResult(c, err)
}

// adminBracketPlayoff makes the playoff from the group tables: the top teams of each group,
// 1st places first, so group winners meet runners-up of another group.
// In the second-chance format it makes the quarter-finals instead: round-1 winners drawn against the teams
// that came back, then the semi-finals, the final and the third-place match.
func (s *Server) adminBracketPlayoff(c fiber.Ctx) error {
	advance, okAdvance := formInt(c, "advance", 1, 2, 3, 4)
	bo, okBo := formInt(c, "bo", 1, 3)
	finalBo, okFinal := formInt(c, "final_bo", 1, 3, 5)
	semiBo, okSemi := semiBestOf(c, bo)
	thirdBo, okThird := 3, true
	if c.FormValue("third_bo") != "" {
		thirdBo, okThird = formInt(c, "third_bo", 1, 3, 5)
	}
	if !okBo || !okFinal || !okSemi || !okThird || (c.FormValue("advance") != "" && !okAdvance) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Тохиргоо буруу байна.")
	}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if b.IsChance() {
			if !b.ChanceDone() || len(b.Playoff) > 0 {
				return errConflict
			}
			var winners []uint
			for _, r := range b.Winners {
				winners = append(winners, r.Team.ID)
			}
			if len(winners) != len(b.Opening) {
				// A second chance made before winners were ranked: rank them now.
				winners = s.rankWinners(b)
				if err := storeWinRanks(tx, winners); err != nil {
					return err
				}
			}
			if err := buildPlayoff(tx, b.Tournament.ID, seedQuarters(b, winners), bo, semiBo, finalBo); err != nil {
				return err
			}
			if err := addThirdPlace(tx, b.Tournament.ID, thirdBo); err != nil {
				return err
			}
			return applySlotTimes(tx, b.Tournament.ID)
		}
		if !okAdvance {
			return errBadSettings
		}
		if !b.GroupsDone() || len(b.Playoff) > 0 {
			return errConflict
		}
		var ids []uint
		for place := 1; place <= advance; place++ {
			for _, g := range b.Groups {
				if place <= len(g.Standings) {
					ids = append(ids, g.Standings[place-1].Team.ID)
				}
			}
		}
		return buildPlayoff(tx, b.Tournament.ID, ids, bo, semiBo, finalBo)
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Int("advance", advance).Msg("Playoff created")
	}
	return s.bracketResult(c, err)
}

// adminBracketPlayoffReset takes the playoff back while none of it is played, so a wrong group result
// found after the playoff was made can still be corrected. The groups and their results stay.
func (s *Server) adminBracketPlayoffReset(c fiber.Ctx) error {
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if (len(b.Groups) == 0 && !b.IsChance()) || len(b.Playoff) == 0 || b.PlayoffStarted() {
			return errConflict
		}
		stages := []string{models.StagePlayoff, models.StageThird}
		playoff := tx.Model(&models.Match{}).Select("id").Where("tournament_id = ? AND stage IN ?", b.Tournament.ID, stages)
		if err := tx.Where("match_id IN (?)", playoff).Delete(&models.MatchGame{}).Error; err != nil {
			return err
		}
		return tx.Where("tournament_id = ? AND stage IN ?", b.Tournament.ID, stages).Delete(&models.Match{}).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Msg("Playoff reset")
	}
	return s.bracketResult(c, err)
}

// adminBracketReset deletes the bracket, only while no result has been entered.
func (s *Server) adminBracketReset(c fiber.Ctx) error {
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if b.Results || b.Matches == 0 {
			return errConflict
		}
		ids := tx.Model(&models.Match{}).Select("id").Where("tournament_id = ?", b.Tournament.ID)
		if err := tx.Where("match_id IN (?)", ids).Delete(&models.MatchGame{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tournament_id = ?", b.Tournament.ID).Delete(&models.Match{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&b.Tournament).Update("bracket_drawn_at", nil).Error; err != nil {
			return err
		}
		return tx.Model(&models.Team{}).Where("tournament_id = ?", b.Tournament.ID).Updates(map[string]any{"seed": nil, "chance_rank": nil, "win_rank": nil}).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Msg("Bracket reset")
	}
	return s.bracketResult(c, err)
}

// adminBracketChance makes the second chance once round 1 is played: the five losers ranked by rounds won
// in their loss (teams level on rounds in a random order, every order equally likely), the best going to the
// quarter-finals later, 2nd v 5th and 3rd v 4th now.
func (s *Server) adminBracketChance(c fiber.Ctx) error {
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if !b.IsChance() || !b.OpeningDone() || len(b.Chance) > 0 {
			return errConflict
		}
		type loser struct {
			id     uint
			rounds int
		}
		var ls []loser
		for _, m := range b.Opening {
			l := m.loser()
			ls = append(ls, loser{l.ID, m.roundsWon(l.ID)})
		}
		slices.SortStableFunc(ls, func(a, b loser) int { return cmp.Compare(b.rounds, a.rounds) })
		for i := 0; i < len(ls); {
			j := i
			for j < len(ls) && ls[j].rounds == ls[i].rounds {
				j++
			}
			for k := j - 1; k > i; k-- {
				r := i + s.random(k-i+1)
				ls[k], ls[r] = ls[r], ls[k]
			}
			i = j
		}
		for i, l := range ls {
			if err := tx.Model(&models.Team{}).Where("id = ?", l.id).Update("chance_rank", i+1).Error; err != nil {
				return err
			}
		}
		// The winners are ranked now too, so both rankings show while the second chance is played.
		if err := storeWinRanks(tx, s.rankWinners(b)); err != nil {
			return err
		}
		for p, pair := range [][2]int{{1, 4}, {2, 3}} {
			a, bb := ls[pair[0]].id, ls[pair[1]].id
			m := models.Match{TournamentID: b.Tournament.ID, Stage: models.StageChance, Round: 1, Position: p + 1, Team1ID: &a, Team2ID: &bb, BestOf: b.Opening[0].BestOf, Status: models.MatchReady}
			if err := tx.Create(&m).Error; err != nil {
				return err
			}
		}
		return applySlotTimes(tx, b.Tournament.ID)
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Msg("Second chance created")
	}
	return s.bracketResult(c, err)
}

// adminBracketChanceReset takes the second chance back while none of it is played, so a wrong round-1 result
// can still be corrected; the ranking goes with it.
func (s *Server) adminBracketChanceReset(c fiber.Ctx) error {
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
		}
		if len(b.Chance) == 0 || b.ChanceStarted() || len(b.Playoff) > 0 {
			return errConflict
		}
		chance := tx.Model(&models.Match{}).Select("id").Where("tournament_id = ? AND stage = ?", b.Tournament.ID, models.StageChance)
		if err := tx.Where("match_id IN (?)", chance).Delete(&models.MatchGame{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tournament_id = ? AND stage = ?", b.Tournament.ID, models.StageChance).Delete(&models.Match{}).Error; err != nil {
			return err
		}
		return tx.Model(&models.Team{}).Where("tournament_id = ?", b.Tournament.ID).Updates(map[string]any{"chance_rank": nil, "win_rank": nil}).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Msg("Second chance reset")
	}
	return s.bracketResult(c, err)
}

// parseGames reads the map rows of a result form and checks they decide the match.
// forfeit "1" or "2" names the winner of a match not played.
func parseGames(c fiber.Ctx, bestOf int) ([]models.MatchGame, int, error) {
	if f := c.FormValue("forfeit"); f == "1" || f == "2" {
		return nil, int(f[0] - '0'), nil
	}
	need := bestOf/2 + 1
	var games []models.MatchGame
	wins := [3]int{}
	for n := 1; n <= bestOf; n++ {
		mapName := strings.TrimSpace(c.FormValue(fmt.Sprintf("map%d", n)))
		raw1, raw2 := c.FormValue(fmt.Sprintf("a%d", n)), c.FormValue(fmt.Sprintf("b%d", n))
		if raw1 == "" && raw2 == "" {
			continue
		}
		a, err1 := strconv.Atoi(raw1)
		b, err2 := strconv.Atoi(raw2)
		if err1 != nil || err2 != nil || a < 0 || b < 0 || a > 99 || b > 99 || a == b || len(mapName) > 40 {
			return nil, 0, errBadResult
		}
		if wins[1] == need || wins[2] == need {
			return nil, 0, errBadResult // a map after the match was decided
		}
		games = append(games, models.MatchGame{N: len(games) + 1, Map: mapName, Score1: a, Score2: b})
		if a > b {
			wins[1]++
		} else {
			wins[2]++
		}
	}
	switch need {
	case wins[1]:
		return games, 1, nil
	case wins[2]:
		return games, 2, nil
	}
	return nil, 0, errBadResult
}

// adminMatchResult saves a match's maps and moves the winner on. Changing a saved result needs a note,
// and is refused once the next match has a result, or a group result once the playoff exists.
func (s *Server) adminMatchResult(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	note := strings.TrimSpace(c.FormValue("note"))

	var match models.Match
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&match, id).Error; err != nil {
			return err
		}
		if match.Team1ID == nil || match.Team2ID == nil || (match.Status != models.MatchReady && match.Status != models.MatchDone) {
			return errConflict
		}
		if match.Status == models.MatchDone && note == "" {
			return errNoteRequired
		}
		if err := s.lockedByLater(tx, match); err != nil {
			return err
		}
		games, side, err := parseGames(c, match.BestOf)
		if err != nil {
			return err
		}
		if note != "" {
			match.Note = note
		}
		return saveResult(tx, &match, games, side, organizer(c))
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("match", id).Uint("winner", *match.WinnerTeamID).Str("note", note).Msg("Match result saved")
	}
	return s.bracketResult(c, err)
}

// saveResult stores a match's maps in place of any it had, gives the match to side 1 or 2 and moves the
// winner (and a semi-final's loser) on. by is who reported it: an organizer, or MatchZy.
func saveResult(tx *gorm.DB, match *models.Match, games []models.MatchGame, side int, by string) error {
	winner := match.Team1ID
	if side == 2 {
		winner = match.Team2ID
	}
	if err := tx.Where("match_id = ?", match.ID).Delete(&models.MatchGame{}).Error; err != nil {
		return err
	}
	for i := range games {
		games[i].ID, games[i].MatchID = 0, match.ID
		if err := tx.Create(&games[i]).Error; err != nil {
			return err
		}
	}
	match.WinnerTeamID, match.Status, match.ReportedBy = winner, models.MatchDone, by
	if err := tx.Save(match).Error; err != nil {
		return err
	}
	if err := setSlot(tx, *match, winner); err != nil {
		return err
	}
	loser := match.Team1ID
	if *winner == *match.Team1ID {
		loser = match.Team2ID
	}
	return setLoserSlot(tx, *match, loser)
}

// lockedByLater refuses to change a match whose winner (or loser) already played on, or whose stage the next
// stage was made from.
func (s *Server) lockedByLater(tx *gorm.DB, m models.Match) error {
	for stage, after := range map[string]struct {
		next string
		err  error
	}{models.StageOpening: {models.StageChance, errChanceMade}, models.StageChance: {models.StagePlayoff, errQuartersMade}} {
		if m.Stage != stage {
			continue
		}
		var made int64
		if err := tx.Model(&models.Match{}).Where("tournament_id = ? AND stage = ?", m.TournamentID, after.next).Count(&made).Error; err != nil {
			return err
		}
		if made > 0 {
			return after.err
		}
	}
	if m.LoserMatchID != nil {
		var lm models.Match
		if err := tx.First(&lm, *m.LoserMatchID).Error; err != nil {
			return err
		}
		if lm.Status == models.MatchDone {
			return errLoserPlayed
		}
	}
	if m.Stage == models.StageGroup {
		var playoff int64
		if err := tx.Model(&models.Match{}).Where("tournament_id = ? AND stage = ?", m.TournamentID, models.StagePlayoff).Count(&playoff).Error; err != nil {
			return err
		}
		if playoff > 0 {
			return errPlayoffMade
		}
	}
	if m.NextMatchID == nil {
		return nil
	}
	var next models.Match
	if err := tx.First(&next, *m.NextMatchID).Error; err != nil {
		return err
	}
	if next.Status == models.MatchDone {
		return errLaterPlayed
	}
	return nil
}

// adminMatchClear takes a result back, with a note, and empties the winner's place in the next match.
func (s *Server) adminMatchClear(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	note := strings.TrimSpace(c.FormValue("note"))
	if note == "" {
		return s.bracketResult(c, errNoteRequired)
	}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		var match models.Match
		if err := tx.First(&match, id).Error; err != nil {
			return err
		}
		if match.Status != models.MatchDone {
			return errConflict
		}
		if err := s.lockedByLater(tx, match); err != nil {
			return err
		}
		if err := tx.Where("match_id = ?", match.ID).Delete(&models.MatchGame{}).Error; err != nil {
			return err
		}
		// The maps' lines go with the result; a replay writes them again.
		if err := tx.Where("match_id = ?", match.ID).Delete(&models.MapStat{}).Error; err != nil {
			return err
		}
		if err := tx.Where("match_id = ?", match.ID).Delete(&models.MapLog{}).Error; err != nil {
			return err
		}
		match.WinnerTeamID, match.Status, match.Note, match.ReportedBy = nil, models.MatchReady, note, organizer(c)
		if err := tx.Save(&match).Error; err != nil {
			return err
		}
		// A replay loads the match on the server again. A finished web veto unlocks, so the replay uses its maps;
		// an unfinished one stays locked, so MatchZy runs its own veto again instead of the deadline finishing
		// the web one at random.
		var steps int64
		if err := tx.Model(&models.VetoStep{}).Where("match_id = ?", match.ID).Count(&steps).Error; err != nil {
			return err
		}
		if order := vetoOrder[match.BestOf]; len(order) > 0 && int(steps) >= len(order) {
			if err := tx.Model(&models.MatchVeto{}).Where("match_id = ?", match.ID).Update("served_at", nil).Error; err != nil {
				return err
			}
		}
		if err := setSlot(tx, match, nil); err != nil {
			return err
		}
		return setLoserSlot(tx, match, nil)
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("match", id).Str("note", note).Msg("Match result cleared")
	}
	return s.bracketResult(c, err)
}

// adminMatchSchedule sets or clears a match's start time, entered in Ulaanbaatar time.
func (s *Server) adminMatchSchedule(c fiber.Ctx) error {
	id := fiber.Params[uint](c, "id")
	var at *time.Time
	if raw := c.FormValue("at"); raw != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", raw, ulaanbaatar)
		if err != nil {
			return c.Status(fiber.StatusUnprocessableEntity).SendString("Цаг буруу байна.")
		}
		at = &t
	}
	res := s.DB.Model(&models.Match{}).Where("id = ?", id).Update("scheduled_at", at)
	if res.Error == nil && res.RowsAffected == 0 {
		return c.SendStatus(fiber.StatusNotFound)
	}
	return s.bracketResult(c, res.Error)
}

func (s *Server) bracketResult(c fiber.Ctx, err error) error {
	switch {
	case err == nil:
		return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/bracket") // the page puts the match back where it was
	case errors.Is(err, errBadResult):
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Оноо буруу байна: map бүр тэнцээгүй байх ёстой, ялагч тодорсны дараа дахин map оруулахгүй.")
	case errors.Is(err, errNoteRequired):
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Үр дүнг өөрчлөх, цуцлах шалтгаанаа бичнэ үү.")
	case errors.Is(err, errPlayoffMade):
		return c.Status(fiber.StatusConflict).SendString("Playoff үүссэн тул группийн үр дүн түгжигдсэн. Засахын тулд эхлээд playoff-ыг устгана уу (playoff-т үр дүн ороогүй үед боломжтой).")
	case errors.Is(err, errChanceMade):
		return c.Status(fiber.StatusConflict).SendString("2-р боломж үүссэн тул 1-р тойргийн үр дүн түгжигдсэн. Засахын тулд эхлээд 2-р боломжийг устгана уу (тэнд үр дүн ороогүй үед боломжтой).")
	case errors.Is(err, errQuartersMade):
		return c.Status(fiber.StatusConflict).SendString("Шөвгийн 8 үүссэн тул 2-р боломжийн үр дүн түгжигдсэн. Засахын тулд эхлээд шөвгийн 8-ыг устгана уу (тэнд үр дүн ороогүй үед боломжтой).")
	case errors.Is(err, errNeedTen):
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Энэ формат яг 10 багт зориулсан.")
	case errors.Is(err, errLoserPlayed):
		return c.Status(fiber.StatusConflict).SendString("Хожигдсон баг 3-р байрын тоглолтод тоглосон байна. Эхлээд тэр тоглолтын үр дүнг цуцална уу.")
	case errors.Is(err, errBadSettings):
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Тохиргоо буруу байна.")
	case errors.Is(err, errLaterPlayed):
		return c.Status(fiber.StatusConflict).SendString("Ялагч дараагийн шатанд тоглосон байна. Эхлээд тэр тоглолтын үр дүнг цуцална уу.")
	case errors.Is(err, errTooFew):
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Баг хүрэлцэхгүй байна.")
	case errors.Is(err, errConflict):
		return c.Status(fiber.StatusConflict).SendString("Bracket өөрчлөгдсөн байна. Хуудсаа шинэчилнэ үү.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	}
	return err
}

type bracketPage struct {
	CSRF    string
	Bracket bracketState
	OBS     bool
	MyTeam  uint // the signed-in viewer's team, marked on the public bracket; 0 for none
	// PendingLogos counts captains' logos waiting for an organizer, pointed at from the organizer's page.
	PendingLogos int64
	// LiveLoads are the ready matches with the console line that loads each on the MatchZy server.
	LiveLoads []liveLoad
	// Voices are the teams with their Discord voice channel links, for the organizer's form.
	Voices []teamVoice
}

func (s *Server) adminBracket(c fiber.Ctx) error {
	csrf, _ := c.Locals("csrf").(string)
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	page := bracketPage{CSRF: csrf, Bracket: b}
	if err := s.DB.Model(&models.TeamLogo{}).Where("status = ?", models.LogoPending).Count(&page.PendingLogos).Error; err != nil {
		return err
	}
	if page.LiveLoads, err = s.liveLoads(b); err != nil {
		return err
	}
	if page.Voices, err = s.teamVoices(b); err != nil {
		return err
	}
	return s.render(c, "adminbracket", page)
}

// bracket is the public bracket; ?obs=1 drops the header for a stream overlay.
func (s *Server) bracket(c fiber.Ctx) error {
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-cache")
	page := bracketPage{Bracket: b, OBS: c.Query("obs") == "1"}
	if me, _ := s.Current(c); me != nil && !page.OBS {
		team, err := myTeam(s.DB, me.ID)
		if err != nil {
			return err
		}
		if team != nil {
			page.MyTeam = team.ID
		}
	}
	return s.render(c, "bracket", page)
}

// rollWindow is how long after a shuffle draw pages still play it; the names of sixteen teams stop inside it.
const rollWindow = 15 * time.Second

// liveBracket loads the bracket as viewers see it now: just after a shuffle draw, marked to play the draw.
// The page is told how long ago the draw was, so names stop at the same moment on every screen and a page
// that arrives after they stopped shows the bracket as it is.
func (s *Server) liveBracket() (bracketState, error) {
	b, err := loadBracket(s.DB)
	if at := b.Tournament.BracketDrawnAt; err == nil && at != nil && b.Matches > 0 {
		if gone := s.Now().Sub(*at); gone < rollWindow {
			b.Roll, b.RollMS = at.UnixNano(), max(gone, 0).Milliseconds()
		}
	}
	if err == nil {
		err = s.attachLive(&b)
	}
	if err == nil {
		err = s.attachVeto(&b)
	}
	if err == nil {
		markLate(&b, s.Now())
	}
	return b, err
}

func (s *Server) bracketBoard(c fiber.Ctx) error {
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	if c.Query("v") == b.Version {
		return c.SendStatus(fiber.StatusNoContent) // unchanged: htmx keeps the page as it is
	}
	return s.render(c, "bracketboard", bracketPage{Bracket: b, OBS: c.Query("obs") == "1"})
}

// matchAdmin is one match on the admin page with the form token it needs.
type matchAdmin struct {
	M    matchView
	CSRF string
}

func madmin(m matchView, csrf string) matchAdmin { return matchAdmin{m, csrf} }

// seq is 1..n for ranging over map rows in templates.
func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

// gameAt is map n of a match, or an empty row.
func gameAt(games []models.MatchGame, n int) models.MatchGame {
	for _, g := range games {
		if g.N == n {
			return g
		}
	}
	return models.MatchGame{}
}

// ub shows a stored time in Ulaanbaatar time.
func ub(t *time.Time) time.Time { return t.In(ulaanbaatar) }
