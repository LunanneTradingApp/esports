package handlers

import (
	"fmt"
	"strings"

	"lunanne-esports/models"
)

// The second-chance format drawn as one bracket on wide screens: round 1 on the left, its winners joining
// at the draw and fanning into the quarter-finals, then the semi-finals, the final and the third-place match;
// below, in its own lane, the round-1 losers' ranking and the second chance. Places in the quarter-finals name
// where their team comes from, so no line has to cross between the lanes. Positions are fixed pixels: a match
// card is a 24 px label over two 44 px sides.

type flowCard struct {
	X, Y, W int
	M       matchView
}

type flowHead struct {
	X, Y, W int
	Text    string
	Lane    bool
}

type flowNote struct {
	X, Y      int
	Text, Sub string
}

type flowRow struct {
	loserRow
	Target string // where the team goes: the quarter-final or its second-chance match
}

type flowView struct {
	Width, Height    int
	Cards            []flowCard
	Heads            []flowHead
	Notes            []flowNote
	Paths            []string // connector lines, as SVG path data
	Drops            []string // losers dropping to the ranking or to third place, dashed
	Rows             []flowRow
	RankX, RankY     int
	RankW            int
	DrawX, DrawY     int
	CupX, CupY       int
	ViewBox          string
	LaneY, LaneWidth int
}

// placeholder is a match that does not exist yet, shown with where its teams will come from.
func placeholder(code string, hint1, hint2 string) matchView {
	return matchView{Match: models.Match{Status: models.MatchPending}, Code: code, Hint1: hint1, Hint2: hint2}
}

// withHints names where a match's still empty sides come from.
func withHints(m matchView, hint1, hint2 string) matchView {
	m.Hint1, m.Hint2 = hint1, hint2
	return m
}

func pathData(pts ...int) string {
	var sb strings.Builder
	for i := 0; i+1 < len(pts); i += 2 {
		if i == 0 {
			fmt.Fprintf(&sb, "M%d %d", pts[i], pts[i+1])
		} else {
			fmt.Fprintf(&sb, " L%d %d", pts[i], pts[i+1])
		}
	}
	return sb.String()
}

