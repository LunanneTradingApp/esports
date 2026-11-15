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

	"github.com/gofiber/fiber/v3"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	formatSingle = "single"
	formatGroups = "groups"
)

var (
	errTooFew       = errors.New("too few teams")
	errNoteRequired = errors.New("note required")
	errLaterPlayed  = errors.New("later match played")
	errPlayoffMade  = errors.New("playoff made")
	errBadResult    = errors.New("bad result")
)

// bracketTeam is a team as the bracket shows it.
type bracketTeam struct {
	ID      uint
	Label   string
	Seed    int
	Total   int
	Members []draftMember
	Mono    string // two letters standing in for a logo
	Hue     int    // the team's colour on its monogram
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
	Empty        bool   // a playoff place no team can reach, kept for the tree's shape and hidden
}

// earlier orders ready matches for "next match": a set start time first, then groups before the playoff, then bracket order.
func earlier(a, b models.Match) bool {
	switch {
	case a.ScheduledAt != nil && b.ScheduledAt == nil:
		return true
	case a.ScheduledAt == nil && b.ScheduledAt != nil:
		return false
	case a.ScheduledAt != nil && !a.ScheduledAt.Equal(*b.ScheduledAt):
		return a.ScheduledAt.Before(*b.ScheduledAt)
	case a.Stage != b.Stage:
		return a.Stage == models.StageGroup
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
}

func side(m matchView, n int) sideView {
	t := m.Team1
	if n == 2 {
		t = m.Team2
	}
	won := m.won(n)
	// A pass's team comes in on side 1; side 2 stays the bye.
	return sideView{T: t, Won: won, Lost: m.Status == models.MatchDone && !won, Bye: m.Status == models.MatchBye && n == 2, Score: m.Score(n)}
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
	Playoff    []roundView
	Champion   *bracketTeam
	Placements []placement
	Matches    int
	Results    bool // a result has been entered (byes do not count)
	Next       *matchView
	NextStage  string // round or group name of the next match
	Roll       int64  // set while a shuffle draw plays: the pages roll the team names, once for each viewer
	RollMS     int64  // milliseconds since that draw when the page was made, so every screen's names stop together
	Version    string // changes whenever anything on the bracket does, so a poll can skip unchanged pages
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
		bt := &bracketTeam{ID: t.ID, Label: t.Label(), Seed: i + 1, Total: t.Total, Members: t.Members, Mono: monogram(t.Label()), Hue: teamHues[int(t.ID)%len(teamHues)]}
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
	state.Version = fmt.Sprintf("%d.%d.%d", len(matches), len(games), newest.UnixNano())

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
	// An empty place: a first-round bye with no team, or a later match whose two feeders are empty.
	for r := range state.Playoff {
		for i := range state.Playoff[r].Matches {
			m := &state.Playoff[r].Matches[i]
			if m.Status != models.MatchBye || m.Team1ID != nil || m.Team2ID != nil {
				continue
			}
			if r == 0 {
				m.Empty = true
				continue
			}
			prev := state.Playoff[r-1].Matches
			m.Empty = 2*i+1 < len(prev) && prev[2*i].Empty && prev[2*i+1].Empty
		}
	}
	code := 0
	for r := range state.Playoff {
		for m := range state.Playoff[r].Matches {
			if state.Playoff[r].Matches[m].Empty {
				continue
			}
			state.Playoff[r].Matches[m].Code = matchCode(code)
			code++
		}
	}
	for g := range state.Groups {
		for m := range state.Groups[g].Matches {
			state.Groups[g].Matches[m].Code = fmt.Sprintf("%s·%d", state.Groups[g].Name, m+1)
		}
	}
	for i := range state.Playoff {
		state.Playoff[i].Name = roundName(i+1, playoffRounds)
		// A quarter-final is eight teams in four matches; a round with a pass or an empty place is not one.
		if playoffRounds-(i+1) == 2 && slices.ContainsFunc(state.Playoff[i].Matches, func(m matchView) bool { return m.Status == models.MatchBye }) {
			state.Playoff[i].Name = fmt.Sprintf("%d-р тойрог", i+1)
		}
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

	if n := len(state.Playoff); n > 0 && len(state.Playoff[n-1].Matches) == 1 {
		final := state.Playoff[n-1].Matches[0]
		if final.Status == models.MatchDone && final.WinnerTeamID != nil {
			state.Champion = teams[*final.WinnerTeamID]
			state.Placements = placements(state)
		}
	}
	return state, nil
}

// matchCode names playoff matches A, B, C … in bracket order, then AA, AB … if a bracket ever has more.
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

// pairAllSlots marks which first-round slots of a bracket of size slots (a power of two) hold one of
// n teams, so that every round pairs all its teams: 10 teams play 5 matches, then 5 teams play 2 while
// one goes on, then 3 play 1 while one goes on, then the final. A team going on without playing (a
// pass) sits in the first slot of its match, and no pass sits below another, so no team passes twice.
func pairAllSlots(n, size int) []bool {
	rounds := bits.TrailingZeros(uint(size))
	teams := make([]int, rounds+1) // teams[r]: how many teams play round r
	teams[1] = n
	for r := 1; r < rounds; r++ {
		teams[r+1] = (teams[r] + 1) / 2
	}
	type pass struct{ round, slot int } // the slot, among round's input slots, of a team that passes it
	var passes []pass
	belowPass := func(round, out int) bool {
		for _, p := range passes {
			if out>>(p.round-round-1) == p.slot {
				return true
			}
		}
		return false
	}
	held := []bool{true} // the champion's place; each round down, a held place splits into its match's two
	for r := rounds; r >= 1; r-- {
		left := teams[r] % 2
		in := make([]bool, 2*len(held))
		for out, on := range held {
			if !on {
				continue
			}
			in[2*out] = true
			if left > 0 && !belowPass(r, out) {
				left--
				passes = append(passes, pass{r, 2 * out})
				continue
			}
			in[2*out+1] = true
		}
		held = in
	}
	return held
}

// buildPlayoff makes a single-elimination bracket for teams in seed order. Every round pairs all its
// teams; in a round with an odd number of teams one team goes on without playing (a pass, shown as a bye):
// in the first round the first seed, later the place the bracket leaves for it. Places no team can
// reach are empty matches, kept so the tree keeps its shape and hidden on the pages. Early rounds play
// bo, the semi-finals semiBo and the final finalBo.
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
	// held[r][i]: input slot i of round r can get a team.
	held := make([][]bool, rounds+1)
	held[1] = pairAllSlots(n, size)
	for r := 1; r < rounds; r++ {
		held[r+1] = make([]bool, len(held[r])/2)
		for i := range held[r+1] {
			held[r+1][i] = held[r][2*i] || held[r][2*i+1]
		}
	}
	ids := make([][]uint, rounds+2)
	for r := rounds; r >= 1; r-- {
		count := size >> r
		ids[r] = make([]uint, count)
		for p := range count {
			m := models.Match{TournamentID: cup, Stage: models.StagePlayoff, Round: r, Position: p + 1, BestOf: bo, Status: models.MatchPending}
			if !held[r][2*p+1] {
				m.Status = models.MatchBye // a pass, or an empty match when neither side can get a team
			}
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
	// Seeds fill the first-round slots: the first seed takes a first-round pass if there is one, the rest
	// go in bracket order, so the top seeds meet last.
	order := seedOrder(size)
	var places []int
	for p := range size / 2 {
		if held[1][2*p] && !held[1][2*p+1] {
			places = append(places, 2*p)
		}
	}
	var rest []int
	for i, on := range held[1] {
		if on && !slices.Contains(places, i) {
			rest = append(rest, i)
		}
	}
	slices.SortFunc(rest, func(a, b int) int { return cmp.Compare(order[a], order[b]) })
	places = append(places, rest...)
	slot := make([]*uint, size)
	for seed, i := range places {
		id := teams[seed]
		slot[i] = &id
	}
	for p := range size / 2 {
		var m models.Match
		if err := tx.First(&m, ids[1][p]).Error; err != nil {
			return err
		}
		m.Team1ID, m.Team2ID = slot[2*p], slot[2*p+1]
		var through *uint
		switch {
		case m.Team1ID != nil && m.Team2ID != nil:
			m.Status = models.MatchReady
		case m.Team1ID != nil:
			m.Status, m.WinnerTeamID, through = models.MatchBye, m.Team1ID, m.Team1ID
		default:
			continue // an empty match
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

// setSlot puts team (or nobody) into the side of the next match that m feeds. A pass sends the team
// straight on to the match after it.
func setSlot(tx *gorm.DB, m models.Match, team *uint) error {
	if m.NextMatchID == nil {
		return nil
	}
	var next models.Match
	if err := tx.First(&next, *m.NextMatchID).Error; err != nil {
		return err
	}
	if next.Status == models.MatchBye {
		next.Team1ID, next.WinnerTeamID = team, team
		if err := tx.Save(&next).Error; err != nil {
			return err
		}
		return setSlot(tx, next, team)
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
	if !okBo || !okFinal || !okSemi || (format != formatSingle && format != formatGroups) || (format == formatGroups && !okGroups) {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Формат буруу байна.")
	}
	shuffle := c.FormValue("order") == "shuffle"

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
		if shuffle {
			// A fair shuffle: every order of the teams is equally likely.
			for i := len(order) - 1; i > 0; i-- {
				j := s.random(i + 1)
				order[i], order[j] = order[j], order[i]
			}
			now := s.Now()
			drawnAt = &now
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
func (s *Server) adminBracketPlayoff(c fiber.Ctx) error {
	advance, okAdvance := formInt(c, "advance", 1, 2, 3, 4)
	bo, okBo := formInt(c, "bo", 1, 3)
	finalBo, okFinal := formInt(c, "final_bo", 1, 3, 5)
	semiBo, okSemi := semiBestOf(c, bo)
	if !okAdvance || !okBo || !okFinal || !okSemi {
		return c.Status(fiber.StatusUnprocessableEntity).SendString("Тохиргоо буруу байна.")
	}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		b, err := loadBracket(tx)
		if err != nil {
			return err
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
		if len(b.Groups) == 0 || len(b.Playoff) == 0 || b.PlayoffStarted() {
			return errConflict
		}
		playoff := tx.Model(&models.Match{}).Select("id").Where("tournament_id = ? AND stage = ?", b.Tournament.ID, models.StagePlayoff)
		if err := tx.Where("match_id IN (?)", playoff).Delete(&models.MatchGame{}).Error; err != nil {
			return err
		}
		return tx.Where("tournament_id = ? AND stage = ?", b.Tournament.ID, models.StagePlayoff).Delete(&models.Match{}).Error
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
		return tx.Model(&models.Team{}).Where("tournament_id = ?", b.Tournament.ID).Update("seed", nil).Error
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Msg("Bracket reset")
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
		winner := match.Team1ID
		if side == 2 {
			winner = match.Team2ID
		}
		if err := tx.Where("match_id = ?", match.ID).Delete(&models.MatchGame{}).Error; err != nil {
			return err
		}
		for i := range games {
			games[i].MatchID = match.ID
			if err := tx.Create(&games[i]).Error; err != nil {
				return err
			}
		}
		match.WinnerTeamID, match.Status, match.ReportedBy = winner, models.MatchDone, organizer(c)
		if note != "" {
			match.Note = note
		}
		if err := tx.Save(&match).Error; err != nil {
			return err
		}
		return setSlot(tx, match, winner)
	})
	if err == nil {
		log.Info().Str("organizer", organizer(c)).Uint("match", id).Uint("winner", *match.WinnerTeamID).Str("note", note).Msg("Match result saved")
	}
	return s.bracketResult(c, err)
}

// lockedByLater refuses to change a match whose winner already played on.
func (s *Server) lockedByLater(tx *gorm.DB, m models.Match) error {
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
	// A pass carried the winner on: the match that counts is where it plays next.
	for next.Status == models.MatchBye && next.NextMatchID != nil {
		var after models.Match // a fresh value: gorm would also keep the loaded match's id as a condition
		if err := tx.First(&after, *next.NextMatchID).Error; err != nil {
			return err
		}
		next = after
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
		match.WinnerTeamID, match.Status, match.Note, match.ReportedBy = nil, models.MatchReady, note, organizer(c)
		if err := tx.Save(&match).Error; err != nil {
			return err
		}
		return setSlot(tx, match, nil)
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
}

func (s *Server) adminBracket(c fiber.Ctx) error {
	csrf, _ := c.Locals("csrf").(string)
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	return s.render(c, "adminbracket", bracketPage{CSRF: csrf, Bracket: b})
}

// bracket is the public bracket; ?obs=1 drops the header for a stream overlay.
func (s *Server) bracket(c fiber.Ctx) error {
	b, err := s.liveBracket()
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-cache")
	return s.render(c, "bracket", bracketPage{Bracket: b, OBS: c.Query("obs") == "1"})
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
