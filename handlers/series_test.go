package handlers

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
)

func TestServerMapsWithoutWebVeto(t *testing.T) {
	page := matchPage{M: matchView{BestOf: 3, Games: []models.MatchGame{{N: 1, Map: "Mirage", Score1: 11, Score2: 13}},
		Live: &liveView{Phase: "live", MapNumber: 1, Map: "de_inferno", Score1: 2, Score2: 1}}}
	cards := page.Strips()
	if len(cards) != 2 || cards[0].Map != "de_mirage" || cards[0].State != "played" || cards[0].Score2 != 13 ||
		cards[1].Map != "de_inferno" || cards[1].State != "live" || cards[1].Score1 != 2 {
		t.Fatalf("unexpected played/live cards: %+v", cards)
	}
}

// rounds makes a map's round history from the winners in order (1 or 2): team 1 on CT in the first half, T in
// the second, and in overtime the second half's sides first, then swapped every three rounds.
func rounds(winners ...int) []roundMark {
	var out []roundMark
	for i, w := range winners {
		n := i + 1
		side1 := "ct"
		switch {
		case n > 24:
			if ((n-25)/3)%2 == 0 {
				side1 = "t"
			}
		case n > 12:
			side1 = "t"
		}
		side := side1
		if w == 2 {
			side = map[string]string{"ct": "t", "t": "ct"}[side1]
		}
		out = append(out, roundMark{N: n, Team: w, Side: side, Kind: "kill"})
	}
	return out
}

func repeat(w, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = w
	}
	return out
}

// A map's half scores, as HLTV writes them under the map: regulation halves, then each overtime.
func TestHalfLine(t *testing.T) {
	reg := append(append(repeat(1, 8), repeat(2, 4)...), repeat(1, 5)...) // 8:4, then 5:0
	if got := halfLine(&liveView{Rounds: rounds(reg...)}); got != "8:4; 5:0" {
		t.Errorf("regulation: %q", got)
	}
	ot := append(append(append(repeat(1, 6), repeat(2, 6)...), append(repeat(1, 6), repeat(2, 6)...)...), 1, 1, 2, 2, 1, 2)
	ot = append(ot, 1, 1, 1, 1) // OT1 2:1 · 1:2, OT2 3:0 … 4:0
	if got := halfLine(&liveView{Rounds: rounds(ot...)}); !strings.HasPrefix(got, "6:6; 6:6; OT1 2:1 · 1:2; OT2 ") {
		t.Errorf("overtime: %q", got)
	}
	if got := halfLine(nil); got != "" {
		t.Errorf("no history: %q", got)
	}
	if got := halfLine(&liveView{}); got != "" {
		t.Errorf("empty history: %q", got)
	}
}

// The map card carries the half scores and a link to the map's stats lower on the page.
func TestStripHalvesOnPage(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"4"}})
	reg := append(append(repeat(1, 8), repeat(2, 4)...), repeat(1, 5)...)
	raw, _ := json.Marshal(rounds(reg...))
	if err := ts.DB.Create(&models.MapLog{MatchID: m.ID, MapNumber: 0, Rounds: string(raw), Kills: "[]", Notes: "[]"}).Error; err != nil {
		t.Fatal(err)
	}
	// stats lines for the map, so the page has its stats section
	if err := ts.DB.Create(&models.MapStat{MatchID: m.ID, MapNumber: 0, Map: "de_mirage", Steam: "76561198000000001", Name: "p", Side: 1, Rounds: 17, Kills: 10}).Error; err != nil {
		t.Fatal(err)
	}
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	if !strings.Contains(page, `<b class="hs-ct">8</b>:<b class="hs-t">4</b>`) || !strings.Contains(page, `<b class="hs-t">5</b>:<b class="hs-ct">0</b>`) {
		t.Fatal("no half scores on the map card, coloured by the side each team played")
	}
	if !strings.Contains(page, `href="#map-1"`) || !strings.Contains(page, `id="map-1"`) {
		t.Fatal("no STATS link to the map's stats")
	}
}

