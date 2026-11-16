package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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

// pick makes an organizer pick, spinning the wheel first when the pick waits for it.
func (ts *testServer) pick(t *testing.T, cookie *http.Cookie, csrf string, pickNo int, player uint) *http.Response {
	t.Helper()
	if d := ts.draftState(t); d.NeedSpin {
		ts.spin(t, cookie, csrf, d.Spun)
	}
	return ts.post(t, "/admin/draft/pick", url.Values{"csrf": {csrf}, "pick": {strconv.Itoa(pickNo)}, "player_id": {strconv.Itoa(int(player))}}, cookie)
}

func (ts *testServer) spin(t *testing.T, cookie *http.Cookie, csrf string, spun int) *http.Response {
	t.Helper()
	return ts.post(t, "/admin/draft/spin", url.Values{"csrf": {csrf}, "spun": {strconv.Itoa(spun)}}, cookie)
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
	if len(state.Teams[0].Members) != 1 || state.Teams[0].Members[0].Round != 0 || len(state.Pool) != 8 || state.PickNo != 1 || state.Turn != -1 || !state.NeedSpin {
		t.Fatalf("state %+v", state)
	}

	// With the teams made, «Мөр нэмэх» still adds an empty row and «Мөр хасах» drops the last, until the wheel turns.
	rows := func(path string) int {
		return strings.Count(body(t, ts.get(t, path, cookie)), `<select name="captain">`)
	}
	if got := rows("/admin/draft"); got != 2 {
		t.Fatalf("rows for two teams: %d", got)
	}
	if page := body(t, ts.get(t, "/admin/draft?n=3", cookie)); strings.Count(page, `<select name="captain">`) != 3 || !strings.Contains(page, `href="/admin/draft?n=4"`) {
		t.Fatal("«Мөр нэмэх» does nothing once the teams are made")
	}
	if got := rows("/admin/draft?n=99"); got != 2 {
		t.Fatalf("more rows than ready players: %d", got)
	}
	if res := ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID); res.StatusCode != http.StatusSeeOther || len(ts.draftState(t).Teams) != 3 {
		t.Fatalf("a third captain added: %d", res.StatusCode)
	}
	if got := rows("/admin/draft?n=2"); got != 2 {
		t.Fatalf("«Мөр хасах»: %d rows", got)
	}
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)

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
	p := ts.readyPlayers(t, 5)
	ts.DB.Model(p[0]).Update("steam_url", "https://steamcommunity.com/profiles/76561198000000001")
	if res := ts.get(t, "/admin/draft", org); res.StatusCode != http.StatusOK || !strings.Contains(body(t, res), "Багуудыг үүсгэх") {
		t.Fatal("admin draft page before captains")
	}
	ts.setCaptains(t, org, orgCSRF, p[0].ID, p[1].ID, p[2].ID)
	ts.pick(t, org, orgCSRF, 1, p[3].ID)

	page := body(t, ts.get(t, "/admin/draft", org))
	for _, want := range []string{"p1-ийн баг", "p2-ийн баг", "2-р ээлжийг тодруулна", "1-р сонголтыг буцаах", "Хүрд эргүүлэх", "Эхлээд хүрдийг эргүүлнэ"} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page lacks %q", want)
		}
	}

	for _, path := range []string{"/draft", "/draft/board", "/draft?obs=1"} {
		res := ts.get(t, path)
		page := body(t, res)
		if res.StatusCode != http.StatusOK || !strings.Contains(page, "p1-ийн баг") || !strings.Contains(page, "p4") {
			t.Errorf("%s: status %d", path, res.StatusCode)
		}
		// The Steam profile is linked on purpose; Discord IDs stay off public pages.
		if strings.Contains(page, ">1001<") || strings.Contains(page, `"1001"`) || !strings.Contains(page, "steamcommunity.com/profiles/76561198000000001") {
			t.Errorf("%s: Discord ID shown or Steam link missing", path)
		}
	}
	if strings.Contains(body(t, ts.get(t, "/draft?obs=1")), `class="bar"`) {
		t.Error("obs view kept the header")
	}
}

