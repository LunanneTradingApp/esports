package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func level(n int) *int { return &n }

func steamAt(s string) *string { return &s }

func TestAdminRankSaves(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "bat", Status: rules.StatusCompleted})

	form := url.Values{"csrf": {csrf}, "level": {"7"}, "review": {"ok"}, "captain": {"1"}, "note": {" FACEIT 8, 2100 цаг "}, "q": {"ba"}, "rank": {rankUnrated}}
	res := ts.post(t, fmt.Sprintf("/admin/players/%d/rank", p.ID), form, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d: %s", res.StatusCode, body(t, res))
	}
	if loc := res.Header.Get("Location"); !strings.Contains(loc, "q=ba") || !strings.Contains(loc, "rank=unrated") || strings.Contains(loc, "#") {
		t.Fatalf("location %q", loc)
	}

	var got models.Player
	ts.DB.First(&got, p.ID)
	if got.Level == nil || *got.Level != 7 || got.Review != rules.ReviewOK || !got.Captain || got.RankNote != "FACEIT 8, 2100 цаг" || got.RankedBy != "900" || got.RankedAt == nil {
		t.Fatalf("saved %+v", got)
	}

	// An empty level and an unticked captain clear them again.
	ts.post(t, fmt.Sprintf("/admin/players/%d/rank", p.ID), url.Values{"csrf": {csrf}, "level": {""}, "review": {"suspect"}}, cookie)
	got = models.Player{}
	ts.DB.First(&got, p.ID)
	if got.Level != nil || got.Captain || got.Review != rules.ReviewSuspect {
		t.Fatalf("cleared %+v", got)
	}
}

func TestAdminRankRejects(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	paid := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusPaid})
	unpaid := ts.addPlayer(t, models.Player{DiscordID: "2", Status: rules.StatusEligible})

	for name, tc := range map[string]struct {
		id     uint
		form   url.Values
		status int
	}{
		"level too high":     {paid.ID, url.Values{"level": {"11"}}, http.StatusUnprocessableEntity},
		"level negative":     {paid.ID, url.Values{"level": {"-1"}}, http.StatusUnprocessableEntity},
		"level not a number": {paid.ID, url.Values{"level": {"?"}}, http.StatusUnprocessableEntity},
		"bad review":         {paid.ID, url.Values{"review": {"maybe"}}, http.StatusUnprocessableEntity},
		"long note":          {paid.ID, url.Values{"note": {strings.Repeat("x", 501)}}, http.StatusUnprocessableEntity},
		"not paid":           {unpaid.ID, url.Values{"level": {"5"}}, http.StatusConflict},
		"no player":          {999, url.Values{"level": {"5"}}, http.StatusNotFound},
	} {
		tc.form.Set("csrf", csrf)
		if res := ts.post(t, fmt.Sprintf("/admin/players/%d/rank", tc.id), tc.form, cookie); res.StatusCode != tc.status {
			t.Errorf("%s: status %d", name, res.StatusCode)
		}
	}

	if res := ts.post(t, fmt.Sprintf("/admin/players/%d/rank", paid.ID), url.Values{"level": {"5"}}, cookie); res.StatusCode != http.StatusForbidden {
		t.Errorf("no csrf: %d", res.StatusCode)
	}
}

