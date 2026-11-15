package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
)

func TestSeedOrder(t *testing.T) {
	if got := fmt.Sprint(seedOrder(8)); got != "[1 8 4 5 2 7 3 6]" {
		t.Fatalf("order %s", got)
	}
	if got := fmt.Sprint(seedOrder(2)); got != "[1 2]" {
		t.Fatalf("order %s", got)
	}
}

// Every round pairs all its teams; an odd round sends one team on without playing, in the first slot of
// its match, and no team can pass twice: a pass never sits below another pass.
func TestPairAllSlots(t *testing.T) {
	for n := 2; n <= 64; n++ {
		size := 1
		for size < n {
			size *= 2
		}
		slots := pairAllSlots(n, size)
		if len(slots) != size {
			t.Fatalf("%d teams: %d slots", n, len(slots))
		}
		// in[i]: slot i holds a team; passed[i]: the team there may have passed a round already.
		in, passed, teams := slices.Clone(slots), make([]bool, size), 0
		for _, on := range slots {
			if on {
				teams++
			}
		}
		if teams != n {
			t.Fatalf("%d teams: %d first-round slots", n, teams)
		}
		for round := 1; len(in) > 1; round++ {
			matches, passes := 0, 0
			out, outPassed := make([]bool, len(in)/2), make([]bool, len(in)/2)
			for p := range out {
				a, b := in[2*p], in[2*p+1]
				switch {
				case a && b:
					matches++
					out[p], outPassed[p] = true, passed[2*p] || passed[2*p+1]
				case a:
					passes++
					if passed[2*p] {
						t.Fatalf("%d teams, round %d: a team could pass twice", n, round)
					}
					out[p], outPassed[p] = true, true
				case b:
					t.Fatalf("%d teams, round %d: a pass with its team in the second slot", n, round)
				}
			}
			if matches != teams/2 || passes != teams%2 {
				t.Fatalf("%d teams, round %d of %d teams: %d matches, %d passes", n, round, teams, matches, passes)
			}
			in, passed, teams = out, outPassed, matches+passes
		}
	}
}