func TestDraftBoardQueueAndSlots(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	ts.pick(t, cookie, csrf, 1, p[3].ID)

	// Pick 2 waits for the wheel to name the second team.
	d := ts.draftState(t)
	if !d.NeedSpin || d.Turn != -1 || d.Spun != 1 || d.Wheel == nil || len(d.Wheel.Segs) != 2 || d.Wheel.SpinID != 0 {
		t.Fatalf("before spin: need %v turn %d spun %d wheel %+v", d.NeedSpin, d.Turn, d.Spun, d.Wheel)
	}
	ts.spin(t, cookie, csrf, 1)

	d = ts.draftState(t)
	// 3 teams of 5 take 12 picks; pick 2 is B's; C is not placed yet, so its picks show as unknown.
	if d.Total != 12 || d.Turn != 1 || len(d.Queue) != 0 || d.Wheel == nil || d.Wheel.Order != 2 || d.Wheel.Winner != "p2-ийн баг" {
		t.Fatalf("total %d turn %d queue %v wheel %+v", d.Total, d.Turn, d.Queue, d.Wheel)
	}
	if fmt.Sprint(d.Teams[0].Upcoming) != "[6 7 12]" || d.Teams[0].Members[1].Pick != 1 {
		t.Fatalf("team A upcoming %v members %+v", d.Teams[0].Upcoming, d.Teams[0].Members)
	}
	if len(d.Rail) != 12 || d.Rail[0].State != "done" || d.Rail[1].State != "now" || d.Rail[2].State != "next" || !d.Rail[3].RoundStart || d.Rail[3].Order != 0 || d.Rail[4].Order != 2 {
		t.Fatalf("rail %+v", d.Rail)
	}
	if len(d.Recent) != 1 || d.Recent[0].Player != "p4" || d.Recent[0].Team != "p1-ийн баг" {
		t.Fatalf("recent %+v", d.Recent)
	}
	if levelBand(level(1)) != 1 || levelBand(level(3)) != 2 || levelBand(level(7)) != 3 || levelBand(level(9)) != 4 || levelBand(level(10)) != 5 || levelBand(nil) != 0 {
		t.Fatal("bands")
	}
	if levelArc(level(1)) != 8 || levelArc(level(10)) != 80 || levelArc(nil) != 0 {
		t.Fatal("arcs")
	}
}

func TestDraftBoardSkipsUnchanged(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)

	v := ts.draftState(t).Version
	if res := ts.get(t, "/draft/board?v="+v); res.StatusCode != http.StatusNoContent {
		t.Fatalf("unchanged board: %d", res.StatusCode)
	}
	ts.pick(t, cookie, csrf, 1, p[3].ID)
	res := ts.get(t, "/draft/board?v="+v)
	page := body(t, res)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, `class=" fresh"`) || !strings.Contains(page, "2-р ээлжийг тодруулна") {
		t.Fatalf("changed board: %d", res.StatusCode)
	}
	// A pick older than a few seconds no longer animates.
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) }
	if strings.Contains(body(t, ts.get(t, "/draft/board")), "fresh") {
		t.Fatal("old pick still fresh")
	}
	// A rename changes the version too.
	v = ts.draftState(t).Version
	ts.post(t, fmt.Sprintf("/admin/teams/%d/name", ts.draftState(t).Teams[0].ID), url.Values{"csrf": {csrf}, "name": {"Wolves"}}, cookie)
	if ts.draftState(t).Version == v {
		t.Fatal("rename kept the version")
	}
	if page := body(t, ts.get(t, "/draft?obs=1")); !strings.Contains(page, "obs-band") || !strings.Contains(page, "Wolves") {
		t.Fatal("obs board")
	}
}

func TestBuildWheel(t *testing.T) {
	w := buildWheel([]string{"a", "b", "c", "d"}, 1)
	// Slice 1 spans 0°–90° clockwise from the top; six turns less 135° puts its middle under the pointer.
	if len(w.Segs) != 4 || w.End != "2025.00" || !w.Segs[1].Win || w.Segs[0].Win || !w.Segs[1].Alternate {
		t.Fatalf("wheel %+v", w)
	}
	if one := buildWheel([]string{"only"}, 0); !one.Segs[0].Whole || one.End != "1980.00" {
		t.Fatalf("one slice %+v", one)
	}
	if still := buildWheel([]string{"a", "b"}, -1); still.End != "0" {
		t.Fatalf("still wheel %+v", still)
	}
}