// Flow lays out the second-chance format as one bracket; nil for every other format.
func (b bracketState) Flow() *flowView {
	if !b.IsChance() {
		return nil
	}
	const w, wLast, laneY = 220, 270, 760
	x := [4]int{30, 310, 570, 830}
	top := func(y int) int { return y + 46 } // centre of side 1
	bot := func(y int) int { return y + 91 } // centre of side 2
	mid := func(y int) int { return y + 69 } // between the sides
	f := &flowView{Width: 1110, Height: 1060, ViewBox: "0 0 1110 1060", LaneY: laneY - 52, LaneWidth: 1100}
	for i, h := range []string{"1-р тойрог", "Шөвгийн 8", "Хагас шигшээ", "Финал"} {
		f.Heads = append(f.Heads, flowHead{X: x[i], Y: 0, W: map[bool]int{true: wLast, false: w}[i == 3], Text: h})
	}
	f.Heads = append(f.Heads, flowHead{X: x[3], Y: 520, W: wLast, Text: "3-р байр"})

	// Round 1, and the round-1 match each winner came from.
	r1y := []int{50, 170, 290, 410, 530}
	from := map[uint]string{}
	for i, m := range b.Opening {
		if i >= len(r1y) {
			break
		}
		f.Cards = append(f.Cards, flowCard{X: x[0], Y: r1y[i], W: w, M: m})
		if m.Status == models.MatchDone {
			winner := m.Team1
			if m.won(2) {
				winner = m.Team2
			}
			from[winner.ID] = m.Code
		}
	}

	// Quarter-finals: drawn, or the places waiting for the draw.
	qy := []int{80, 230, 380, 530}
	back := []string{"", "Эрэмбэ 1", "2·1", "2·2"}
	if len(b.Playoff) > 0 && len(b.Playoff[0].Matches) == 4 {
		for i, m := range b.Playoff[0].Matches {
			if m.Team1 != nil {
				m.Tag1 = from[m.Team1.ID]
			}
			m.Tag2 = back[i]
			if i == 0 && m.Team2 != nil {
				m.Tag2 = from[m.Team2.ID]
			}
			f.Cards = append(f.Cards, flowCard{X: x[1], Y: qy[i], W: w, M: m})
		}
	} else {
		hints := []string{"Ялагч · сугалаа", "Эрэмбэ 1", "2·1-ийн ялагч", "2·2-ийн ялагч"}
		for i, code := range []string{"A", "B", "C", "D"} {
			second := hints[i]
			if i == 0 {
				second = hints[0]
			}
			f.Cards = append(f.Cards, flowCard{X: x[1], Y: qy[i], W: w, M: placeholder(code, hints[0], second)})
		}
	}

	// Semi-finals, final and third place, with where their teams come from.
	sy := []int{155, 455}
	semis := []matchView{placeholder("E", "", ""), placeholder("F", "", "")}
	final := placeholder("G", "", "")
	third := placeholder("H", "", "")
	if len(b.Playoff) == 3 {
		semis = b.Playoff[1].Matches
		final = b.Playoff[2].Matches[0]
	}
	if b.Third != nil {
		third = *b.Third
	}
	f.Cards = append(f.Cards,
		flowCard{X: x[2], Y: sy[0], W: w, M: withHints(semis[0], "A-ийн ялагч", "B-ийн ялагч")},
		flowCard{X: x[2], Y: sy[1], W: w, M: withHints(semis[1], "C-ийн ялагч", "D-ийн ялагч")},
		flowCard{X: x[3], Y: 305, W: wLast, M: withHints(final, "E-ийн ялагч", "F-ийн ялагч")},
		flowCard{X: x[3], Y: 560, W: wLast, M: withHints(third, "E-ийн хожигдогч", "F-ийн хожигдогч")},
	)
	f.CupX, f.CupY = x[3]+75, 150

	// The lane below: the ranking and the second chance.
	f.Heads = append(f.Heads, flowHead{X: 0, Y: laneY - 52, W: 1100, Text: "2-р боломж", Lane: true})
	f.RankX, f.RankY, f.RankW = x[0], laneY, 500
	targets := map[int]string{1: "→ B", 2: "→ 2·1", 5: "→ 2·1", 3: "→ 2·2", 4: "→ 2·2"}
	for _, r := range b.Losers {
		f.Rows = append(f.Rows, flowRow{loserRow: r, Target: targets[r.Rank]})
	}
	cy := []int{laneY + 20, laneY + 160}
	chance := []matchView{placeholder("2·1", "Эрэмбэ 2", "Эрэмбэ 5"), placeholder("2·2", "Эрэмбэ 3", "Эрэмбэ 4")}
	if len(b.Chance) == 2 {
		chance = b.Chance
	}
	for i, m := range chance {
		f.Cards = append(f.Cards, flowCard{X: x[2], Y: cy[i], W: w, M: m})
		f.Notes = append(f.Notes, flowNote{X: x[3], Y: cy[i] + 40, Text: fmt.Sprintf("Ялагч → шөвгийн 8 (%s)", []string{"C", "D"}[i]), Sub: "Хожигдогч → 9–10-р байр"})
	}

	// Lines: round-1 winners meet at the draw and fan into the quarter-finals' places for winners.
	bus := 280
	for _, y := range r1y {
		f.Paths = append(f.Paths, pathData(x[0]+w, mid(y), bus, mid(y)))
	}
	f.Paths = append(f.Paths, pathData(bus, mid(r1y[0]), bus, mid(r1y[4])))
	for _, y := range []int{top(qy[0]), bot(qy[0]), top(qy[1]), top(qy[2]), top(qy[3])} {
		f.Paths = append(f.Paths, pathData(bus, y, x[1], y))
	}
	f.DrawX, f.DrawY = bus-13, mid(r1y[2])-50
	pair := func(y1, y2, x0, x1, to int) {
		f.Paths = append(f.Paths, pathData(x0, mid(y1), x0+20, mid(y1), x0+20, mid(y2), x0, mid(y2)), pathData(x0+20, to, x1, to))
	}
	pair(qy[0], qy[1], x[1]+w, x[2], mid(sy[0]))
	pair(qy[2], qy[3], x[1]+w, x[2], mid(sy[1]))
	pair(sy[0], sy[1], x[2]+w, x[3], mid(305))
	// The ranking feeds the two second-chance matches.
	f.Paths = append(f.Paths,
		pathData(f.RankX+f.RankW, laneY+96, x[2]-20, laneY+96, x[2]-20, mid(cy[0]), x[2], mid(cy[0])),
		pathData(f.RankX+f.RankW, laneY+168, x[2]-20, laneY+168, x[2]-20, mid(cy[1]), x[2], mid(cy[1])))
	// Losers drop: round 1 down to the ranking, the semi-finals into third place.
	for _, y := range r1y {
		f.Drops = append(f.Drops, pathData(x[0], mid(y), 14, mid(y)))
	}
	f.Drops = append(f.Drops,
		pathData(14, mid(r1y[0]), 14, laneY+60, x[0], laneY+60),
		pathData(x[2]+w/2, sy[0]+114, x[2]+w/2, sy[0]+150, x[3]-25, sy[0]+150, x[3]-25, top(560), x[3], top(560)),
		pathData(x[2]+w/2, sy[1]+114, x[2]+w/2, sy[1]+145, x[3]-15, sy[1]+145, x[3]-15, bot(560), x[3], bot(560)))
	// Cards in the flow show captains' names without «-ийн баг», so they fit the narrower columns.
	for i := range f.Cards {
		f.Cards[i].M.Short = true
	}
	return f
}