// With 10 teams all 10 play the first round (5 matches); the 5 winners play 2 matches while one goes on,
// then 3 teams play 1 while one goes on, then the final.
func TestEveryTeamPlaysRoundOne(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 10)
	if res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "order": {"shuffle"}, "format": {"single"}, "bo": {"1"}, "semi_bo": {"1"}, "final_bo": {"1"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", res.StatusCode, body(t, res))
	}
	count := func(r roundView) (ready, passes, empty int) {
		for _, m := range r.Matches {
			switch {
			case m.Empty:
				empty++
			case m.Status == models.MatchReady:
				ready++
			case m.Status == models.MatchBye:
				passes++
			}
		}
		return
	}
	playRound := func(r int) {
		t.Helper()
		for _, m := range ts.bracketState(t).Playoff[r].Matches {
			if m.Status == models.MatchReady {
				if res := ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"6"}}); res.StatusCode != http.StatusSeeOther {
					t.Fatalf("round %d result: %d %s", r+1, res.StatusCode, body(t, res))
				}
			}
		}
	}
	b := ts.bracketState(t)
	if len(b.Playoff) != 4 {
		t.Fatalf("%d rounds", len(b.Playoff))
	}
	// Five teams in round 2 are no quarter-final.
	if names := fmt.Sprint(b.Playoff[0].Name, ", ", b.Playoff[1].Name, ", ", b.Playoff[2].Name, ", ", b.Playoff[3].Name); names != "1-р тойрог, 2-р тойрог, Хагас шигшээ, Финал" {
		t.Fatalf("round names %s", names)
	}
	if ready, passes, empty := count(b.Playoff[0]); ready != 5 || passes != 0 || empty != 3 {
		t.Fatalf("round 1: %d matches, %d passes, %d empty", ready, passes, empty)
	}
	page := body(t, ts.get(t, "/bracket"))
	if strings.Count(page, `class="t-slot empty"`) != 4 || strings.Count(page, ">Bye<") != 2 {
		t.Fatalf("the public tree must hide the 4 empty places and show the 2 passes: %d, %d", strings.Count(page, `class="t-slot empty"`), strings.Count(page, ">Bye<"))
	}
	if admin := body(t, ts.get(t, "/admin/bracket", cookie)); strings.Count(admin, `class="match-admin"`) != 5+3+2+1 {
		t.Fatalf("the organizer gets %d match cards, want the 11 that can be played or passed", strings.Count(admin, `class="match-admin"`))
	}

	playRound(0)
	b = ts.bracketState(t)
	if ready, passes, _ := count(b.Playoff[1]); ready != 2 || passes != 1 {
		t.Fatalf("round 2: %d matches, %d passes", ready, passes)
	}
	// The team passing round 2 already waits in round 3.
	var pass matchView
	for _, m := range b.Playoff[1].Matches {
		if m.Status == models.MatchBye && !m.Empty {
			pass = m
		}
	}
	waiting := false
	for _, m := range b.Playoff[2].Matches {
		waiting = waiting || (m.Team1 != nil && m.Team1 == pass.Team1) || (m.Team2 != nil && m.Team2 == pass.Team1)
	}
	if pass.Team1 == nil || !waiting {
		t.Fatal("the team passing round 2 must wait in round 3")
	}
	// Its round-1 result can still change: the new winner goes on in its place.
	var feeder matchView
	for _, m := range b.Playoff[0].Matches {
		if m.NextMatchID != nil && *m.NextMatchID == pass.ID && !m.Empty {
			feeder = m
		}
	}
	if res := ts.result(t, cookie, csrf, feeder.ID, url.Values{"a1": {"4"}, "b1": {"13"}, "note": {"оноо солигдсон"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("change a result before a pass: %d %s", res.StatusCode, body(t, res))
	}
	b = ts.bracketState(t)
	for _, r := range b.Playoff[1:3] {
		for _, m := range r.Matches {
			if m.Team1 != nil && m.Team1.ID == *feeder.Team1ID || m.Team2 != nil && m.Team2.ID == *feeder.Team1ID {
				t.Fatalf("the old winner still stands in %s", m.Code)
			}
		}
	}

	playRound(1)
	b = ts.bracketState(t)
	if ready, passes, _ := count(b.Playoff[2]); ready != 1 || passes != 1 {
		t.Fatalf("round 3: %d matches, %d passes", ready, passes)
	}
	// Once the team that passed has played, the result behind it is locked.
	playRound(2)
	if res := ts.result(t, cookie, csrf, feeder.ID, url.Values{"a1": {"13"}, "b1": {"0"}, "note": {"x"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("edit after the passing team played on: %d", res.StatusCode)
	}
	final := ts.bracketState(t).Playoff[3].Matches[0]
	if final.Status != models.MatchReady {
		t.Fatalf("final %s", final.Status)
	}
	playRound(3)
	if b = ts.bracketState(t); b.Champion == nil || len(b.Placements) != 10 {
		t.Fatalf("champion %v, %d placed", b.Champion, len(b.Placements))
	}
}

func TestRoundRobin(t *testing.T) {
	for _, n := range []int{3, 4, 5} {
		seen := map[[2]int]bool{}
		for _, round := range roundRobin(n) {
			busy := map[int]bool{}
			for _, p := range round {
				if busy[p[0]] || busy[p[1]] {
					t.Fatalf("n=%d: a team plays twice in one round", n)
				}
				busy[p[0]], busy[p[1]] = true, true
				key := [2]int{min(p[0], p[1]), max(p[0], p[1])}
				if seen[key] {
					t.Fatalf("n=%d: pair %v twice", n, key)
				}
				seen[key] = true
			}
		}
		if len(seen) != n*(n-1)/2 {
			t.Fatalf("n=%d: %d pairs", n, len(seen))
		}
	}
}

func TestGroupStandingsHeadToHead(t *testing.T) {
	a, b, c, d := &bracketTeam{ID: 1, Seed: 1}, &bracketTeam{ID: 2, Seed: 2}, &bracketTeam{ID: 3, Seed: 3}, &bracketTeam{ID: 4, Seed: 4}
	played := func(x, y *bracketTeam, sx, sy int) matchView {
		winner := x.ID
		if sy > sx {
			winner = y.ID
		}
		return matchView{
			Match: models.Match{Team1ID: &x.ID, Team2ID: &y.ID, Status: models.MatchDone, WinnerTeamID: &winner},
			Team1: x, Team2: y, Games: []models.MatchGame{{N: 1, Score1: sx, Score2: sy}},
		}
	}
	// A and B both win twice; A has the better round difference but B beat A. C and D win once; C beat D.
	got := groupStandings([]matchView{
		played(a, c, 13, 0), played(a, d, 13, 0), played(b, a, 13, 12),
		played(b, c, 13, 11), played(d, b, 13, 0), played(c, d, 13, 5),
	})
	var order []uint
	for _, s := range got {
		order = append(order, s.Team.ID)
	}
	if fmt.Sprint(order) != "[2 1 3 4]" || got[0].Place != 1 || got[1].Wins != 2 {
		t.Fatalf("standings %v %+v", order, got)
	}
}

// draftTeams runs a full draft for n teams of five through the admin pages.
func (ts *testServer) draftTeams(t *testing.T, cookie *http.Cookie, csrf string, n int) {
	t.Helper()
	p := ts.readyPlayers(t, n*5)
	var captains []uint
	for i := range n {
		captains = append(captains, p[i].ID)
	}
	ts.setCaptains(t, cookie, csrf, captains...)
	for {
		state := ts.draftState(t)
		if state.Done() {
			return
		}
		if res := ts.pick(t, cookie, csrf, state.PickNo, state.Pool[0].PlayerID); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("pick %d: %d", state.PickNo, res.StatusCode)
		}
	}
}

func (ts *testServer) bracketState(t *testing.T) bracketState {
	t.Helper()
	b, err := loadBracket(ts.DB)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (ts *testServer) result(t *testing.T, cookie *http.Cookie, csrf string, id uint, form url.Values) *http.Response {
	t.Helper()
	form.Set("csrf", csrf)
	return ts.post(t, fmt.Sprintf("/admin/matches/%d/result", id), form, cookie)
}

func TestBracketNeedsFinishedDraft(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)
	form := url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "final_bo": {"3"}}
	if res := ts.post(t, "/admin/bracket/create", form, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("bracket before draft end: %d", res.StatusCode)
	}
	form.Set("bo", "2")
	if res := ts.post(t, "/admin/bracket/create", form, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad best-of: %d", res.StatusCode)
	}
}

func TestSingleEliminationWithBye(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 7)

	res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", res.StatusCode, body(t, res))
	}
	b := ts.bracketState(t)
	if len(b.Playoff) != 3 || len(b.Playoff[0].Matches) != 4 || b.Playoff[2].Name != "Финал" || b.Playoff[2].Matches[0].BestOf != 3 {
		t.Fatalf("shape %+v", b.Playoff)
	}
	// Seed 1 (strongest total) has the bye and already waits in the semi-final.
	top := b.Seeded[0]
	first := b.Playoff[0].Matches[0]
	if first.Status != models.MatchBye || first.Team1 != top || b.Playoff[1].Matches[0].Team1 != top {
		t.Fatalf("bye %+v", first)
	}
	if b.Seeded[0].Total < b.Seeded[6].Total {
		t.Fatal("seeds not by level total")
	}

	// Bad scores are refused.
	m := b.Playoff[0].Matches[1] // seed 4 v seed 5
	for name, form := range map[string]url.Values{
		"tie":       {"a1": {"13"}, "b1": {"13"}},
		"no result": {},
		"letters":   {"a1": {"x"}, "b1": {"3"}},
	} {
		if res := ts.result(t, cookie, csrf, m.ID, form); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if res := ts.result(t, cookie, csrf, b.Playoff[1].Matches[1].ID, url.Values{"a1": {"13"}, "b1": {"3"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("result for a match without teams: %d", res.StatusCode)
	}

	// Round 1: side 1 wins each; the winner moves into the semi-final.
	for _, m := range b.Playoff[0].Matches[1:] {
		if res := ts.result(t, cookie, csrf, m.ID, url.Values{"map1": {"Mirage"}, "a1": {"13"}, "b1": {"7"}}); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("result: %d %s", res.StatusCode, body(t, res))
		}
	}
	b = ts.bracketState(t)
	semi := b.Playoff[1].Matches[0]
	if semi.Status != models.MatchReady || semi.Team2 == nil || semi.Team2.ID != *b.Playoff[0].Matches[1].Team1ID {
		t.Fatalf("semi %+v", semi.Match)
	}

	// Changing a saved result needs a note, and moves the new winner on instead.
	changed := url.Values{"a1": {"10"}, "b1": {"13"}}
	if res := ts.result(t, cookie, csrf, b.Playoff[0].Matches[1].ID, changed); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("change without note: %d", res.StatusCode)
	}
	changed.Set("note", "оноог буруу оруулсан")
	if res := ts.result(t, cookie, csrf, b.Playoff[0].Matches[1].ID, changed); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("change: %d", res.StatusCode)
	}
	b = ts.bracketState(t)
	if b.Playoff[1].Matches[0].Team2.ID != *b.Playoff[0].Matches[1].Team2ID || b.Playoff[0].Matches[1].Note != "оноог буруу оруулсан" {
		t.Fatal("changed winner did not move on")
	}

	// Semi-finals: one by forfeit.
	if res := ts.result(t, cookie, csrf, b.Playoff[1].Matches[0].ID, url.Values{"a1": {"16"}, "b1": {"14"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("semi 1: %d", res.StatusCode)
	}
	if res := ts.result(t, cookie, csrf, b.Playoff[1].Matches[1].ID, url.Values{"forfeit": {"2"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("semi 2: %d", res.StatusCode)
	}
	// Round 1 is locked now that its winner played the semi.
	if res := ts.result(t, cookie, csrf, b.Playoff[0].Matches[1].ID, url.Values{"a1": {"13"}, "b1": {"0"}, "note": {"x"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("edit after next played: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/bracket/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("reset after results: %d", res.StatusCode)
	}

	b = ts.bracketState(t)
	final := b.Playoff[2].Matches[0]
	if b.Playoff[1].Matches[1].Score(2) != "W" || b.Playoff[1].Matches[1].Score(1) != "FF" {
		t.Fatal("forfeit score")
	}
	// BO3 final: a third map after 2–0 is refused; 2–1 decides it.
	if res := ts.result(t, cookie, csrf, final.ID, url.Values{"a1": {"13"}, "b1": {"5"}, "a2": {"13"}, "b2": {"5"}, "a3": {"5"}, "b3": {"13"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("map after decided: %d", res.StatusCode)
	}
	if res := ts.result(t, cookie, csrf, final.ID, url.Values{"a1": {"13"}, "b1": {"5"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("undecided BO3: %d", res.StatusCode)
	}
	if res := ts.result(t, cookie, csrf, final.ID, url.Values{"map1": {"Nuke"}, "a1": {"5"}, "b1": {"13"}, "a2": {"13"}, "b2": {"9"}, "a3": {"13"}, "b3": {"11"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("final: %d", res.StatusCode)
	}

	b = ts.bracketState(t)
	if b.Champion == nil || b.Champion.ID != *final.Team1ID {
		t.Fatalf("champion %+v", b.Champion)
	}
	var places []string
	for _, p := range b.Placements {
		places = append(places, p.Place)
	}
	if strings.Join(places, ",") != "1,2,3–4,3–4,5–7,5–7,5–7" {
		t.Fatalf("placements %v", places)
	}

	page := body(t, ts.get(t, "/bracket"))
	if !strings.Contains(page, "-ийн аварга") || !strings.Contains(page, b.Champion.Label) || !strings.Contains(page, "Nuke 5:13") {
		t.Fatal("public bracket lacks the result")
	}

	// Clearing the final needs a note and leaves it ready again.
	if res := ts.post(t, fmt.Sprintf("/admin/matches/%d/clear", final.ID), url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("clear without note: %d", res.StatusCode)
	}
	if res := ts.post(t, fmt.Sprintf("/admin/matches/%d/clear", final.ID), url.Values{"csrf": {csrf}, "note": {"дахин тоглоно"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("clear: %d", res.StatusCode)
	}
	if b = ts.bracketState(t); b.Champion != nil || b.Playoff[2].Matches[0].Status != models.MatchReady {
		t.Fatal("final not cleared")
	}
}

func TestGroupsThenPlayoff(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 7)

	if res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"groups"}, "groups": {"2"}, "bo": {"1"}, "final_bo": {"3"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d %s", res.StatusCode, body(t, res))
	}
	b := ts.bracketState(t)
	// Seeds snake across the groups: 1, 4, 5 in A; 2, 3, 6, 7 in B.
	if len(b.Groups) != 2 || len(b.Groups[0].Matches) != 3 || len(b.Groups[1].Matches) != 6 || len(b.Groups[1].Standings) != 4 {
		t.Fatalf("groups %d %d", len(b.Groups[0].Matches), len(b.Groups[1].Matches))
	}
	if b.Groups[0].Standings[0].Team.Seed != 1 || b.Groups[1].Standings[0].Team.Seed != 2 {
		t.Fatalf("seeding %v", b.Groups[0].Standings)
	}

	playoff := url.Values{"csrf": {csrf}, "advance": {"2"}, "bo": {"1"}, "final_bo": {"3"}}
	if res := ts.post(t, "/admin/bracket/playoff", playoff, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("playoff before groups end: %d", res.StatusCode)
	}

	// The better seed wins every group match.
	for _, g := range b.Groups {
		for _, m := range g.Matches {
			form := url.Values{"a1": {"13"}, "b1": {"8"}}
			if m.Team2.Seed < m.Team1.Seed {
				form = url.Values{"a1": {"8"}, "b1": {"13"}}
			}
			if res := ts.result(t, cookie, csrf, m.ID, form); res.StatusCode != http.StatusSeeOther {
				t.Fatalf("group result: %d", res.StatusCode)
			}
		}
	}
	if res := ts.post(t, "/admin/bracket/playoff", playoff, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("playoff: %d %s", res.StatusCode, body(t, res))
	}
	b = ts.bracketState(t)
	a, bb := b.Groups[0].Standings, b.Groups[1].Standings
	semis := b.Playoff[0].Matches
	if len(b.Playoff) != 2 || semis[0].Team1 != a[0].Team || semis[0].Team2 != bb[1].Team || semis[1].Team1 != bb[0].Team || semis[1].Team2 != a[1].Team {
		t.Fatalf("semis %v v %v, %v v %v", semis[0].Team1.Seed, semis[0].Team2.Seed, semis[1].Team1.Seed, semis[1].Team2.Seed)
	}
	// Group results are locked once the playoff exists.
	if res := ts.result(t, cookie, csrf, b.Groups[0].Matches[0].ID, url.Values{"a1": {"0"}, "b1": {"13"}, "note": {"x"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("group edit after playoff: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, "A <em>групп</em>") || !strings.Contains(page, "Хагас шигшээ") {
		t.Fatal("public page lacks groups or playoff")
	}
	// The refusal says what stands in the way.
	edit := url.Values{"a1": {"0"}, "b1": {"13"}, "note": {"оноо буруу орсон"}}
	if msg := body(t, ts.result(t, cookie, csrf, b.Groups[0].Matches[0].ID, edit)); !strings.Contains(msg, "playoff-ыг устгана") {
		t.Fatalf("group edit refusal: %q", msg)
	}
	// The stream overlay is one screen high, so it shows the stage being played: the playoff, without the groups.
	if obs := body(t, ts.get(t, "/bracket?obs=1")); strings.Contains(obs, "<em>групп</em>") || !strings.Contains(obs, "Хагас шигшээ") {
		t.Fatal("overlay must show the playoff alone")
	}

	// While nothing in the playoff is played it can be taken back, which opens the group results again.
	admin := body(t, ts.get(t, "/admin/bracket", cookie))
	if !strings.Contains(admin, `action="/admin/bracket/playoff/reset"`) {
		t.Fatal("no way to take the playoff back")
	}
	if res := ts.post(t, "/admin/bracket/playoff/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("playoff reset: %d %s", res.StatusCode, body(t, res))
	}
	if after := ts.bracketState(t); len(after.Playoff) != 0 || len(after.Groups) != 2 || !after.GroupsDone() || after.Matches != 9 {
		t.Fatalf("after playoff reset: %d rounds, %d matches", len(after.Playoff), after.Matches)
	}
	if res := ts.post(t, "/admin/bracket/playoff/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("second playoff reset: %d", res.StatusCode)
	}
	if res := ts.result(t, cookie, csrf, b.Groups[0].Matches[0].ID, edit); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("group edit after playoff reset: %d %s", res.StatusCode, body(t, res))
	}
	// With the groups still being played the overlay lays them side by side.
	if obs := body(t, ts.get(t, "/bracket?obs=1")); !strings.Contains(obs, `class="groups" style="--groups: 2"`) || !strings.Contains(obs, "A <em>групп</em>") {
		t.Fatal("overlay must show the groups side by side")
	}

	// Once a playoff match is played the playoff stays.
	if res := ts.post(t, "/admin/bracket/playoff", playoff, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("playoff again: %d", res.StatusCode)
	}
	semi := ts.bracketState(t).Playoff[0].Matches[0]
	ts.result(t, cookie, csrf, semi.ID, url.Values{"a1": {"13"}, "b1": {"5"}})
	if res := ts.post(t, "/admin/bracket/playoff/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("playoff reset after a result: %d", res.StatusCode)
	}
	if admin := body(t, ts.get(t, "/admin/bracket", cookie)); strings.Contains(admin, `action="/admin/bracket/playoff/reset"`) {
		t.Fatal("the reset button stays after a playoff result")
	}
}

// After the final the stream overlay keeps the bracket in view: the champion takes one line, not a screen.
func TestOverlayAfterFinal(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 2)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "final_bo": {"1"}}, cookie)
	final := ts.bracketState(t).Playoff[0].Matches[0]
	ts.result(t, cookie, csrf, final.ID, url.Values{"a1": {"13"}, "b1": {"9"}})

	obs := body(t, ts.get(t, "/bracket?obs=1"))
	if !strings.Contains(obs, `class="clock champ-plate"`) || strings.Contains(obs, `class="places"`) || strings.Contains(obs, `class="champ"`) || !strings.Contains(obs, `class="tree"`) {
		t.Fatal("overlay after the final must show a champion line and the bracket, without the placings")
	}
	page := body(t, ts.get(t, "/bracket"))
	if !strings.Contains(page, `class="places"`) || !strings.Contains(page, `class="champ"`) || strings.Contains(page, "champ-plate") {
		t.Fatal("the public page keeps the champion card and the placings")
	}
}

func TestBracketAdminOnlyAndSchedule(t *testing.T) {
	ts := newTestServer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "100"})
	pc, pcsrf := ts.login(t, player)
	if res := ts.get(t, "/admin/bracket", pc); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player saw admin bracket: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/matches/1/result", url.Values{"csrf": {pcsrf}}, pc); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player posted a result: %d", res.StatusCode)
	}
	// Before the bracket exists the page promises nothing about how teams will be paired: the organizer
	// chooses between a shuffle draw and seeding by level total only when making it.
	empty := body(t, ts.get(t, "/bracket"))
	if !strings.Contains(empty, "draft дууссаны дараа") || !strings.Contains(empty, "тоглолтын оноолт энд гарна") || strings.Contains(empty, "нийлбэрээр") {
		t.Fatal("empty public bracket")
	}

	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 2)
	if res := ts.get(t, "/admin/bracket", cookie); res.StatusCode != http.StatusOK || !strings.Contains(body(t, res), "Bracket үүсгэх") {
		t.Fatal("admin bracket setup")
	}
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "final_bo": {"1"}}, cookie)
	final := ts.bracketState(t).Playoff[0].Matches[0]
	if res := ts.post(t, fmt.Sprintf("/admin/matches/%d/schedule", final.ID), url.Values{"csrf": {csrf}, "at": {"2026-11-20T20:00"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("schedule: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, "11.20 20:00") || !strings.Contains(page, "<span>11.20 · 20:00</span><span>BO1</span>") {
		t.Fatal("public bracket lacks the start time or the match length")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, `value="2026-11-20T20:00"`) {
		t.Fatal("admin form lacks the start time")
	}
	// With no result yet the bracket can be made again.
	if res := ts.post(t, "/admin/bracket/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusSeeOther || ts.bracketState(t).Matches != 0 {
		t.Fatalf("reset: %d", res.StatusCode)
	}
}

func TestBracketNextMatchAndPolling(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 4)
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)

	b := ts.bracketState(t)
	semis := b.Playoff[0].Matches
	if b.Next == nil || b.Next.ID != semis[0].ID || b.NextStage != "Хагас шигшээ" {
		t.Fatalf("next %+v", b.Next)
	}
	// A start time puts a match first.
	ts.post(t, fmt.Sprintf("/admin/matches/%d/schedule", semis[1].ID), url.Values{"csrf": {csrf}, "at": {"2026-11-20T19:00"}}, cookie)
	if b = ts.bracketState(t); b.Next.ID != semis[1].ID {
		t.Fatalf("scheduled match not next: %d", b.Next.ID)
	}
	page := body(t, ts.get(t, "/bracket"))
	if !strings.Contains(page, "Дараагийн тоглолт") || !strings.Contains(page, `class="m ready next"`) {
		t.Fatal("next match not shown")
	}

	if res := ts.get(t, "/bracket/board?v="+b.Version); res.StatusCode != http.StatusNoContent {
		t.Fatalf("unchanged bracket: %d", res.StatusCode)
	}
	ts.result(t, cookie, csrf, semis[1].ID, url.Values{"a1": {"13"}, "b1": {"4"}})
	if res := ts.get(t, "/bracket/board?v="+b.Version); res.StatusCode != http.StatusOK {
		t.Fatalf("changed bracket: %d", res.StatusCode)
	}
	if fmt.Sprint(len(pairs(semis)), len(pairs(b.Playoff[1].Matches))) != "1 1" {
		t.Fatal("pairs")
	}
}

func TestShuffleDraw(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 4)
	byTotal := ts.bracketState(t).Seeded
	// The draft is over and the draw can come any moment, so the page asks every second.
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, `hx-trigger="every 1s"`) {
		t.Fatal("the page must poll fast while the draw is awaited")
	}

	// With the test's random source always 0, the shuffle moves the strongest team to the end.
	res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "order": {"shuffle"}, "format": {"single"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	b := ts.bracketState(t)
	var got, want []uint
	for i, team := range b.Seeded {
		got = append(got, team.ID)
		want = append(want, byTotal[(i+1)%len(byTotal)].ID)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("seeds %v, want %v", got, want)
	}
	if b.Tournament.BracketDrawnAt == nil {
		t.Fatal("draw time not saved")
	}

	// For a minute the pages play the draw; the names are marked to roll.
	page := body(t, ts.get(t, "/bracket"))
	if !strings.Contains(page, "data-roll-id=") || !strings.Contains(page, "data-roll>") || !strings.Contains(page, "lunanne-roll-") {
		t.Fatal("public bracket does not play the draw")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, "data-roll-id=") {
		t.Fatal("admin bracket does not play the draw")
	}
	// Every page is told how long ago the draw was, so the names stop at the same moment on every screen.
	ts.Now = func() time.Time { return b.Tournament.BracketDrawnAt.Add(2 * time.Second) }
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, `data-roll-ms="2000"`) {
		t.Fatal("the page does not say how far into the draw it is")
	}
	if page := body(t, ts.get(t, "/admin/bracket", cookie)); !strings.Contains(page, `data-roll-ms="2000"`) {
		t.Fatal("the admin page does not say how far into the draw it is")
	}
	// Once the names have stopped, a page that arrives shows the bracket as it is.
	ts.Now = func() time.Time { return b.Tournament.BracketDrawnAt.Add(20 * time.Second) }
	if page := body(t, ts.get(t, "/bracket")); strings.Contains(page, "data-roll-id=") {
		t.Fatal("draw still playing after it ended")
	}

	// Reset clears the draw; seeding by level total records none.
	ts.post(t, "/admin/bracket/reset", url.Values{"csrf": {csrf}}, cookie)
	if ts.bracketState(t).Tournament.BracketDrawnAt != nil {
		t.Fatal("reset kept the draw")
	}
	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "order": {"total"}, "format": {"single"}, "bo": {"1"}, "final_bo": {"3"}}, cookie)
	b = ts.bracketState(t)
	if b.Tournament.BracketDrawnAt != nil || b.Seeded[0].ID != byTotal[0].ID {
		t.Fatal("seeding by total")
	}
}

func TestMonogramAndCodes(t *testing.T) {
	for label, want := range map[string]string{"Steppe Wolves": "SW", "Temuujin-ийн баг": "TE", "nomad_awp-ийн баг": "NA", "Хан": "ХА", "!!": "?"} {
		if got := monogram(label); got != want {
			t.Errorf("%q: %q, want %q", label, got, want)
		}
	}
	if matchCode(0) != "A" || matchCode(25) != "Z" || matchCode(26) != "AA" {
		t.Fatal("codes")
	}
}

func TestSemiFinalsBestOf(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	ts.draftTeams(t, cookie, csrf, 7)
	res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "order": {"total"}, "format": {"single"}, "bo": {"1"}, "semi_bo": {"3"}, "final_bo": {"3"}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	b := ts.bracketState(t)
	// 7 teams: quarter-finals BO1, semi-finals and final BO3.
	if b.Playoff[0].BestOf != 1 || b.Playoff[1].BestOf != 3 || b.Playoff[2].BestOf != 3 || b.Playoff[1].Name != "Хагас шигшээ" {
		t.Fatalf("best-of by round: %d %d %d", b.Playoff[0].BestOf, b.Playoff[1].BestOf, b.Playoff[2].BestOf)
	}
	if res := ts.post(t, "/admin/bracket/reset", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("reset: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/bracket/create", url.Values{"csrf": {csrf}, "format": {"single"}, "bo": {"1"}, "semi_bo": {"2"}, "final_bo": {"3"}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad semi best-of: %d", res.StatusCode)
	}
}