func TestWheelSpin(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	ts.Random = func(n int) int { return n - 1 } // land on the last captain left

	if res := ts.spin(t, cookie, csrf, 1); res.StatusCode != http.StatusConflict {
		t.Fatalf("stale spin count: %d", res.StatusCode)
	}
	if res := ts.spin(t, cookie, csrf, 0); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/draft" {
		t.Fatalf("spin: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// The organizer's page turns the wheel too, holds the result back, and reloads once it stops.
	if page := body(t, ts.get(t, "/admin/draft", cookie)); !strings.Contains(page, `class="wheel-rot turn"`) || !strings.Contains(page, "htmx.ajax") || strings.Contains(page, `action="/admin/draft/pick"`) {
		t.Fatal("admin page while the wheel turns")
	}
	if res := ts.spin(t, cookie, csrf, 0); res.StatusCode != http.StatusConflict {
		t.Fatalf("double click spun again: %d", res.StatusCode)
	}
	d := ts.draftState(t)
	if d.Spun != 1 || d.Teams[0].CaptainPlayerID != p[2].ID || d.TurnTeam() == nil || d.TurnTeam().CaptainPlayerID != p[2].ID {
		t.Fatalf("after spin %+v", d.Teams)
	}
	var spin models.WheelSpin
	ts.DB.First(&spin)
	if spin.Order != 1 || spin.TeamID != d.Teams[0].ID || strings.Count(spin.Candidates, ",") != 2 || spin.SpunBy != "900" {
		t.Fatalf("spin row %+v", spin)
	}
	// The next spin waits for that captain's pick.
	if res := ts.spin(t, cookie, csrf, 1); res.StatusCode != http.StatusConflict {
		t.Fatalf("spin before the pick: %d", res.StatusCode)
	}
	// Captains cannot be changed once the wheel has turned.
	if res := ts.setCaptains(t, cookie, csrf, p[3].ID, p[4].ID); res.StatusCode != http.StatusConflict {
		t.Fatalf("captains after spin: %d", res.StatusCode)
	}

	// While the wheel turns on screen the public board keeps the winner back; a few seconds later it shows.
	page := body(t, ts.get(t, "/draft"))
	if !strings.Contains(page, "Хүрд эргэж байна") || !strings.Contains(page, `class="wheel-rot turn"`) || strings.Contains(page, "Сонгож байна") {
		t.Fatal("spinning board")
	}
	// A viewer whose page arrives two seconds into the turn starts the wheel two seconds in, so every screen
	// stops at the same moment. While the wheel is awaited or turning, the board asks again every second.
	ts.Now = func() time.Time { return spin.SpunAt.Add(2 * time.Second) }
	page = body(t, ts.get(t, "/draft"))
	if !strings.Contains(page, `style="--skip: -2000ms"`) || !strings.Contains(page, `data-skip="2000"`) || !strings.Contains(page, `hx-trigger="every 1s"`) {
		t.Fatal("a late viewer's wheel must start part-way and poll fast")
	}
	if admin := body(t, ts.get(t, "/admin/draft", cookie)); !strings.Contains(admin, `style="--skip: -2000ms"`) || !strings.Contains(admin, "5300") {
		t.Fatal("the organizer's wheel must start part-way and reload when it stops")
	}
	// The result stays back for a moment after the wheel stops, so no screen shows it early.
	ts.Now = func() time.Time { return spin.SpunAt.Add(wheelTurn + 300*time.Millisecond) }
	if page := body(t, ts.get(t, "/draft")); strings.Contains(page, "Сонгож байна") || !strings.Contains(page, "Хүрд эргэж байна") {
		t.Fatal("the result showed before every screen's wheel had stopped")
	}
	ts.Now = func() time.Time { return spin.SpunAt.Add(10 * time.Second) }
	page = body(t, ts.get(t, "/draft"))
	if !strings.Contains(page, "Сонгож байна") || strings.Contains(page, "wheel-rot turn") || !strings.Contains(page, "1-р ээлж") || !strings.Contains(page, `hx-trigger="every 3s"`) {
		t.Fatal("landed board")
	}

	org := &models.Player{}
	ts.DB.Where("discord_id = ?", "900").First(org)
	player := ts.addPlayer(t, models.Player{DiscordID: "777"})
	pc, pcsrf := ts.login(t, player)
	if res := ts.post(t, "/admin/draft/spin", url.Values{"csrf": {pcsrf}, "spun": {"1"}}, pc); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player spun: %d", res.StatusCode)
	}
}

// The captains' form shows a row for every full team the ready players make, chosen or not, so a team
// still waiting for its captain shows as an empty row. A captain is marked with a crown, not a «C».
func TestCaptainRowsAndCrown(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15) // three full teams
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)
	// Teams saved before the number of teams was kept, as on production: the ready players set the rows.
	ts.DB.Model(&models.Tournament{}).Where("1 = 1").Update("draft_teams", 0)

	page := body(t, ts.get(t, "/admin/draft", cookie))
	if got := strings.Count(page, `<select name="captain">`); got != 3 {
		t.Fatalf("rows with two of three captains chosen: %d", got)
	}
	if strings.Count(page, `<option value="" selected>—</option>`) != 1 {
		t.Fatal("the third row must be empty")
	}
	if strings.Contains(page, `>C</abbr>`) || !strings.Contains(page, `class="crown"`) || !strings.Contains(page, `aria-label="Ахлагч"`) {
		t.Fatal("a captain must be marked with the crown")
	}
	// Saving with the empty row keeps the two teams.
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, 0)
	if n := len(ts.draftState(t).Teams); n != 2 {
		t.Fatalf("teams after saving an empty row: %d", n)
	}
	public := body(t, ts.get(t, "/draft"))
	if strings.Contains(public, `>C</abbr>`) || !strings.Contains(public, `class="crown"`) {
		t.Fatal("the public board must use the crown")
	}

	// The board shows the team still without a captain as an empty card, and the organizer is warned
	// before the wheel turns with a team left out.
	if d := ts.draftState(t); d.Waiting != 1 || d.Columns() != 3 {
		t.Fatalf("waiting %d, columns %d", d.Waiting, d.Columns())
	}
	if strings.Count(public, "Ахлагч сонгогдохыг хүлээж байна") != 1 || !strings.Contains(public, `style="--n: 3"`) || !strings.Contains(public, "3-р баг") {
		t.Fatal("the public board lacks the empty card")
	}
	if admin := body(t, ts.get(t, "/admin/draft", cookie)); !strings.Contains(admin, "1 багийн ахлагч сонгогдоогүй") {
		t.Fatal("the organizer is not warned about the team without a captain")
	}
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	if page := body(t, ts.get(t, "/draft")); strings.Contains(page, "Ахлагч сонгогдохыг хүлээж байна") || ts.draftState(t).Waiting != 0 {
		t.Fatal("an empty card stays after every team has its captain")
	}
	// Once the wheel has turned the teams are fixed, so no empty card shows even if players are left over.
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)
	ts.spin(t, cookie, csrf, 0)
	if d := ts.draftState(t); d.Waiting != 0 {
		t.Fatalf("waiting after the wheel turned: %d", d.Waiting)
	}
}

