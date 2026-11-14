package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func TestSnakeIndex(t *testing.T) {
	var got []int
	for pick := range 9 {
		got = append(got, snakeIndex(pick, 3))
	}
	if fmt.Sprint(got) != "[0 1 2 2 1 0 0 1 2]" {
		t.Fatalf("order %v", got)
	}
}

// readyPlayers adds n draft-ready players named p1..pn with levels counting down from 10.
func (ts *testServer) readyPlayers(t *testing.T, n int) []*models.Player {
	t.Helper()
	var out []*models.Player
	for i := 1; i <= n; i++ {
		out = append(out, ts.addPlayer(t, models.Player{
			DiscordID: strconv.Itoa(1000 + i), DiscordUsername: fmt.Sprintf("p%d", i),
			Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(11 - min(i, 10)),
		}))
	}
	return out
}

func (ts *testServer) draftState(t *testing.T) draftState {
	t.Helper()
	state, err := loadDraft(ts.DB)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func (ts *testServer) setCaptains(t *testing.T, cookie *http.Cookie, csrf string, ids ...uint) *http.Response {
	t.Helper()
	form := url.Values{"csrf": {csrf}}
	for _, id := range ids {
		form.Add("captain", strconv.Itoa(int(id)))
	}
	return ts.post(t, "/admin/draft/captains", form, cookie)
}

func (ts *testServer) pick(t *testing.T, cookie *http.Cookie, csrf string, pickNo int, player uint) *http.Response {
	t.Helper()
	return ts.post(t, "/admin/draft/pick", url.Values{"csrf": {csrf}, "pick": {strconv.Itoa(pickNo)}, "player_id": {strconv.Itoa(int(player))}}, cookie)
}

func TestDraftCaptains(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	unready := ts.addPlayer(t, models.Player{DiscordID: "50", Status: rules.StatusCompleted, Level: level(5)})

	for name, ids := range map[string][]uint{
		"one captain": {p[0].ID},
		"duplicate":   {p[0].ID, p[0].ID},
		"not ready":   {p[0].ID, unready.ID},
	} {
		if res := ts.setCaptains(t, cookie, csrf, ids...); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d", name, res.StatusCode)
		}
	}

	if res := ts.setCaptains(t, cookie, csrf, p[1].ID, p[0].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d: %s", res.StatusCode, body(t, res))
	}
	// Setting them again before the first pick replaces the teams.
	if res := ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("replace status %d", res.StatusCode)
	}
	state := ts.draftState(t)
	if len(state.Teams) != 2 || state.Teams[0].CaptainPlayerID != p[0].ID || state.Teams[1].CaptainPlayerID != p[1].ID {
		t.Fatalf("teams %+v", state.Teams)
	}
	if len(state.Teams[0].Members) != 1 || state.Teams[0].Members[0].Round != 0 || len(state.Pool) != 8 || state.PickNo != 1 || state.Turn != 0 {
		t.Fatalf("state %+v", state)
	}

	// Once a pick is made the captains are fixed.
	ts.pick(t, cookie, csrf, 1, p[2].ID)
	if res := ts.setCaptains(t, cookie, csrf, p[3].ID, p[4].ID); res.StatusCode != http.StatusConflict {
		t.Fatalf("after pick status %d", res.StatusCode)
	}
}