// A player whose rank cannot be found gets the level "?" (stored as 0): draft-ready once checked,
// shown as "?" everywhere and adding nothing to a team's total.
func TestUnknownLevel(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	low := ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "lowlevel", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(1)})
	p := ts.addPlayer(t, models.Player{DiscordID: "2", DiscordUsername: "mystery", Status: rules.StatusCompleted})
	ts.addPlayer(t, models.Player{DiscordID: "3", DiscordUsername: "pending", Status: rules.StatusCompleted})
	for i := range 2 { // two more for the pool, so the draft is not over once the captains are set
		ts.addPlayer(t, models.Player{DiscordID: fmt.Sprint("e", i), DiscordUsername: fmt.Sprint("extra", i), Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(5)})
	}

	res := ts.post(t, fmt.Sprintf("/admin/players/%d/rank", p.ID), url.Values{"csrf": {csrf}, "level": {"0"}, "review": {"ok"}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d: %s", res.StatusCode, body(t, res))
	}
	var got models.Player
	ts.DB.First(&got, p.ID)
	if got.Level == nil || *got.Level != rules.LevelUnknown || !rules.DraftReady(got.Status, got.Review, got.Level) {
		t.Fatalf("saved %+v", got)
	}

	admin := body(t, ts.get(t, "/admin", cookie))
	if !strings.Contains(admin, `<option value="0" selected>?</option>`) || !strings.Contains(admin, "<dt>Draft-д бэлэн</dt><dd>4</dd>") || !strings.Contains(admin, "<dt>Түвшин тогтоосон</dt><dd>4 / 5</dd>") {
		t.Error("admin table: the ? option is not selected or the player is not counted as ready")
	}
	if page := body(t, ts.get(t, "/admin?rank=unrated", cookie)); strings.Contains(page, "<span>@mystery</span>") || !strings.Contains(page, "<span>@pending</span>") {
		t.Error("a ? player is rated")
	}

	// The public list shows "?" under the lowest level and above players still being checked.
	page := body(t, ts.get(t, "/players"))
	lo, q, pending := strings.Index(page, "lowlevel"), strings.Index(page, "mystery"), strings.Index(page, "pending")
	if lo < 0 || lo > q || q > pending {
		t.Error("order: levels, then ?, then unchecked")
	}
	if !strings.Contains(page, `aria-label="Түвшин тодорхойгүй"`) || !strings.Contains(page, `>?</text>`) || strings.Contains(page, `aria-label="Түвшин 0"`) {
		t.Error("the public list must show ? for an unknown level")
	}

	mine, _ := ts.login(t, &got)
	if page := body(t, ts.get(t, "/register", mine)); !strings.Contains(page, `aria-label="Түвшин тодорхойгүй"`) || strings.Contains(page, "/ 10") {
		t.Error("the player's own page must show ? without a scale")
	}

	// In the draft the ? player is in the pool, last, and counts 0 in their team's total.
	d := ts.draftState(t)
	if len(d.Pool) != 4 || d.Pool[3].PlayerID != p.ID {
		t.Fatalf("pool %+v", d.Pool)
	}
	if res := ts.setCaptains(t, cookie, csrf, low.ID, p.ID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("captains %d: %s", res.StatusCode, body(t, res))
	}
	for _, team := range ts.draftState(t).Teams {
		if team.CaptainPlayerID == p.ID && team.Total != 0 {
			t.Errorf("total %d", team.Total)
		}
	}
	if page := body(t, ts.get(t, "/admin/draft", cookie)); !strings.Contains(page, `aria-label="Түвшин тодорхойгүй"`) || !strings.Contains(page, `<option value="0">?</option>`) {
		t.Error("draft board: ? badge and level filter")
	}

	if csv := body(t, ts.get(t, "/admin/players.csv", cookie)); !strings.Contains(csv, "mystery,2,completed,?,ok,no,yes") {
		t.Errorf("csv: %s", csv)
	}
	if levelText(level(0)) != "?" || levelText(level(7)) != "7" || levelText(nil) != "" || levelBand(level(0)) != 0 || levelArc(level(0)) != 0 {
		t.Error("level text, band or arc")
	}
	if msg := pickMessage(1, "A", draftMember{Name: "mystery", Level: level(0)}); !strings.HasSuffix(msg, "(түвшин ?)") {
		t.Errorf("message %q", msg)
	}
}

func TestRankingHiddenFromPlayers(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted})
	cookie, csrf := ts.login(t, p)

	if res := ts.post(t, fmt.Sprintf("/admin/players/%d/rank", p.ID), url.Values{"csrf": {csrf}, "level": {"10"}}, cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("rank %d", res.StatusCode)
	}
	if res := ts.get(t, "/admin/players.csv", cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("export %d", res.StatusCode)
	}
}