// The organizer can plan more teams than the ready players make yet (more players are still registering):
// the rows saved with the captains form, chosen or empty, are kept, and every planned team without a captain
// shows as an empty row and an empty card.
func TestPlannedTeams(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15) // three full teams
	form := url.Values{"csrf": {csrf}, "captain": {fmt.Sprint(p[0].ID), fmt.Sprint(p[1].ID), "", "", ""}}
	if res := ts.post(t, "/admin/draft/captains", form, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("five rows, two captains: %d %s", res.StatusCode, body(t, res))
	}
	d := ts.draftState(t)
	if len(d.Teams) != 2 || d.Waiting != 3 || d.Columns() != 5 || d.Tournament.DraftTeams != 5 {
		t.Fatalf("teams %d, waiting %d, columns %d, planned %d", len(d.Teams), d.Waiting, d.Columns(), d.Tournament.DraftTeams)
	}
	if page := body(t, ts.get(t, "/admin/draft", cookie)); strings.Count(page, `<select name="captain">`) != 5 || !strings.Contains(page, "3 багийн ахлагч сонгогдоогүй") {
		t.Fatal("the form must keep the five planned rows")
	}
	if page := body(t, ts.get(t, "/draft")); strings.Count(page, "Ахлагч сонгогдохыг хүлээж байна") != 3 || !strings.Contains(page, "5-р баг") {
		t.Fatal("the board must show the three planned teams without a captain")
	}
	// «Мөр хасах» then saving lowers the number, even below the teams the ready players make: the
	// organizer's number stands.
	for _, want := range []int{4, 3, 2} {
		shown := body(t, ts.get(t, fmt.Sprintf("/admin/draft?n=%d", want), cookie))
		if got := strings.Count(shown, `<select name="captain">`); got != want {
			t.Fatalf("«Мөр хасах» to %d shows %d rows", want, got)
		}
		save := url.Values{"csrf": {csrf}, "captain": {fmt.Sprint(p[0].ID), fmt.Sprint(p[1].ID)}}
		for range want - 2 {
			save.Add("captain", "")
		}
		ts.post(t, "/admin/draft/captains", save, cookie)
		if got := strings.Count(body(t, ts.get(t, "/admin/draft", cookie)), `<select name="captain">`); got != want {
			t.Fatalf("after saving %d rows the form shows %d", want, got)
		}
		if d := ts.draftState(t); d.Columns() != want || d.Waiting != want-2 {
			t.Fatalf("after saving %d rows: columns %d, waiting %d", want, d.Columns(), d.Waiting)
		}
	}
	too := url.Values{"csrf": {csrf}, "captain": {fmt.Sprint(p[0].ID), fmt.Sprint(p[1].ID)}}
	for range maxTeams {
		too.Add("captain", "")
	}
	if res := ts.post(t, "/admin/draft/captains", too, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("too many rows: %d", res.StatusCode)
	}
}

func TestPotFor(t *testing.T) {
	for _, tc := range []struct{ index, teams, pots, want int }{
		{0, 9, 4, 1}, {8, 9, 4, 1}, {9, 9, 4, 2}, {35, 9, 4, 4}, {36, 9, 4, 4}, {40, 9, 4, 4}, {0, 0, 4, 0},
	} {
		if got := potFor(tc.index, tc.teams, tc.pots); got != tc.want {
			t.Errorf("potFor(%d, %d, %d) = %d, want %d", tc.index, tc.teams, tc.pots, got, tc.want)
		}
	}
}