func TestDraftPicksSnakeAndUndo(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 11)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)

	// Picks 1–4 go A, B, B, A.
	for i, want := range []int{0, 1, 1, 0} {
		if res := ts.pick(t, cookie, csrf, i+1, p[2+i].ID); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("pick %d: status %d: %s", i+1, res.StatusCode, body(t, res))
		}
		var member models.TeamMember
		ts.DB.Where("player_id = ?", p[2+i].ID).First(&member)
		if member.TeamID != ts.draftState(t).Teams[want].ID || member.PickedRound != i/2+1 {
			t.Fatalf("pick %d went to %+v", i+1, member)
		}
	}

	for name, tc := range map[string]struct {
		pick   int
		player uint
	}{
		"stale pick number": {4, p[6].ID},
		"already picked":    {5, p[2].ID},
		"captain":           {5, p[0].ID},
		"not in the pool":   {5, 9999},
	} {
		if res := ts.pick(t, cookie, csrf, tc.pick, tc.player); res.StatusCode != http.StatusConflict {
			t.Errorf("%s: status %d", name, res.StatusCode)
		}
	}

	// Undo needs the last pick's number, so a second click does nothing.
	undo := url.Values{"csrf": {csrf}, "pick": {"4"}}
	if res := ts.post(t, "/admin/draft/undo", undo, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("undo status %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/draft/undo", undo, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("second undo status %d", res.StatusCode)
	}
	state := ts.draftState(t)
	if state.Picks != 3 || state.PickNo != 4 || state.Turn != 0 || len(state.Teams[0].Members) != 2 {
		t.Fatalf("after undo %+v", state)
	}
	var undone models.DraftPick
	ts.DB.Where("pick_no = 4").First(&undone)
	if undone.UndoneAt == nil || undone.PlayerID != p[5].ID {
		t.Fatalf("undone pick %+v", undone)
	}

	// The undone player is back in the pool and the number is reused.
	if res := ts.pick(t, cookie, csrf, 4, p[5].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("repick status %d", res.StatusCode)
	}

	// Two teams of five take 8 picks; the ninth is refused though one player is left.
	for i := 5; i <= 8; i++ {
		if res := ts.pick(t, cookie, csrf, i, p[i+1].ID); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("pick %d status %d", i, res.StatusCode)
		}
	}
	state = ts.draftState(t)
	if !state.Done() || len(state.Pool) != 1 || len(state.Teams[0].Members) != 5 || len(state.Teams[1].Members) != 5 {
		t.Fatalf("done %+v", state)
	}
	if res := ts.pick(t, cookie, csrf, 9, p[10].ID); res.StatusCode != http.StatusConflict {
		t.Fatalf("extra pick status %d", res.StatusCode)
	}
}

func TestDraftPostsToDiscord(t *testing.T) {
	ts := newTestServer(t)
	ts.postDraft("nothing") // no channel set: no post
	ts.DraftChannel = "777"
	ts.postDraft("hello")
	if fmt.Sprint(ts.discord.posts) != "[777:hello]" {
		t.Fatalf("posts %q", ts.discord.posts)
	}

	got := pickMessage(3, "Team *A*", draftMember{Name: "glsn._", Level: level(8)})
	if got != `🎯 **3-р сонголт** · Team \*A\* → **glsn.\_** (түвшин 8)` {
		t.Fatalf("message %q", got)
	}
	if discordEscape("a@everyone") != "a@​everyone" {
		t.Fatalf("escape %q", discordEscape("a@everyone"))
	}
}

func TestDraftPagesAccess(t *testing.T) {
	ts := newTestServer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted})
	cookie, csrf := ts.login(t, player)
	if res := ts.get(t, "/admin/draft", cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player saw admin draft: %d", res.StatusCode)
	}
	if res := ts.post(t, "/admin/draft/pick", url.Values{"csrf": {csrf}, "pick": {"1"}, "player_id": {"1"}}, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player picked: %d", res.StatusCode)
	}

	org, orgCSRF := ts.organizer(t)
	p := ts.readyPlayers(t, 4)
	ts.DB.Model(p[0]).Update("steam_url", "https://steamcommunity.com/profiles/76561198000000001")
	if res := ts.get(t, "/admin/draft", org); res.StatusCode != http.StatusOK || !strings.Contains(body(t, res), "Багуудыг үүсгэх") {
		t.Fatal("admin draft page before captains")
	}
	ts.setCaptains(t, org, orgCSRF, p[0].ID, p[1].ID)
	ts.pick(t, org, orgCSRF, 1, p[2].ID)

	page := body(t, ts.get(t, "/admin/draft", org))
	for _, want := range []string{"p1-ийн баг", "p2-ийн баг", "2-р сонголт", "↩ 1-р сонголтыг буцаах"} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}

	for _, path := range []string{"/draft", "/draft/board", "/draft?obs=1"} {
		res := ts.get(t, path)
		page := body(t, res)
		if res.StatusCode != http.StatusOK || !strings.Contains(page, "p1-ийн баг") || !strings.Contains(page, "p3") {
			t.Errorf("%s: status %d", path, res.StatusCode)
		}
		if strings.Contains(page, "1001") || strings.Contains(page, "76561198000000001") {
			t.Errorf("%s shows Discord or Steam IDs", path)
		}
	}
	if strings.Contains(body(t, ts.get(t, "/draft?obs=1")), `class="bar"`) {
		t.Error("obs view kept the header")
	}
}