// Beside the maps: the format, the stage and the time, and where to watch once a stream is set.
func TestSeriesInfoWatch(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	path := fmt.Sprintf("/matches/%d", m.ID)
	page := body(t, ts.get(t, path))
	if !strings.Contains(page, "Мэдээлэл") || !strings.Contains(page, "Best of 1") || !strings.Contains(page, ">Финал<") {
		t.Fatal("no information box with the format and stage")
	}
	if strings.Contains(page, `<details class="veto-list"`) || !strings.Contains(page, `<ol class="veto-list">`) {
		t.Fatal("the veto list is not always open")
	}
	if strings.Contains(page, `class="sr-watch"`) {
		t.Fatal("a watch box with no stream set")
	}
	ts.setStream(t, cookie, csrf, "https://youtu.be/dQw4w9WgXcQ")
	if page := body(t, ts.get(t, path)); !strings.Contains(page, `class="sr-watch" href="https://www.youtube.com/watch?v=dQw4w9WgXcQ"`) {
		t.Fatal("no watch link to the stream")
	}
	ts.setStream(t, cookie, csrf, "UCabcdefghijklmnopqrstuv")
	if page := body(t, ts.get(t, path)); !strings.Contains(page, `href="https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv/live"`) {
		t.Fatal("no watch link to the channel's live")
	}
}

func TestStreamWatch(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.youtube.com/live/dQw4w9WgXcQ?si=x": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"UCabcdefghijklmnopqrstuv":                      "https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv/live",
		"":                                              "",
		"https://evil.com/x":                            "",
	} {
		if got := streamWatch(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// Half scores that do not add up to the map's score (a result re-entered by hand, a round report lost) stay
// off the card rather than contradict it.
func TestStripHalvesMustMatchScore(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"9"}}) // the log below says 13:4
	reg := append(append(repeat(1, 8), repeat(2, 4)...), repeat(1, 5)...)
	raw, _ := json.Marshal(rounds(reg...))
	ts.DB.Create(&models.MapLog{MatchID: m.ID, MapNumber: 0, Rounds: string(raw), Kills: "[]", Notes: "[]"})
	ts.DB.Create(&models.MapStat{MatchID: m.ID, MapNumber: 0, Map: "de_mirage", Steam: "76561198000000001", Name: "p", Side: 1, Rounds: 22, Kills: 10})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	if strings.Contains(page, `class="hs-ct">8<`) {
		t.Fatal("half scores that contradict the 13:9 on the card")
	}
	if !strings.Contains(page, `href="#map-1"`) {
		t.Fatal("the STATS link went with the half scores")
	}
}

// Each half's score is coloured by the side each team played in it, as HLTV does: CT blue, T yellow.
func TestHalfSides(t *testing.T) {
	reg := append(append(repeat(1, 8), repeat(2, 4)...), repeat(1, 5)...)
	parts := halfParts(&liveView{Rounds: rounds(reg...)})
	if len(parts) != 2 || parts[0].Scores[0] != (sideScore{A: 8, B: 4, SideA: "ct"}) || parts[1].Scores[0] != (sideScore{A: 5, B: 0, SideA: "t"}) {
		t.Fatalf("regulation %+v", parts)
	}
	ot := append(append(append(repeat(1, 6), repeat(2, 6)...), append(repeat(1, 6), repeat(2, 6)...)...), 1, 1, 2, 2, 1, 2)
	parts = halfParts(&liveView{Rounds: rounds(ot...)})
	if len(parts) != 3 || parts[2].Label != "OT1" || parts[2].Scores[0].SideA != "t" || parts[2].Scores[1].SideA != "ct" {
		t.Fatalf("overtime %+v", parts)
	}
}

// The map card's row, as HLTV's: each team's logo and name, its score green for the winner and red for the
// loser, and the pick on the team that picked the map.
func TestMapCardRow(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.result(t, cookie, csrf, m.ID, url.Values{"a1": {"13"}, "b1": {"4"}})
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID)))
	card := page[strings.Index(page, `class="strip-card"`):]
	card = card[:strings.Index(card, "</li>")]
	if !strings.Contains(card, `class="sc-row"`) || !strings.Contains(card, m.Team1.Label) || !strings.Contains(card, m.Team2.Label) {
		t.Fatal("no team row under the map")
	}
	if !strings.Contains(card, `class="sc-score win">13<`) || !strings.Contains(card, `class="sc-score lose">4<`) {
		t.Fatal("scores not marked by winner and loser")
	}
}

// The Watch row carries YouTube's mark.
func TestWatchIcon(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	ts.setStream(t, cookie, csrf, "https://youtu.be/dQw4w9WgXcQ")
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID))); !strings.Contains(page, `class="yt-mark"`) {
		t.Fatal("no YouTube mark in the Watch box")
	}
}