// Until the wheel first turns the pots follow the pool; the first spin fixes them, so a later level change
// does not move anyone, and a player who becomes ready afterwards has no pot.
func TestPotsPreviewAndFreeze(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	unknown := ts.addPlayer(t, models.Player{DiscordID: "u0", DiscordUsername: "aaa_unknown", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(rules.LevelUnknown)})

	pots := func() string {
		var out []string
		for _, m := range ts.draftState(t).Pool {
			out = append(out, fmt.Sprint(m.Pot))
		}
		return strings.Join(out, ",")
	}
	// Twelve players fill four pots of three; the «?» player sorts last and joins the last pot: who is left
	// over is decided by the draft, not before it.
	if got := pots(); got != "1,1,1,2,2,2,3,3,3,4,4,4,4" {
		t.Fatalf("preview pots %s", got)
	}
	if d := ts.draftState(t); d.Pool[len(d.Pool)-1].PlayerID != unknown.ID {
		t.Fatal("the «?» player must sort last")
	}

	preview := map[uint]int{}
	for _, m := range ts.draftState(t).Pool {
		preview[m.PlayerID] = m.Pot
	}
	ts.spin(t, cookie, csrf, 0)
	var stored []models.Player
	ts.DB.Where("discord_id <> ?", "900").Find(&stored)
	for _, s := range stored {
		if want, inPool := preview[s.ID]; inPool && s.DraftPot != want {
			t.Errorf("%s: stored pot %d, preview %d", s.DiscordUsername, s.DraftPot, want)
		} else if !inPool && s.DraftPot != 0 {
			t.Errorf("captain %s got pot %d", s.DiscordUsername, s.DraftPot)
		}
	}
	potOf := func(id uint) int {
		t.Helper()
		for _, m := range ts.draftState(t).Pool {
			if m.PlayerID == id {
				return m.Pot
			}
		}
		t.Fatalf("player %d not in the pool", id)
		return -1
	}
	// p4 drops to level 1 after the spin: still pot 1.
	ts.DB.Model(p[3]).Update("level", 1)
	if got := potOf(p[3].ID); got != 1 {
		t.Fatalf("p4 pot %d after the level change", got)
	}
	late := ts.addPlayer(t, models.Player{DiscordID: "late", DiscordUsername: "late", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(10)})
	if got := potOf(late.ID); got != 0 {
		t.Fatalf("a player ready after the spin got pot %d", got)
	}
}

// A captain picks from the round's pot; the organizer may pick anyone. If an out-of-pot pick by the organizer
// leaves a captain's pot empty, that captain may take a player left over from an earlier pot.
func TestCaptainPicksFromPot(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15) // captains p1–p3; pots: p4–p6, p7–p9, p10–p12, p13–p15
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	ts.Random = func(int) int { return 0 } // the wheel names p1, then p2; p3 is placed last
	ts.spin(t, cookie, csrf, 0)
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) }
	capA, csrfA := ts.login(t, p[0])
	pick := func(c *http.Cookie, token string, no int, player uint) *http.Response {
		return ts.post(t, "/draft/pick", url.Values{"csrf": {token}, "pick": {strconv.Itoa(no)}, "player_id": {strconv.Itoa(int(player))}}, c)
	}

	page := body(t, ts.get(t, "/draft", capA))
	if strings.Count(page, `action="/draft/pick"`) != 3 {
		t.Fatalf("captain sees %d players to pick, want the 3 of pot 1", strings.Count(page, `action="/draft/pick"`))
	}
	// While picking, the captain still sees who is in the other pots, and is told which pot to pick from.
	if !strings.Contains(page, "4-р сав") || !strings.Contains(page, "1-р савнаас сонгоно") {
		t.Fatal("the captain on turn must see the other pots and which pot to pick from")
	}
	// A player ready only after the first spin has no pot: captains cannot take them, the organizer can.
	late := ts.addPlayer(t, models.Player{DiscordID: "late", DiscordUsername: "late", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(10)})
	if res := pick(capA, csrfA, 1, late.ID); res.StatusCode != http.StatusConflict {
		t.Fatalf("captain took a player with no pot: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/draft")); !strings.Contains(page, "Нөөц") {
		t.Fatal("the player with no pot must show under «Нөөц»")
	}
	res := pick(capA, csrfA, 1, p[6].ID)
	if msg := body(t, res); res.StatusCode != http.StatusConflict || !strings.Contains(msg, "Энэ тойрогт 1-р савнаас сонгоно.") {
		t.Fatalf("captain took a pot-2 player in round 1: %d %q", res.StatusCode, msg)
	}
	// The organizer may: p7 (pot 2) goes to p1's team in round 1.
	if res := ts.pick(t, cookie, csrf, 1, p[6].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer out-of-pot pick: %d %s", res.StatusCode, body(t, res))
	}
	ts.pick(t, cookie, csrf, 2, p[3].ID)
	ts.pick(t, cookie, csrf, 3, p[4].ID)
	// Round 2 runs p3, p2, p1; pot 2 has p8 and p9 left, so p1's pick 6 finds it empty.
	ts.pick(t, cookie, csrf, 4, p[7].ID)
	ts.pick(t, cookie, csrf, 5, p[8].ID)
	if d := ts.draftState(t); d.PotLimit() != 2 || d.TurnTeam().CaptainPlayerID != p[0].ID {
		t.Fatalf("pick 6: limit %d, turn %+v", d.PotLimit(), d.TurnTeam())
	}
	if page := body(t, ts.get(t, "/draft", capA)); strings.Count(page, `action="/draft/pick"`) != 1 || !strings.Contains(page, `name="player_id" value="`+strconv.Itoa(int(p[5].ID))+`"`) {
		t.Fatal("with pot 2 empty the captain must be offered the pot-1 leftover only")
	}
	if res := pick(capA, csrfA, 6, p[9].ID); res.StatusCode != http.StatusConflict || !strings.Contains(body(t, res), "2-р савнаас") {
		t.Fatalf("captain took a pot-3 player in round 2: %d", res.StatusCode)
	}
	if res := pick(capA, csrfA, 6, p[5].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("captain took the pot-1 leftover: %d %s", res.StatusCode, body(t, res))
	}
	// Undone, the leftover goes back with its pot and the captain on turn can take it again.
	ts.post(t, "/admin/draft/undo", url.Values{"csrf": {csrf}, "pick": {"6"}}, cookie)
	back := slices.IndexFunc(ts.draftState(t).Pool, func(m draftMember) bool { return m.PlayerID == p[5].ID })
	if back < 0 || ts.draftState(t).Pool[back].Pot != 1 {
		t.Fatal("the undone player must be back in the pool with pot 1")
	}
	if res := pick(capA, csrfA, 6, p[5].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("captain re-picked the undone player: %d %s", res.StatusCode, body(t, res))
	}
	// The organizer can still place the player with no pot.
	if res := ts.pick(t, cookie, csrf, 7, late.ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer pick of a player with no pot: %d %s", res.StatusCode, body(t, res))
	}
}

