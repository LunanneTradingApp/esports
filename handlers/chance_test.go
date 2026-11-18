package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// The second-chance format is for exactly 10 teams.
func TestSecondChanceNeedsTenTeams(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 8)
	res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body(t, res), "10 баг") {
		t.Fatalf("8 teams: %d", res.StatusCode)
	}
}

// Ten teams: round 1 pairs all ten; the five losers are ranked by rounds won (ties drawn); the best goes to
// the quarter-finals, 2nd–5th play a second chance (2 v 5, 3 v 4) whose winners go on and whose losers
// finish 9th–10th. The quarter-finals are seeded by round 1: winners ranked by difference, then rounds,
// then a draw (a forfeit winner last) take seeds 1–5, the teams that came back 6–8 by the losers' ranking,
// and seeds meet 1–8, 4–5, 2–7, 3–6 with no round-1 rematch. Semi-final losers play for third.
func TestSecondChanceBracket(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	if res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "semi_bo": {"3"}, "final_bo": {"3"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", res.StatusCode, body(t, res))
	}
	b := ts.bracketState(t)
	if len(b.Opening) != 5 || len(b.Chance) != 0 || len(b.Playoff) != 0 {
		t.Fatalf("opening %d, chance %d, playoff %d", len(b.Opening), len(b.Chance), len(b.Playoff))
	}
	for _, m := range b.Opening {
		if m.Status != models.MatchReady || m.Team1 == nil || m.Team2 == nil || m.BestOf != 1 {
			t.Fatalf("opening match %s: %s", m.Code, m.Status)
		}
	}
	chance := url.Values{"csrf": {csrf}}
	if res := ts.post(t, "/admin/bracket/chance", chance, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("second chance before round 1 ends: %d", res.StatusCode)
	}

	// Side 1 wins every round-1 match; the losers take 11, 9, 9, 5 rounds and a forfeit (0).
	scores := []url.Values{{"a1": {"13"}, "b1": {"11"}}, {"a1": {"13"}, "b1": {"9"}}, {"a1": {"13"}, "b1": {"9"}}, {"a1": {"13"}, "b1": {"5"}}, {"forfeit": {"1"}}}
	opponent := map[uint]uint{}
	for i, m := range b.Opening {
		if res := ts.result(t, cookie, csrf, m.ID, scores[i]); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("round 1 result: %d %s", res.StatusCode, body(t, res))
		}
		opponent[m.Team1.ID], opponent[m.Team2.ID] = m.Team2.ID, m.Team1.ID
	}
	if res := ts.post(t, "/admin/bracket/chance", chance, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second chance: %d %s", res.StatusCode, body(t, res))
	}
	b = ts.bracketState(t)
	if len(b.Losers) != 5 {
		t.Fatalf("%d losers ranked", len(b.Losers))
	}
	rank := func(i int) uint { return b.Losers[i].Team.ID }
	tied := []uint{b.Opening[1].Team2.ID, b.Opening[2].Team2.ID}
	if rank(0) != b.Opening[0].Team2.ID || !slices.Contains(tied, rank(1)) || !slices.Contains(tied, rank(2)) || rank(1) == rank(2) ||
		rank(3) != b.Opening[3].Team2.ID || rank(4) != b.Opening[4].Team2.ID {
		t.Fatalf("loser ranking %v", b.Losers)
	}
	if b.Losers[0].Rounds != 11 || b.Losers[4].Rounds != 0 || !b.Losers[1].Drawn || !b.Losers[2].Drawn || b.Losers[0].Drawn {
		t.Fatalf("rounds and draws %+v", b.Losers)
	}
	if len(b.Chance) != 2 || b.Chance[0].Team1.ID != rank(1) || b.Chance[0].Team2.ID != rank(4) || b.Chance[1].Team1.ID != rank(2) || b.Chance[1].Team2.ID != rank(3) {
		t.Fatal("second chance must pair 2nd v 5th and 3rd v 4th")
	}
	// Round 1 is locked once the second chance exists; taking the second chance back unlocks it.
	if res := ts.result(t, cookie, csrf, b.Opening[0].ID, url.Values{"a1": {"9"}, "b1": {"13"}, "note": {"x"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("round 1 edit after the second chance: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/bracket/chance/reset", chance, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second chance reset: %d %s", res.StatusCode, body(t, res))
	}
	if after := ts.bracketState(t); len(after.Chance) != 0 || len(after.Losers) != 0 || len(after.Winners) != 0 {
		t.Fatal("reset must remove the second chance and both rankings")
	}
	// Every draw from here takes the last of the tied teams first: [a b] comes out [b a].
	ts.Random = func(int) int { return 0 }
	if res := ts.post(t, "/admin/bracket/chance", chance, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second chance again: %d", res.StatusCode)
	}
	b = ts.bracketState(t)
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, "2-р <em>боломж</em>") || !strings.Contains(page, "Хожигдогчдын <em>эрэмбэ</em>") || strings.Count(page, `<small class="dim drawn">сугалаа</small>`) != 4 || strings.Contains(page, "· сугалаагаар") || !strings.Contains(page, "Ялагчдын <em>эрэмбэ</em>") {
		t.Fatal("the public page must show both rankings and the second chance")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, "Ялагчдын <em>эрэмбэ</em>") {
		t.Fatal("the organizer page must show the winners' ranking")
	}
	// Winners: 13:5 (+8) first; 13:9 and 13:9 (+4) level, drawn; 13:11 (+2); the forfeit winner last.
	w := func(i int) uint { return b.Opening[i].Team1.ID }
	l := func(i int) uint { return b.Opening[i].Team2.ID }
	var ranked []uint
	for _, r := range b.Winners {
		ranked = append(ranked, r.Team.ID)
	}
	if !slices.Equal(ranked, []uint{w(3), w(2), w(1), w(0), w(4)}) {
		t.Fatalf("winner ranking %v, want %v", ranked, []uint{w(3), w(2), w(1), w(0), w(4)})
	}
	if r := b.Winners; r[0].Diff != 8 || r[0].Score != "13:5" || r[0].Drawn || !r[1].Drawn || !r[2].Drawn || r[3].Drawn || !r[4].Forfeit || r[4].Score != "W" {
		t.Fatalf("winner rows %+v", r)
	}
	if r := b.Winners; r[0].Target != "→ A" || r[1].Target != "→ C" || r[2].Target != "→ D" || r[3].Target != "→ B" || r[4].Target != "→ B" {
		t.Fatalf("winner targets %+v", r)
	}
	if !slices.Equal([]uint{rank(0), b.Losers[1].Team.ID, b.Losers[2].Team.ID}, []uint{l(0), l(2), l(1)}) {
		t.Fatal("the drawn losers' tie must come out reversed with the fixed draw")
	}

	quarters := url.Values{"csrf": {csrf}, "bo": {"1"}, "semi_bo": {"3"}, "final_bo": {"3"}, "third_bo": {"3"}}
	if res := ts.post(t, "/admin/bracket/playoff", quarters, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("quarter-finals before the second chance ends: %d", res.StatusCode)
	}
	back := []uint{rank(0)}
	for _, m := range b.Chance {
		if res := ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"7"}}); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("second chance result: %d", res.StatusCode)
		}
		back = append(back, m.Team1.ID)
	}
	// A second chance made before the winners' ranking existed: the quarter-finals rank the winners then.
	ts.DB.Model(&models.Team{}).Where("win_rank IS NOT NULL").Update("win_rank", nil)
	if res := ts.post(t, "/admin/bracket/playoff", quarters, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("quarter-finals: %d %s", res.StatusCode, body(t, res))
	}
	b = ts.bracketState(t)
	if len(b.Playoff) != 3 || len(b.Playoff[0].Matches) != 4 || b.Third == nil || b.Third.BestOf != 3 {
		t.Fatalf("playoff shape: %d rounds, third %v", len(b.Playoff), b.Third)
	}
	qf := b.Playoff[0].Matches
	// Came back, strongest first: Эрэмбэ 1 (l0), then the second-chance winners l2 and l1. Seeding 1–8 would
	// put winner 2 (w2) against l2, the team it beat, so winners 1–3 take the first order with no rematch:
	// w3 v l1, w2 v l0, w1 v l2; winners 4 and 5 meet.
	if !slices.Equal(back, []uint{l(0), l(2), l(1)}) {
		t.Fatalf("teams that came back %v", back)
	}
	want := [][2]uint{{w(3), l(1)}, {w(0), w(4)}, {w(2), l(0)}, {w(1), l(2)}}
	for i, m := range qf {
		if got := [2]uint{m.Team1.ID, m.Team2.ID}; got != want[i] {
			t.Fatalf("quarter-final %s is %v, want %v", m.Code, got, want[i])
		}
		if opponent[m.Team2.ID] == m.Team1.ID {
			t.Fatalf("quarter-final %s is a round-1 rematch", m.Code)
		}
	}
	if b.Winners[0].Team.ID != w(3) || b.Winners[4].Team.ID != w(4) {
		t.Fatal("the quarter-finals must store the winners' ranking they made")
	}
	// The second chance is locked now.
	if res := ts.result(t, cookie, csrf, b.Chance[0].ID, url.Values{"a1": {"2"}, "b1": {"13"}, "note": {"x"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("second chance edit after the quarter-finals: %d", res.StatusCode)
	}

	play := func(m matchView) {
		t.Helper()
		form := url.Values{"a1": {"13"}, "b1": {"6"}}
		if m.BestOf == 3 {
			form = url.Values{"a1": {"13"}, "b1": {"6"}, "a2": {"13"}, "b2": {"8"}}
		}
		if res := ts.result(t, cookie, csrf, m.ID, form); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s result: %d %s", m.Code, res.StatusCode, body(t, res))
		}
	}
	for _, m := range qf {
		play(m)
	}
	for _, m := range ts.bracketState(t).Playoff[1].Matches {
		play(m)
	}
	b = ts.bracketState(t)
	semis := b.Playoff[1].Matches
	if b.Third.Status != models.MatchReady || b.Third.Team1.ID != *semis[0].Team2ID || b.Third.Team2.ID != *semis[1].Team2ID {
		t.Fatal("the semi-final losers must meet for third place")
	}
	play(*b.Third)
	if res := ts.result(t, cookie, csrf, semis[0].ID, url.Values{"a1": {"6"}, "b1": {"13"}, "a2": {"6"}, "b2": {"13"}, "note": {"x"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("semi-final edit after third place: %d", res.StatusCode)
	}
	play(b.Playoff[2].Matches[0])

	b = ts.bracketState(t)
	var places []string
	for _, p := range b.Placements {
		places = append(places, p.Place)
	}
	if b.Champion == nil || strings.Join(places, ",") != "1,2,3,4,5–8,5–8,5–8,5–8,9–10,9–10" {
		t.Fatalf("placements %v", places)
	}
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, "3-р <em>байр</em>") {
		t.Fatal("the public page must show the third-place match")
	}
}

// The overlay is one screen high: while the second chance is played it shows the ranking and the second
// chance without round 1, and once the playoff exists the third-place match sits in the tree. Placings wait
// for the third-place match; a semi-final change moves its loser; a semi-final locked by the third-place
// match says so; and the playoff can be taken back and made again with one third-place match.
func TestSecondChanceOverlayAndThirdPlace(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	for i, m := range ts.bracketState(t).Opening {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {fmt.Sprint(i + 1)}})
	}
	ts.post(t, "/admin/bracket/chance", url.Values{"csrf": {csrf}}, cookie)
	obs := body(t, ts.get(t, "/bracket?obs=1"))
	if !strings.Contains(obs, "2-р <em>боломж</em>") || strings.Contains(obs, `>#1</a>`) {
		t.Fatal("while the second chance is played the overlay must show it without round 1")
	}
	for _, m := range ts.bracketState(t).Chance {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"4"}})
	}
	playoff := url.Values{"csrf": {csrf}, "bo": {"1"}, "semi_bo": {"1"}, "final_bo": {"1"}, "third_bo": {"1"}}
	ts.post(t, "/admin/bracket/playoff", playoff, cookie)
	// Taken back and made again: still one third-place match.
	if res := ts.post(t, "/admin/bracket/playoff/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("playoff reset: %d", res.StatusCode)
	}
	if b := ts.bracketState(t); len(b.Playoff) != 0 || b.Third != nil {
		t.Fatal("the playoff reset must remove the third-place match too")
	}
	ts.post(t, "/admin/bracket/playoff", playoff, cookie)
	var thirds int64
	ts.DB.Model(&models.Match{}).Where("stage = ?", models.StageThird).Count(&thirds)
	if thirds != 1 {
		t.Fatalf("%d third-place matches", thirds)
	}
	if obs := body(t, ts.get(t, "/bracket?obs=1")); !strings.Contains(obs, `class="t-third"`) {
		t.Fatal("the overlay must show the third-place match in the tree")
	}

	b := ts.bracketState(t)
	for _, m := range b.Playoff[0].Matches {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	}
	semis := ts.bracketState(t).Playoff[1].Matches
	for _, m := range semis {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	}
	// Changing a semi-final moves the new loser into the third-place match; clearing it empties the place.
	ts.result(t, cookie, csrf, semis[0].ID, url.Values{"a1": {"5"}, "b1": {"13"}, "note": {"оноо солигдсон"}})
	if third := ts.bracketState(t).Third; third.Team1 == nil || third.Team1.ID != *semis[0].Team1ID {
		t.Fatal("the changed semi-final's new loser must take its third-place slot")
	}
	ts.post(t, fmt.Sprintf("/admin/matches/%d/clear", semis[0].ID), url.Values{"csrf": {csrf}, "note": {"дахин"}}, cookie)
	if third := ts.bracketState(t).Third; third.Team1 != nil || third.Status != models.MatchPending {
		t.Fatal("clearing a semi-final must empty its third-place slot")
	}
	ts.result(t, cookie, csrf, semis[0].ID, url.Values{"a1": {"13"}, "b1": {"5"}})

	// The final first: the champion shows, the placings wait for third place.
	b = ts.bracketState(t)
	ts.result(t, cookie, csrf, b.Playoff[2].Matches[0].ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if b = ts.bracketState(t); b.Champion == nil || len(b.Placements) != 0 {
		t.Fatalf("champion %v, %d placings before third place", b.Champion, len(b.Placements))
	}
	ts.result(t, cookie, csrf, b.Third.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if b = ts.bracketState(t); len(b.Placements) != 10 {
		t.Fatalf("%d placings after third place", len(b.Placements))
	}
	if msg := body(t, ts.result(t, cookie, csrf, semis[1].ID, url.Values{"a1": {"5"}, "b1": {"13"}, "note": {"x"}})); !strings.Contains(msg, "3-р байр") {
		t.Fatalf("the lock must name the third-place match: %q", msg)
	}
}

// «Ойролцоо түвшинтэй нь»: round 1 pairs neighbours by the teams' exact average level (a «?» player left out),
// 1st v 2nd, 3rd v 4th … with ties put in a random order; the pages play the draw. It is for this format only.
func TestSecondChanceNeighbourPairs(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	form := url.Values{"csrf": {csrf}, "format": {"single"}, "order": {"close"}, "bo": {"1"}, "final_bo": {"3"}}
	if res := ts.post(t, "/admin/bracket/create", form, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("neighbour pairing outside the second-chance format: %d", res.StatusCode)
	}
	form.Set("format", "chance")
	if res := ts.post(t, "/admin/bracket/create", form, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", res.StatusCode, body(t, res))
	}
	b := ts.bracketState(t)
	avg := func(team *bracketTeam) float64 {
		sum, n := 0, 0
		for _, m := range team.Members {
			if m.Level != nil && *m.Level != 0 {
				sum, n = sum+*m.Level, n+1
			}
		}
		return float64(sum) / float64(max(n, 1))
	}
	var all []float64
	var pairs [][2]float64
	for _, m := range b.Opening {
		a, c := avg(m.Team1), avg(m.Team2)
		all = append(all, a, c)
		pairs = append(pairs, [2]float64{max(a, c), min(a, c)})
	}
	slices.SortFunc(all, func(x, y float64) int { return cmpFloat(y, x) })
	slices.SortFunc(pairs, func(x, y [2]float64) int { return cmpFloat(y[0], x[0]) })
	for i, p := range pairs {
		if p[0] != all[2*i] || p[1] != all[2*i+1] {
			t.Fatalf("pair %d is %v, want neighbours %v and %v (averages %v)", i, p, all[2*i], all[2*i+1], all)
		}
	}
	if b.Tournament.BracketDrawnAt == nil {
		t.Fatal("the pages must play the draw")
	}
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// On a wide screen the second-chance format is one bracket: round 1 and the draw into the quarter-finals on
// top, the ranking and the second chance in a lane below, every place naming where its team comes from. The
// overlay and other formats keep their layout.
func TestSecondChanceFlow(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	page := body(t, ts.get(t, "/bracket"))
	if strings.Contains(page, "Ялагч · сугалаа") || strings.Contains(page, `">Сугалаа</span>`) {
		t.Error("the flow still shows the quarter-final draw")
	}
	for _, want := range []string{`class="flow"`, "Ялагч 1", "Ялагч 5", "Буцаж ирсэн 3", "Буцаж ирсэн 1", "A-ийн ялагч", "E-ийн хожигдогч", `class="fdraw"`, `px">Эрэмбэ</span>`, "Ялагчдын эрэмбэ"} {
		if !strings.Contains(page, want) {
			t.Errorf("the flow before the second chance lacks %q", want)
		}
	}
	if strings.Count(page, `class="fm"`) != 5+4+2+1+1+2 {
		t.Fatalf("%d cards in the flow, want 15", strings.Count(page, `class="fm"`))
	}
	if obs := body(t, ts.get(t, "/bracket?obs=1")); strings.Contains(obs, `class="flow"`) {
		t.Fatal("the overlay keeps its own layout")
	}
	for i, m := range ts.bracketState(t).Opening {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {fmt.Sprint(i + 2)}})
	}
	ts.post(t, "/admin/bracket/chance", url.Values{"csrf": {csrf}}, cookie)
	for _, m := range ts.bracketState(t).Chance {
		ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"3"}})
	}
	ts.post(t, "/admin/bracket/playoff", url.Values{"csrf": {csrf}, "bo": {"1"}, "semi_bo": {"3"}, "final_bo": {"3"}, "third_bo": {"3"}}, cookie)
	page = body(t, ts.get(t, "/bracket"))
	for _, want := range []string{`<span class="ftag">Эрэмбэ 1</span>`, `<span class="ftag">#6</span>`, `<span class="ftag">#7</span>`, `<span class="ftag">Ялагч 1</span>`, `<span class="ftag">Ялагч 5</span>`, `class="frank"`, "→ #6", "→ A"} {
		if !strings.Contains(page, want) {
			t.Errorf("the flow after the draw lacks %q", want)
		}
	}
}