func TestAdminDraftSummaryAndFilter(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	for i := range 6 {
		ts.addPlayer(t, models.Player{DiscordID: fmt.Sprint("r", i), DiscordUsername: fmt.Sprint("ready", i), Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(5)})
	}
	ts.addPlayer(t, models.Player{DiscordID: "s", DiscordUsername: "sus", Status: rules.StatusCompleted, Review: rules.ReviewSuspect, Level: level(9), Captain: true})
	ts.addPlayer(t, models.Player{DiscordID: "p", DiscordUsername: "halfway", Status: rules.StatusPaid})

	page := body(t, ts.get(t, "/admin", cookie))
	for _, want := range []string{
		"<dt>Бүртгэл дууссан</dt><dd>7</dd>",
		"<dt>Төлсөн, мэдээлэл дутуу</dt><dd>1</dd>",
		"<dt>Түвшин тогтоосон</dt><dd>7 / 8</dd>",
		"<dt>Сэжигтэй</dt><dd>1</dd>",
		"<dt>Ахлагч</dt><dd>1</dd>",
		"<dt>Draft-д бэлэн</dt><dd>6</dd>",
		`<dt>Бүтэн баг</dt><dd>1 <span class="dim">+1 илүү</span></dd>`,
		`href="/admin/players.csv"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}

	unrated := body(t, ts.get(t, "/admin?rank=unrated", cookie))
	if !strings.Contains(unrated, "halfway") || strings.Contains(unrated, "ready0") || strings.Contains(unrated, "<span>@org</span>") {
		t.Error("unrated filter")
	}
	if page := body(t, ts.get(t, "/admin?rank=suspect", cookie)); !strings.Contains(page, "<span>@sus</span>") || strings.Contains(page, "ready0") {
		t.Error("suspect filter")
	}
	if page := body(t, ts.get(t, "/admin?rank=ready", cookie)); !strings.Contains(page, "ready5") || strings.Contains(page, "<span>@sus</span>") {
		t.Error("ready filter")
	}
}

func TestAdminExport(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	paid := time.Date(2026, 11, 10, 4, 30, 0, 0, time.UTC)
	ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "=HYPERLINK(1)", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(8), Captain: true,
		SteamURL: steamAt("https://steamcommunity.com/id/bat"), Abroad: true, Region: "Europe", PaidAt: &paid, RankNote: "FACEIT 9"})
	ts.addPlayer(t, models.Player{DiscordID: "2", DiscordUsername: "saraa", Status: rules.StatusPaid})
	ts.addPlayer(t, models.Player{DiscordID: "3", DiscordUsername: "notpaid", Status: rules.StatusEligible})

	res := ts.get(t, "/admin/players.csv", cookie)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	csv := body(t, res)
	lines := strings.Split(strings.TrimSpace(csv), "\n")
	if !strings.HasPrefix(csv, string(rune(0xFEFF))+"discord_username,") || len(lines) != 3 {
		t.Fatalf("csv:\n%s", csv)
	}
	if want := "'=HYPERLINK(1),1,completed,8,ok,yes,yes,FACEIT 9,https://steamcommunity.com/id/bat,Европ,2026-11-10 12:30"; strings.TrimSpace(lines[1]) != want {
		t.Errorf("row %q", lines[1])
	}
	if strings.Contains(csv, "notpaid") || !strings.Contains(lines[2], "saraa,2,paid,,,no,no,,,Монгол,") {
		t.Errorf("pool rows:\n%s", csv)
	}
}

func TestPlayersPool(t *testing.T) {
	ts := newTestServer(t)
	ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "lowlevel", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(3)})
	ts.addPlayer(t, models.Player{DiscordID: "2", DiscordUsername: "topdog", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(9), Captain: true,
		SteamURL: steamAt("https://steamcommunity.com/id/topdog"), Abroad: true, Region: rules.RegionOther, Country: "Герман"})
	ts.addPlayer(t, models.Player{DiscordID: "3", DiscordUsername: "shady", Status: rules.StatusCompleted, Review: rules.ReviewSuspect, Level: level(10)})
	ts.addPlayer(t, models.Player{DiscordID: "4", DiscordUsername: "halfway", Status: rules.StatusPaid, Review: rules.ReviewOK, Level: level(6)})
	me := ts.addPlayer(t, models.Player{DiscordID: "100", DiscordUsername: "me", Status: rules.StatusCompleted})

	page := body(t, ts.get(t, "/players"))
	if !strings.Contains(page, "<b>4</b> тоглогч") || strings.Contains(page, "halfway") {
		t.Fatal("only finished registrations count")
	}
	top, low, shady := strings.Index(page, "topdog"), strings.Index(page, "lowlevel"), strings.Index(page, "shady")
	if top < 0 || top > low || low > shady {
		t.Fatal("checked levels first, high to low")
	}
	if strings.Contains(page, `aria-label="Түвшин 10"`) || !strings.Contains(page, `aria-label="Түвшин 9"`) {
		t.Fatal("a suspect player's level must stay hidden")
	}
	// Steam profiles are linked on purpose (the owner asked for it); review results stay private.
	for _, private := range []string{"Сэжигтэй", "suspect"} {
		if strings.Contains(page, private) {
			t.Errorf("leaks %q", private)
		}
	}
	if !strings.Contains(page, "Герман") || !strings.Contains(page, `<span class="tag">Ахлагч</span>`) || strings.Contains(page, `tag me`) {
		t.Error("location, captain, no me tag for guests")
	}

	cookie, _ := ts.login(t, me)
	if page := body(t, ts.get(t, "/players", cookie)); !strings.Contains(page, `<b>me</b><small>@me</small></span></span><span class="tag me">Та</span>`) || !strings.Contains(page, "Миний бүртгэл") {
		t.Error("logged-in player should find themself")
	}
}

func TestRegisterShowsLevel(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted, SteamURL: steamAt("https://steamcommunity.com/id/bat"), Review: rules.ReviewSuspect, Level: level(6)})
	cookie, _ := ts.login(t, p)

	page := body(t, ts.get(t, "/register", cookie))
	if strings.Contains(page, `aria-label="Түвшин 6"`) || !strings.Contains(page, "draft-аас өмнө тогтооно") {
		t.Fatal("unchecked level shown")
	}

	ts.DB.Model(p).Updates(map[string]any{"review": rules.ReviewOK, "captain": true})
	page = body(t, ts.get(t, "/register", cookie))
	if !strings.Contains(page, `aria-label="Түвшин 6"`) || !strings.Contains(page, "Та багийн ахлагч") || !strings.Contains(page, `href="/players"`) {
		t.Fatal("checked level, captain and pool link")
	}
}

func TestHomeAfterClose(t *testing.T) {
	ts := newTestServer(t)
	ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusCompleted})
	ts.addPlayer(t, models.Player{DiscordID: "2", Status: rules.StatusCompleted})
	ts.addPlayer(t, models.Player{DiscordID: "3", Status: rules.StatusPaid})

	open := body(t, ts.get(t, "/"))
	for _, s := range []string{"<b>Бүртгэл нээлттэй</b> · <span>11.15, 23:59 хүртэл</span>", "Бүртгэл 11.15, 23:59 хүртэл нээлттэй.", `<time datetime="2026-11-16T00:00+08:00">11.15, 23:59</time>`, "<h2>Өрсөлдөхөд <em>бэлэн үү?</em></h2>", `href="/register" class="pill pill-line">Бүртгүүлэх`, `href="/register" class="pill">Бүртгүүлэх`, `href="/players">Тоглогчид`} {
		if !strings.Contains(open, s) {
			t.Errorf("index.html drifted from closedCopy: %q", s)
		}
	}

	ts.Now = func() time.Time { return rules.Close }
	page := body(t, ts.get(t, "/"))
	if !strings.Contains(page, `<p class="hero-reg"><b>Бүртгэл хаагдсан</b></p>`) || strings.Contains(page, "тоглогч бүртгүүлсэн") || strings.Contains(page, "нээлттэй") {
		t.Fatal("hero still open")
	}
	if strings.Contains(page, "Бүртгүүлэх<") || !strings.Contains(page, `href="/players" class="pill">Тоглогчид`) || !strings.Contains(page, `class="pill pill-line">Нэвтрэх`) || !strings.Contains(page, "Draft-д <em>бэлэн үү?</em>") {
		t.Fatal("guest buttons should lead to the pool")
	}

	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted}))
	if page := body(t, ts.get(t, "/", cookie)); !strings.Contains(page, `href="/register" class="pill">Миний бүртгэл`) {
		t.Fatal("a player keeps the link to their registration")
	}
}

func TestAdminLinksStatsSites(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusCompleted, SteamURL: steamAt("https://steamcommunity.com/profiles/76561198000000001")})
	ts.addPlayer(t, models.Player{DiscordID: "2", Status: rules.StatusCompleted, SteamURL: steamAt("https://steamcommunity.com/id/vanity")})

	page := body(t, ts.get(t, "/admin", cookie))
	if !strings.Contains(page, `href="https://csstats.gg/player/76561198000000001"`) || !strings.Contains(page, `href="https://leetify.com/app/profile/76561198000000001"`) {
		t.Fatal("stats links for a /profiles/ URL")
	}
	if strings.Contains(page, "csstats.gg/player/vanity") || !strings.Contains(page, `href="https://steamcommunity.com/id/vanity"`) {
		t.Fatal("a vanity URL only links Steam")
	}
}

func TestProfilesShowOnBoards(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "bat_01", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(7), SteamName: "BaT", SteamAvatar: "https://avatars.steamstatic.com/a_medium.jpg"})
	other := ts.addPlayer(t, models.Player{DiscordID: "2", DiscordUsername: "dorj", Status: rules.StatusPaid})
	ts.addPlayer(t, models.Player{DiscordID: "3", DiscordUsername: "unpaid", Status: rules.StatusEligible})
	gone := ts.addPlayer(t, models.Player{DiscordID: "4", DiscordUsername: "gone", Status: rules.StatusPaid, DiscordName: "Old", DiscordAvatar: "old.png"})
	ts.discord.profiles = map[string][2]string{"1": {"Бат-Эрдэнэ", "https://cdn.discordapp.com/avatars/1/x.png?size=64"}, "2": {"Dorj", ""}, "3": {"Unpaid", "u.png"}}
	profilePause = 0
	ts.RefreshProfiles()

	var got models.Player
	ts.DB.First(&got, p.ID)
	if got.DiscordName != "Бат-Эрдэнэ" || got.DiscordAvatar == "" || got.DiscordCheckedAt == nil {
		t.Fatalf("profile %+v", got)
	}
	var unpaid models.Player
	ts.DB.Where("discord_id = ?", "3").First(&unpaid)
	if unpaid.DiscordName != "Unpaid" || unpaid.DiscordAvatar != "u.png" {
		t.Fatalf("unpaid player not refreshed %+v", unpaid)
	}
	// An account Discord no longer has keeps what we had.
	var kept models.Player
	ts.DB.First(&kept, gone.ID)
	if kept.DiscordName != "Old" || kept.DiscordAvatar != "old.png" || kept.DiscordCheckedAt != nil {
		t.Fatalf("lost account %+v", kept)
	}
	var paid models.Player
	ts.DB.First(&paid, other.ID)
	if paid.DiscordName != "Dorj" {
		t.Fatalf("paid player %+v", paid)
	}

	page := body(t, ts.get(t, "/players"))
	// The Discord name leads, the Discord username and Steam name follow, and the Discord avatar wins over Steam's.
	if !strings.Contains(page, "<b>Бат-Эрдэнэ</b>") || !strings.Contains(page, "@bat_01 · Steam: BaT") || !strings.Contains(page, "avatars/1/x.png") || strings.Contains(page, "a_medium.jpg") {
		t.Fatal("players page")
	}
	// The organizer's table shows the Discord avatar and name too, and the initial for someone without one.
	cookie, _ := ts.organizer(t)
	admin := body(t, ts.get(t, "/admin", cookie))
	if !strings.Contains(admin, `<img class="ava" src="https://cdn.discordapp.com/avatars/1/x.png?size=64"`) || !strings.Contains(admin, "<b>Бат-Эрдэнэ</b><span>@bat_01</span>") || !strings.Contains(admin, `<span class="ava none" aria-hidden="true">D</span>`) {
		t.Fatal("admin table lacks Discord avatars and names")
	}
	// Dorj has no Discord avatar of his own, so nothing shows for him but his initial.
	if memberName(nil, nil, "u") != "u" || memberName(nil, strPtr(" G "), "u") != "G" || shownAvatar("", "steam.jpg", "1") != "steam.jpg" || shownAvatar("d.png", "steam.jpg", "1") != "d.png" {
		t.Fatal("name and avatar order")
	}
	if initial("_bat") != "B" || initial("") != "?" {
		t.Fatal("initial")
	}
}

func strPtr(s string) *string { return &s }

func TestDiscordProfileFallsBackToUser(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bot bot" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/guilds/g/members/1":
			fmt.Fprint(w, `{"avatar":"srv","user":{"id":"1","username":"in","global_name":"Inside","avatar":"acc"}}`)
		case "/users/2":
			fmt.Fprint(w, `{"id":"2","username":"left","global_name":null,"avatar":"acc2"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	old := discordAPI
	discordAPI = api.URL
	defer func() { discordAPI = old }()
	d := NewDiscordClient("", "", "g", "", "bot")

	if name, avatar, err := d.Profile("1"); err != nil || name != "Inside" || avatar != "https://cdn.discordapp.com/guilds/g/users/1/avatars/srv.png?size=64" {
		t.Fatalf("member: %q %q %v", name, avatar, err)
	}
	// Someone who left the server is still read, as a plain user.
	if name, avatar, err := d.Profile("2"); err != nil || name != "left" || avatar != "https://cdn.discordapp.com/avatars/2/acc2.png?size=64" {
		t.Fatalf("left the server: %q %q %v", name, avatar, err)
	}
	if _, _, err := d.Profile("3"); !errors.Is(err, errNotMember) {
		t.Fatalf("unknown user: %v", err)
	}
}

func TestFaceitLookupAndLinks(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" || r.URL.Query().Get("game") != "cs2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Query().Get("game_player_id") {
		case "76561198000000001":
			fmt.Fprint(w, `{"nickname":"S1CK"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	faceitAPI, profilePause = api.URL, 0

	ts := newTestServer(t)
	ts.FaceitKey = "key"
	found := ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "a", Status: rules.StatusCompleted, Review: rules.ReviewOK, Level: level(9), SteamID: "76561198000000001", SteamURL: steamAt("https://steamcommunity.com/profiles/76561198000000001")})
	none := ts.addPlayer(t, models.Player{DiscordID: "2", DiscordUsername: "b", Status: rules.StatusCompleted, SteamID: "76561198000000002"})
	ts.RefreshProfiles()

	var got, missing models.Player
	ts.DB.First(&got, found.ID)
	ts.DB.First(&missing, none.ID)
	if got.FaceitNick != "S1CK" || missing.FaceitNick != "" || missing.FaceitCheckedAt == nil {
		t.Fatalf("lookups %q %q %v", got.FaceitNick, missing.FaceitNick, missing.FaceitCheckedAt)
	}
	page := body(t, ts.get(t, "/players"))
	if !strings.Contains(page, "https://www.faceit.com/en/players/S1CK") || !strings.Contains(page, "steamcommunity.com/profiles/76561198000000001") {
		t.Fatal("profile links missing")
	}

	// An organizer can set the nickname by hand; a bad one is refused, and a rank form without the field keeps it.
	cookie, csrf := ts.organizer(t)
	if res := ts.post(t, fmt.Sprintf("/admin/players/%d/rank", none.ID), url.Values{"csrf": {csrf}, "faceit": {"bad/nick"}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("bad nickname: %d", res.StatusCode)
	}
	ts.post(t, fmt.Sprintf("/admin/players/%d/rank", none.ID), url.Values{"csrf": {csrf}, "faceit": {" b_faceit "}}, cookie)
	ts.post(t, fmt.Sprintf("/admin/players/%d/rank", none.ID), url.Values{"csrf": {csrf}, "level": {"4"}}, cookie)
	missing = models.Player{}
	ts.DB.First(&missing, none.ID)
	if missing.FaceitNick != "b_faceit" {
		t.Fatalf("hand-set nickname %q", missing.FaceitNick)
	}
}

// Before the cup, the hero counts down to its first match and leads to the bracket, for guests and players.
func TestHomeHeroCountsDownToCup(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Close }
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted}))
	for _, page := range []string{body(t, ts.get(t, "/")), body(t, ts.get(t, "/", cookie))} {
		for _, want := range []string{"Тэмцээн хүртэл · 11.21, 10:00", "2026-11-21T10:00:00+08:00", `href="/bracket" class="pill">Bracket`} {
			if !strings.Contains(page, want) {
				t.Errorf("hero lacks %q", want)
			}
		}
		if strings.Contains(page, "Draft хүртэл") {
			t.Error("hero still counts down to the draft")
		}
	}
}