// The boards group the unpicked players by pot: a preview before the wheel turns, the round's pot marked
// after; players past the last pot show as reserve. The organizer's table shows each player's pot.
func TestPotsOnBoards(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 16) // captains p1–p3, three pots of three and a last pot of four
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)

	before := body(t, ts.get(t, "/draft"))
	for _, want := range []string{"Урьдчилсан сав · хүрд эргэхэд тогтоно", "1-р сав", "4-р сав"} {
		if !strings.Contains(before, want) {
			t.Errorf("board before the spin lacks %q", want)
		}
	}
	if strings.Contains(before, "Нөөц") {
		t.Error("nobody is set aside before the draft: the extra player belongs to the last pot")
	}
	ts.spin(t, cookie, csrf, 0)
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) }
	after := body(t, ts.get(t, "/draft"))
	if strings.Contains(after, "Урьдчилсан сав") || !strings.Contains(after, `class="pot current"`) || !strings.Contains(after, "1-р тойрог · 1-р сав · 1-р сонголт") {
		t.Fatal("board after the spin must mark the round's pot and name it in the clock")
	}
	if admin := body(t, ts.get(t, "/admin/draft", cookie)); !strings.Contains(admin, "<th>Сав</th>") || strings.Count(admin, `action="/admin/draft/pick"`) != 13 {
		t.Fatal("the organizer's table must show pots and keep a pick button for every player")
	}
}

// The wheel has nothing to decide once one captain is left: that captain takes the last place as soon as
// the captain before them has picked.
func TestLastCaptainNeedsNoSpin(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	ts.Random = func(int) int { return 0 } // the wheel names the first captain left each time
	ts.DraftChannel = "777"

	ts.spin(t, cookie, csrf, 0)
	ts.pick(t, cookie, csrf, 1, p[3].ID) // p1's pick; two captains are left, so the helper spins again
	if d := ts.draftState(t); !d.NeedSpin || d.Spun != 1 {
		t.Fatalf("two captains left must still wait for the wheel: need %v spun %d", d.NeedSpin, d.Spun)
	}
	if res := ts.pick(t, cookie, csrf, 2, p[4].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second pick: %d", res.StatusCode)
	}

	d := ts.draftState(t)
	if d.NeedSpin || d.Spun != 3 || d.Wheel != nil || d.TurnTeam() == nil || d.TurnTeam().CaptainPlayerID != p[2].ID || d.TurnTeam().Order() != "3" {
		t.Fatalf("last captain not placed: need %v spun %d wheel %v turn %+v", d.NeedSpin, d.Spun, d.Wheel, d.TurnTeam())
	}
	if res := ts.spin(t, cookie, csrf, 2); res.StatusCode != http.StatusConflict {
		t.Fatalf("spin with nobody left on the wheel: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/draft")); !strings.Contains(page, "Сонгож байна") || strings.Contains(page, `id="wheel"`) || !strings.Contains(page, `hx-trigger="every 3s"`) {
		t.Fatal("the board must show the last captain picking, without a wheel")
	}
	var spins int64
	ts.DB.Model(&models.WheelSpin{}).Count(&spins)
	if spins != 2 {
		t.Fatalf("%d spins", spins)
	}
	time.Sleep(50 * time.Millisecond) // the Discord posts go out in the background
	if posts := fmt.Sprint(ts.discord.posts); !strings.Contains(posts, "3-р ээлж") || !strings.Contains(posts, "p3") {
		t.Fatalf("no post for the last place: %s", posts)
	}

	// Taking the second captain's pick back keeps the order: it is their turn again, and no wheel returns.
	ts.post(t, "/admin/draft/undo", url.Values{"csrf": {csrf}, "pick": {"2"}}, cookie)
	if d := ts.draftState(t); d.NeedSpin || d.Spun != 3 || d.TurnTeam() == nil || d.TurnTeam().CaptainPlayerID != p[1].ID {
		t.Fatalf("after undo: need %v spun %d turn %+v", d.NeedSpin, d.Spun, d.TurnTeam())
	}
	if res := ts.pick(t, cookie, csrf, 2, p[4].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("repick: %d", res.StatusCode)
	}
	if res := ts.pick(t, cookie, csrf, 3, p[5].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("last captain's pick: %d", res.StatusCode)
	}
}