// The flow bracket's column heads carry what every match in the column shares, its day and format, so a card's
// label line keeps only its own facts and fits the narrow column: the time without the weekday, no BO.
func TestFlowHeadsCarryDayAndFormat(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"chance"}, "order": {"total"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	for i, m := range ts.bracketState(t).Opening {
		ts.post(t, fmt.Sprintf("/admin/matches/%d/schedule", m.ID), url.Values{"csrf": {csrf}, "at": {fmt.Sprintf("2026-11-21T%02d:00", 10+i)}}, cookie)
	}
	page := body(t, ts.get(t, "/bracket"))
	flow := page[strings.Index(page, `class="flow"`):strings.Index(page, `class="flow-fallback"`)]
	if !strings.Contains(flow, `1-р тойрог<small>11.21 · BO1</small>`) {
		t.Error("round 1 head lacks its day and format")
	}
	if !strings.Contains(flow, `title="11.21 10:00">10:00</span>`) || strings.Contains(flow, "Бямба 10:00") || strings.Contains(flow, "<span>BO1</span>") {
		t.Error("flow cards still carry the weekday or the format")
	}
	// Elsewhere the card keeps its weekday and format.
	if !strings.Contains(page[strings.Index(page, `class="flow-fallback"`):], "Бямба 10:00") {
		t.Error("the phone list lost the weekday")
	}
}