func TestCaptainPicksOnTheirTurn(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)
	ts.spin(t, cookie, csrf, 0)
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) } // past the wheel's turn

	a, aCSRF := ts.login(t, p[0])
	b, bCSRF := ts.login(t, p[1])
	form := func(token string, player uint, pick int) url.Values {
		return url.Values{"csrf": {token}, "player_id": {strconv.Itoa(int(player))}, "pick": {strconv.Itoa(pick)}}
	}

	page := body(t, ts.get(t, "/draft", a))
	if !strings.Contains(page, "Таны <em>ээлж</em>") || !strings.Contains(page, `action="/draft/pick"`) {
		t.Fatal("captain A sees no pick buttons on their turn")
	}
	if page := body(t, ts.get(t, "/draft", b)); strings.Contains(page, `action="/draft/pick"`) {
		t.Fatal("captain B sees pick buttons out of turn")
	}
	if page := body(t, ts.get(t, "/draft?obs=1", a)); strings.Contains(page, `action="/draft/pick"`) {
		t.Fatal("the overlay shows pick buttons")
	}

	if res := ts.post(t, "/draft/pick", form(bCSRF, p[2].ID, 1), b); res.StatusCode != http.StatusForbidden {
		t.Fatalf("B picked on A's turn: %d", res.StatusCode)
	}
	if res := ts.post(t, "/draft/pick", form("bad", p[2].ID, 1), a); res.StatusCode != http.StatusForbidden {
		t.Fatalf("bad csrf: %d", res.StatusCode)
	}
	if res := ts.post(t, "/draft/pick", form(aCSRF, p[2].ID, 2), a); res.StatusCode != http.StatusConflict {
		t.Fatalf("stale pick number: %d", res.StatusCode)
	}
	res := ts.post(t, "/draft/pick", form(aCSRF, p[2].ID, 1), a)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/draft" {
		t.Fatalf("A's pick: %d", res.StatusCode)
	}
	var pick models.DraftPick
	ts.DB.First(&pick)
	if pick.MadeBy != p[0].DiscordID || pick.PlayerID != p[2].ID {
		t.Fatalf("pick row %+v", pick)
	}

	// The organizer can still pick for a captain.
	ts.spin(t, cookie, csrf, 1)
	if res := ts.pick(t, cookie, csrf, 2, p[3].ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer pick for B: %d", res.StatusCode)
	}
}

func TestSpinningKeepsColumnOrder(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 15)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	ts.Random = func(n int) int { return n - 1 }
	ts.spin(t, cookie, csrf, 0)

	d := ts.draftState(t)
	d.applySpin(ts.Now())
	if !d.Spinning || d.Teams[0].CaptainPlayerID != p[0].ID || d.Teams[2].CaptainPlayerID != p[2].ID || d.Teams[2].Order() != "?" {
		t.Fatalf("spinning columns %v %v %v", d.Teams[0].CaptainPlayerID, d.Teams[2].CaptainPlayerID, d.Teams[2].Order())
	}

	// Nothing else on the board may name the winner while the wheel turns: its card lists no picks to come,
	// and the rail keeps its steps as "?".
	if len(d.Teams[2].Upcoming) != 0 {
		t.Fatalf("the winner's card lists its coming picks %v", d.Teams[2].Upcoming)
	}
	for _, step := range d.Rail {
		if step.Order != 0 || step.Team != "?" {
			t.Fatalf("the rail names a team during the first spin: %+v", step)
		}
	}
	page := body(t, ts.get(t, "/draft"))
	if strings.Contains(page, "· p3-ийн баг") || strings.Contains(page, `<span class="no">#1</span>`) {
		t.Fatal("the turning board gives the winner away in the rail or the team cards")
	}
	// Once the wheel has stopped they all show.
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) }
	landed := ts.draftState(t)
	landed.applySpin(ts.Now())
	if fmt.Sprint(landed.Teams[0].Upcoming) != "[1 6 7 12]" || landed.Rail[0].Order != 1 || landed.Rail[0].Team != "p3-ийн баг" {
		t.Fatalf("after the wheel stopped: upcoming %v rail %+v", landed.Teams[0].Upcoming, landed.Rail[0])
	}
}

// The stream overlay keeps every team in one row, so from six teams up the board asks for tighter cards.
func TestDraftBoardDenseFromSixTeams(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 6)

	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID, p[3].ID, p[4].ID)
	if page := body(t, ts.get(t, "/draft?obs=1")); !strings.Contains(page, `class="cols"`) {
		t.Fatal("five teams should keep the roomy cards")
	}

	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID, p[3].ID, p[4].ID, p[5].ID)
	if page := body(t, ts.get(t, "/draft?obs=1")); !strings.Contains(page, `class="cols dense"`) {
		t.Fatal("six teams should get the dense cards")
	}
}

// More players than places: the extras join the last pot, so captains choose who is left over. With three
// teams of five and 14 players, the last pot holds five; after the fourth round two remain unpicked.
func TestExtrasJoinLastPot(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 17)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID, p[2].ID)
	last := ts.draftState(t).Pool
	if n := len(last); n != 14 || last[n-1].Pot != 4 || last[n-2].Pot != 4 || last[8].Pot != 3 || last[9].Pot != 4 {
		t.Fatalf("pots of the 14 players: %v", last)
	}
	weakest := last[len(last)-1].PlayerID
	// Rounds 1–3: the organizer takes the first player of the round's pot.
	for round := 1; round <= 3; round++ {
		for range 3 {
			d := ts.draftState(t)
			i := slices.IndexFunc(d.Pool, func(m draftMember) bool { return m.Pot == round })
			if res := ts.pick(t, cookie, csrf, d.PickNo, d.Pool[i].PlayerID); res.StatusCode != http.StatusSeeOther {
				t.Fatalf("round %d pick: %d", round, res.StatusCode)
			}
		}
	}
	// Round 4: the captain on turn may take any of the five, the weakest included.
	d := ts.draftState(t)
	i := slices.IndexFunc(d.Pool, func(m draftMember) bool { return m.PlayerID == weakest })
	if d.Round != 4 || d.PotLimit() != 4 || i < 0 || !d.CaptainMay(d.Pool[i]) {
		t.Fatalf("round %d, limit %d: the weakest extra must be pickable in the last round", d.Round, d.PotLimit())
	}
	for range 3 {
		d := ts.draftState(t)
		if res := ts.pick(t, cookie, csrf, d.PickNo, d.Pool[len(d.Pool)-1].PlayerID); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("round 4 pick: %d", res.StatusCode)
		}
	}
	if d := ts.draftState(t); !d.Done() || len(d.Pool) != 2 {
		t.Fatalf("done %v with %d left over, want 2", d.Done(), len(d.Pool))
	}
}

// Each team card shows the members' average level, rounded to a whole level and drawn with the same badge
// as a player's level, under «AVG», instead of the total. A «?» player is left out of the average, as their
// level is not known; a team with no known level gets «?».
func TestTeamAverage(t *testing.T) {
	lv := func(n int) *int { return &n }
	for _, tc := range []struct {
		levels []*int
		want   int
	}{
		{[]*int{lv(10)}, 10},
		{[]*int{lv(10), lv(8), lv(5)}, 8},
		{[]*int{lv(9), lv(rules.LevelUnknown), lv(4)}, 7},
		{[]*int{lv(5), lv(4), lv(4)}, 4},
		{[]*int{lv(rules.LevelUnknown)}, rules.LevelUnknown},
		{nil, rules.LevelUnknown},
	} {
		var team draftTeam
		for _, l := range tc.levels {
			team.Members = append(team.Members, draftMember{Level: l})
		}
		if got := team.AvgLevel(); got == nil || *got != tc.want {
			t.Errorf("levels %v: average %v, want %d", tc.levels, got, tc.want)
		}
	}

	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID) // levels 10 and 9
	page := body(t, ts.get(t, "/draft"))
	badge := func(level int) *regexp.Regexp {
		return regexp.MustCompile(`>AVG</small><svg class="lvl-ring b\d" viewBox="0 0 36 36" role="img" aria-label="Түвшин ` + strconv.Itoa(level) + `"`)
	}
	if !badge(10).MatchString(page) || !badge(9).MatchString(page) || strings.Contains(page, ">дундаж") {
		t.Fatal("team cards must show the average as a level badge under «AVG»")
	}
	// The average replaces the level total on the card.
	if strings.Contains(page, "Багийн нийт түвшин") || strings.Contains(page, "</span><b>10</b>") {
		t.Fatal("team cards must not show the level total")
	}
	// Nor the bar that filled by the total: the badge says how strong the team is.
	if strings.Contains(page, `style="--p:`) {
		t.Fatal("team cards must not show the strength bar")
	}
	// Instead the card counts its members against the team size: two captains alone are 1/5 each.
	if strings.Count(page, `<small class="count">1/5</small>`) != 2 {
		t.Fatal("each live team card must count its members, 1/5 for a captain alone")
	}
	ts.pick(t, cookie, csrf, 1, p[2].ID)
	if page := body(t, ts.get(t, "/draft")); strings.Count(page, `<small class="count">2/5</small>`) != 1 {
		t.Fatal("the team that picked must count 2/5")
	}
}
