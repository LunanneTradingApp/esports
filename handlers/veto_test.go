package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"

	"gorm.io/gorm"
)

// vetoCup is a two-team cup whose final is best of bo, with a live token; it returns the final, the token,
// the organizer's cookie and CSRF token.
func vetoCup(t *testing.T, bo string) (*testServer, matchView, string, *http.Cookie, string) {
	t.Helper()
	ts := newTestServer(t)
	m, token, cookie := ts.matchzyCup(t, bo)
	var session models.Session
	if err := ts.DB.Where("token_hash = ?", hashToken(cookie.Value)).First(&session).Error; err != nil {
		t.Fatal(err)
	}
	return ts, m, token, cookie, session.CSRFToken
}

// vetoOf is the match's veto as the site reads it now.
func (ts *testServer) vetoOf(t *testing.T, id uint) *vetoView {
	t.Helper()
	b := ts.bracketState(t)
	m := b.findMatch(id)
	var v *vetoView
	if err := ts.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		v, err = ts.loadVeto(tx, m)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return v
}

// move makes one veto step for side as a captain would.
func (ts *testServer) move(t *testing.T, id uint, side, n int, choice string) error {
	t.Helper()
	b := ts.bracketState(t)
	m := b.findMatch(id)
	return ts.DB.Transaction(func(tx *gorm.DB) error {
		if _, err := ts.loadVeto(tx, m); err != nil {
			return err
		}
		return ts.vetoMove(tx, m, side, n, choice, "captain")
	})
}

type vetoMv struct {
	side   int
	choice string
}

func (ts *testServer) moves(t *testing.T, id uint, from int, mv ...vetoMv) {
	t.Helper()
	for i, x := range mv {
		if err := ts.move(t, id, x.side, from+i, x.choice); err != nil {
			t.Fatalf("step %d %v: %v", from+i, x, err)
		}
	}
}

// bo1Bans is a whole best-of-one veto in the test cup, where team 1 is the higher seed: team 1 starts (team A), then
// A bans one map, B two, A two and B one.
var bo1Bans = []vetoMv{{1, "first"}, {1, "de_ancient"}, {2, "de_anubis"}, {2, "de_cache"}, {1, "de_dust2"}, {1, "de_inferno"}, {2, "de_mirage"}}

func TestVetoBestOfOneCore(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	v := ts.vetoOf(t, m.ID)
	if v == nil || v.Done || v.Turn == nil || *v.Turn != (vetoTurn{1, "order"}) || len(v.Left) != 7 {
		t.Fatalf("fresh veto %+v", v)
	}
	ts.moves(t, m.ID, 0, bo1Bans...)
	v = ts.vetoOf(t, m.ID)
	if !v.Done || v.Turn != nil || !slices.Equal(v.Left, []string{"de_nuke"}) {
		t.Fatalf("done veto %+v", v)
	}
	maps, sides := v.MatchZy()
	if !slices.Equal(maps, []string{"de_nuke"}) || !slices.Equal(sides, []string{"knife"}) {
		t.Fatalf("matchzy %v %v", maps, sides)
	}
}

func TestVetoBestOfThreeCore(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	ts.moves(t, m.ID, 0, vetoMv{1, "first"}, vetoMv{1, "de_ancient"}, vetoMv{2, "de_anubis"}, vetoMv{1, "de_mirage"}, vetoMv{2, "ct"},
		vetoMv{2, "de_nuke"}, vetoMv{1, "t"}, vetoMv{1, "de_cache"}, vetoMv{2, "de_dust2"})
	v := ts.vetoOf(t, m.ID)
	maps, sides := v.MatchZy()
	if !v.Done || !slices.Equal(maps, []string{"de_mirage", "de_nuke", "de_inferno"}) || !slices.Equal(sides, []string{"team2_ct", "team1_t", "knife"}) {
		t.Fatalf("bo3 %+v: %v %v", v, maps, sides)
	}
	if s := v.Steps[4]; s.Action != "side" || s.Map != "de_mirage" || s.Choice != "ct" || s.Side != 2 {
		t.Fatalf("side step %+v", s)
	}
}

func TestVetoMoveRefused(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	ts.moves(t, m.ID, 0, vetoMv{1, "first"})
	if err := ts.move(t, m.ID, 2, 1, "de_ancient"); !errors.Is(err, errNotYourTurn) {
		t.Fatalf("wrong side: %v", err)
	}
	if err := ts.move(t, m.ID, 1, 2, "de_ancient"); !errors.Is(err, errConflict) {
		t.Fatalf("future step: %v", err)
	}
	for _, bad := range []string{"de_train", "ct", "first", ""} {
		if err := ts.move(t, m.ID, 1, 1, bad); !errors.Is(err, errConflict) {
			t.Fatalf("ban %q: %v", bad, err)
		}
	}
	ts.moves(t, m.ID, 1, vetoMv{1, "de_ancient"})
	if err := ts.move(t, m.ID, 1, 1, "de_anubis"); !errors.Is(err, errConflict) {
		t.Fatalf("repeated step: %v", err)
	}
	if err := ts.move(t, m.ID, 2, 2, "de_ancient"); !errors.Is(err, errConflict) {
		t.Fatalf("used map: %v", err)
	}
	ts.moves(t, m.ID, 2, vetoMv{2, "de_anubis"}, vetoMv{1, "de_mirage"})
	if err := ts.move(t, m.ID, 2, 4, "de_nuke"); !errors.Is(err, errConflict) {
		t.Fatalf("map on a side step: %v", err)
	}
	var n int64
	ts.DB.Model(&models.VetoStep{}).Where("match_id = ?", m.ID).Count(&n)
	if n != 4 {
		t.Fatalf("steps %d", n)
	}
}

func TestVetoDeadline(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	now := ts.Now()
	at := now.Add(15 * time.Minute)
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", at)
	v := ts.vetoOf(t, m.ID)
	if v.Deadline == nil || !v.Deadline.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("deadline %v", v.Deadline)
	}
	ts.moves(t, m.ID, 0, bo1Bans[0])
	ts.Now = func() time.Time { return now.Add(11 * time.Minute) }
	v = ts.vetoOf(t, m.ID)
	if !v.Done || len(v.Steps) != 7 || v.Steps[0].By != "captain" {
		t.Fatalf("after deadline %+v", v)
	}
	// Random picks the first map left each time, in the EPT order with team 1 as A.
	want := []string{"de_ancient", "de_anubis", "de_cache", "de_dust2", "de_inferno", "de_mirage"}
	sides := []int{1, 2, 2, 1, 1, 2}
	for i, s := range v.Steps[1:] {
		if s.By != "random" || s.Map != want[i] || s.Side != sides[i] {
			t.Fatalf("random step %d %+v", i+1, s)
		}
	}

	// A start long after the veto opened: ten minutes before it.
	ts2, m2, _, _, _ := vetoCup(t, "1")
	at2 := ts2.Now().Add(time.Hour)
	ts2.DB.Model(&models.Match{}).Where("id = ?", m2.ID).Update("scheduled_at", at2)
	if v := ts2.vetoOf(t, m2.ID); v.Deadline == nil || !v.Deadline.Equal(at2.Add(-10*time.Minute)) {
		t.Fatalf("deadline %v", v.Deadline)
	}

	// No start time: no deadline, nothing random.
	ts3, m3, _, _, _ := vetoCup(t, "1")
	ts3.vetoOf(t, m3.ID)
	start := ts3.Now()
	ts3.Now = func() time.Time { return start.Add(24 * time.Hour) }
	if v := ts3.vetoOf(t, m3.ID); v.Deadline != nil || len(v.Steps) != 0 {
		t.Fatalf("no start time %+v", v)
	}
}

func TestVetoTeamsChanged(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans[:2]...)
	start := ts.Now()
	ts.Now = func() time.Time { return start.Add(time.Minute) }
	// The sides swap: the steps were made for another pairing.
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Updates(map[string]any{"team1_id": m.Team2.ID, "team2_id": m.Team1.ID})
	v := ts.vetoOf(t, m.ID)
	if v == nil || len(v.Steps) != 0 || v.N != 0 {
		t.Fatalf("new teams %+v", v)
	}
	var row models.MatchVeto
	ts.DB.Where("match_id = ?", m.ID).First(&row)
	if row.Team1ID != m.Team2.ID || !row.OpenedAt.Equal(start.Add(time.Minute)) {
		t.Fatalf("row %+v", row)
	}
}

func TestVetoNotForEveryMatch(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("best_of", 5)
	if v := ts.vetoOf(t, m.ID); v != nil {
		t.Fatalf("bo5 %+v", v)
	}
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Updates(map[string]any{"best_of": 1, "team2_id": nil})
	if v := ts.vetoOf(t, m.ID); v != nil {
		t.Fatalf("one team %+v", v)
	}
}

// The live site leaves Server.Random nil: random steps still work.
func TestVetoRandomWithoutTestSource(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	ts.Random = nil
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", ts.Now())
	ts.vetoOf(t, m.ID)
	start := ts.Now()
	ts.Now = func() time.Time { return start.Add(11 * time.Minute) }
	if v := ts.vetoOf(t, m.ID); !v.Done || len(v.Steps) != 9 {
		t.Fatalf("random veto %+v", v)
	}
}

// mzConfig is the parts of the MatchZy config the veto changes.
type mzConfig struct {
	NumMaps  int      `json:"num_maps"`
	Maplist  []string `json:"maplist"`
	SkipVeto bool     `json:"skip_veto"`
	MapSides []string `json:"map_sides"`
}

func (ts *testServer) config(t *testing.T, id uint, token string) mzConfig {
	t.Helper()
	res := ts.bearer(t, http.MethodGet, fmt.Sprintf("/api/matchzy/match/%d", id), token, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("config: %d", res.StatusCode)
	}
	var cfg mzConfig
	if err := json.Unmarshal([]byte(body(t, res)), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestVetoConfigFinished(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	cfg := ts.config(t, m.ID, token)
	if !cfg.SkipVeto || cfg.NumMaps != 1 || !slices.Equal(cfg.Maplist, []string{"de_nuke"}) || !slices.Equal(cfg.MapSides, []string{"knife"}) {
		t.Fatalf("config %+v", cfg)
	}
	if v := ts.vetoOf(t, m.ID); !v.Locked || !v.Served {
		t.Fatalf("not locked %+v", v)
	}
	if again := ts.config(t, m.ID, token); !slices.Equal(again.Maplist, cfg.Maplist) || !again.SkipVeto {
		t.Fatalf("second load %+v", again)
	}
}

func TestVetoConfigUnfinished(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans[0])
	cfg := ts.config(t, m.ID, token)
	if cfg.SkipVeto || !slices.Equal(cfg.Maplist, mapPool) || cfg.MapSides != nil {
		t.Fatalf("config %+v", cfg)
	}
	if err := ts.move(t, m.ID, 2, 1, "de_anubis"); !errors.Is(err, errConflict) {
		t.Fatalf("move after load: %v", err)
	}
}

func TestVetoClearUnlocks(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	if res := ts.result(t, cookie, csrf, m.ID, url.Values{"map1": {"Nuke"}, "a1": {"13"}, "b1": {"7"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("result: %d", res.StatusCode)
	}
	if res := ts.post(t, fmt.Sprintf("/admin/matches/%d/clear", m.ID), url.Values{"csrf": {csrf}, "note": {"replay"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("clear: %d", res.StatusCode)
	}
	if v := ts.vetoOf(t, m.ID); v.Locked || len(v.Steps) != 7 {
		t.Fatalf("after clear %+v", v)
	}
}

func TestVetoBracketVersion(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	before, err := ts.liveBracket()
	if err != nil {
		t.Fatal(err)
	}
	if v := before.findMatch(m.ID).Veto; v == nil || v.N != 0 {
		t.Fatalf("bracket veto %+v", v)
	}
	ts.moves(t, m.ID, 0, bo1Bans[0])
	after, err := ts.liveBracket()
	if err != nil {
		t.Fatal(err)
	}
	if before.Version == after.Version || after.findMatch(m.ID).Veto.N != 1 {
		t.Fatalf("version %q → %q", before.Version, after.Version)
	}
}

// captain logs in the captain of the match's team on side 1 or 2.
func (ts *testServer) captain(t *testing.T, m matchView, side int) (*models.Player, *http.Cookie, string) {
	t.Helper()
	id := m.Team1.ID
	if side == 2 {
		id = m.Team2.ID
	}
	var team models.Team
	var p models.Player
	if err := ts.DB.First(&team, id).Error; err != nil {
		t.Fatal(err)
	}
	if err := ts.DB.First(&p, team.CaptainPlayerID).Error; err != nil {
		t.Fatal(err)
	}
	cookie, csrf := ts.login(t, &p)
	return &p, cookie, csrf
}

func (ts *testServer) ban(t *testing.T, id uint, cookie *http.Cookie, csrf string, n int, choice string) *http.Response {
	t.Helper()
	return ts.post(t, fmt.Sprintf("/matches/%d/veto", id), url.Values{"csrf": {csrf}, "n": {fmt.Sprint(n)}, "choice": {choice}}, cookie)
}

func TestVetoCaptainPost(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	c1, cookie1, csrf1 := ts.captain(t, m, 1)
	_, cookie2, csrf2 := ts.captain(t, m, 2)
	ts.moves(t, m.ID, 0, bo1Bans[0]) // the higher seed's order choice: team 1 starts
	if res := ts.ban(t, m.ID, cookie2, csrf2, 1, "de_ancient"); res.StatusCode != http.StatusForbidden || !strings.Contains(body(t, res), "ээлж") {
		t.Fatalf("team 2 on team 1's turn: %d", res.StatusCode)
	}
	var member models.TeamMember
	ts.DB.Where("team_id = ? AND player_id <> ?", m.Team1.ID, c1.ID).First(&member)
	var mate models.Player
	ts.DB.First(&mate, member.PlayerID)
	mateCookie, mateCSRF := ts.login(t, &mate)
	if res := ts.ban(t, m.ID, mateCookie, mateCSRF, 1, "de_ancient"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("teammate: %d", res.StatusCode)
	}
	if res := ts.ban(t, m.ID, nil, "", 1, "de_ancient"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("logged out: %d", res.StatusCode)
	}
	if res := ts.ban(t, m.ID, cookie1, "wrong", 1, "de_ancient"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("bad csrf: %d", res.StatusCode)
	}
	res := ts.ban(t, m.ID, cookie1, csrf1, 1, "de_ancient")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != fmt.Sprintf("/matches/%d", m.ID) {
		t.Fatalf("ban: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if v := ts.vetoOf(t, m.ID); len(v.Steps) != 2 || v.Steps[1].By != c1.DiscordID {
		t.Fatalf("steps %+v", v.Steps)
	}
	// A double click: the second post finds the step made and goes back to the page, which shows it.
	if res := ts.ban(t, m.ID, cookie1, csrf1, 1, "de_anubis"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != fmt.Sprintf("/matches/%d", m.ID) {
		t.Fatalf("stale step: %d", res.StatusCode)
	}
	if v := ts.vetoOf(t, m.ID); len(v.Steps) != 2 || v.Steps[1].Map != "de_ancient" {
		t.Fatalf("stale step changed the veto %+v", v.Steps)
	}
}

func TestVetoMatchPage(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	_, cookie1, _ := ts.captain(t, m, 1)
	_, cookie2, _ := ts.captain(t, m, 2)
	path := fmt.Sprintf("/matches/%d", m.ID)
	page := body(t, ts.get(t, path, cookie1))
	if strings.Count(page, `name="choice"`) != 2 || !strings.Contains(page, `name="n" value="0"`) { // the higher seed's order choice
		t.Fatalf("captain on turn sees no buttons:\n%s", page)
	}
	page = body(t, ts.get(t, path, cookie2))
	if strings.Contains(page, `name="choice"`) || !strings.Contains(page, "ээлж") {
		t.Fatal("other captain sees buttons")
	}
	ts.moves(t, m.ID, 0, bo1Bans...)
	page = body(t, ts.get(t, path))
	if strings.Contains(page, `name="choice"`) || !strings.Contains(page, "Nuke") || !strings.Contains(page, "Knife") || !strings.Contains(page, "Ancient") {
		t.Fatalf("finished veto page:\n%s", page)
	}
}

func TestVetoBoardVersion(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	page, err := ts.loadMatchPage(m.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	board := fmt.Sprintf("/matches/%d/board?v=%s", m.ID, url.QueryEscape(page.Version))
	if res := ts.get(t, board); res.StatusCode != http.StatusNoContent {
		t.Fatalf("unchanged: %d", res.StatusCode)
	}
	ts.moves(t, m.ID, 0, bo1Bans[0])
	if res := ts.get(t, board); res.StatusCode != http.StatusOK {
		t.Fatalf("after a ban: %d", res.StatusCode)
	}
}

func TestVetoAdminActs(t *testing.T) {
	ts, m, _, cookie, csrf := vetoCup(t, "1")
	path := fmt.Sprintf("/admin/matches/%d/veto", m.ID)
	// The higher seed's order choice, then team A's ban.
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "n": {"0"}, "choice": {"first"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer order step: %d", res.StatusCode)
	}
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "n": {"1"}, "choice": {"de_ancient"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer step: %d", res.StatusCode)
	}
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "n": {"1"}, "choice": {"de_anubis"}}, cookie); res.StatusCode != http.StatusConflict || !strings.Contains(body(t, res), "Veto өөрчлөгдсөн") {
		t.Fatalf("stale organizer step: %d", res.StatusCode)
	}
	if v := ts.vetoOf(t, m.ID); len(v.Steps) != 2 || v.Steps[1].Side != 1 || v.Steps[1].By != "900" {
		t.Fatalf("steps %+v", v.Steps)
	}
	// Team 2's turn now (team B): the organizer acts for team 2.
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "n": {"2"}, "choice": {"de_anubis"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second organizer step: %d", res.StatusCode)
	}
	if v := ts.vetoOf(t, m.ID); v.Steps[2].Side != 2 {
		t.Fatalf("steps %+v", v.Steps)
	}
}

func TestVetoAdminRestart(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	ts.config(t, m.ID, token)
	path := fmt.Sprintf("/admin/matches/%d/veto/reset", m.ID)
	if res := ts.post(t, path, url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("restart without a note: %d", res.StatusCode)
	}
	if v := ts.vetoOf(t, m.ID); len(v.Steps) != 7 {
		t.Fatalf("steps gone without a note: %d", len(v.Steps))
	}
	start := ts.Now()
	ts.Now = func() time.Time { return start.Add(time.Hour) }
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "note": {"captain asked"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("restart: %d", res.StatusCode)
	}
	v := ts.vetoOf(t, m.ID)
	var row models.MatchVeto
	ts.DB.Where("match_id = ?", m.ID).First(&row)
	if len(v.Steps) != 0 || v.Locked || !row.OpenedAt.Equal(start.Add(time.Hour)) {
		t.Fatalf("after restart %+v %+v", v, row)
	}
}

func TestVetoAdminPage(t *testing.T) {
	ts, m, _, cookie, _ := vetoCup(t, "1")
	page := body(t, ts.get(t, "/admin/bracket", cookie))
	if !strings.Contains(page, "Veto дуусаагүй") || !strings.Contains(page, fmt.Sprintf(`action="/admin/matches/%d/veto"`, m.ID)) {
		t.Fatalf("admin page without veto state:\n%s", page[strings.Index(page, `id="live"`):][:2000])
	}
	if pub := body(t, ts.get(t, "/bracket")); !strings.Contains(pub, fmt.Sprintf(`class="veto-tag" href="/matches/%d"`, m.ID)) {
		t.Fatal("public card has no veto link")
	}
	ts.moves(t, m.ID, 0, bo1Bans...)
	page = body(t, ts.get(t, "/admin/bracket", cookie))
	if !strings.Contains(page, "Veto дууссан") || !strings.Contains(page, "Nuke") || strings.Contains(page, "Veto дуусаагүй") {
		t.Fatal("admin page without the finished veto")
	}
	// The public card names the map the veto left.
	if pub := body(t, ts.get(t, "/bracket")); !strings.Contains(pub, `class="veto-tag done"`) || !strings.Contains(pub, ">Nuke</a>") {
		t.Fatal("public card without the finished veto's map")
	}
}

// Loaded on the server unfinished, MatchZy runs its own veto from the full pool: the page no longer shows the
// web steps, which count for nothing.
func TestVetoPageAfterUnfinishedLoad(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans[:2]...)
	ts.config(t, m.ID, token)
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID))); strings.Contains(page, `class="veto webveto"`) {
		t.Fatal("web veto shown after the server took over")
	}
}

// A match decided without a veto (a forfeit) shows no empty veto section.
func TestVetoPageDoneWithoutVeto(t *testing.T) {
	ts, m, _, cookie, csrf := vetoCup(t, "1")
	if res := ts.result(t, cookie, csrf, m.ID, url.Values{"forfeit": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("forfeit: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID))); strings.Contains(page, `class="veto webveto"`) {
		t.Fatal("empty veto section on a forfeit")
	}
}

// The stream overlay keeps its fixed frame for the scoreboard.
func TestVetoNotOnOverlay(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans...)
	// Finished, the veto shows as the series' maps and a short list.
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d?obs=1", m.ID))); strings.Contains(page, `class="veto webveto"`) || strings.Contains(page, `class="series"`) {
		t.Fatal("web veto on the overlay")
	}
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID))); !strings.Contains(page, `class="series"`) {
		t.Fatal("finished veto missing from the page")
	}
}

// A replay of a match whose veto was played in game keeps the in-game veto: clearing the result must not
// unlock a half-made web veto that the deadline would then finish at random.
func TestVetoClearKeepsUnfinishedLocked(t *testing.T) {
	ts, m, token, cookie, csrf := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans[:2]...)
	ts.config(t, m.ID, token)
	ts.result(t, cookie, csrf, m.ID, url.Values{"map1": {"Mirage"}, "a1": {"13"}, "b1": {"7"}})
	if res := ts.post(t, fmt.Sprintf("/admin/matches/%d/clear", m.ID), url.Values{"csrf": {csrf}, "note": {"replay"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("clear: %d", res.StatusCode)
	}
	if v := ts.vetoOf(t, m.ID); !v.Locked {
		t.Fatalf("unfinished veto unlocked by a clear %+v", v)
	}
	if cfg := ts.config(t, m.ID, token); cfg.SkipVeto {
		t.Fatalf("replay config %+v", cfg)
	}
}

// The veto board's cards: every pool map in pool order with what happened to it.
func TestVetoCards(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	ts.moves(t, m.ID, 0, vetoMv{1, "first"}, vetoMv{1, "de_ancient"}, vetoMv{2, "de_anubis"}, vetoMv{1, "de_mirage"}, vetoMv{2, "ct"})
	cards := ts.vetoOf(t, m.ID).Cards()
	if len(cards) != 7 || cards[0].Map != "de_ancient" || cards[6].Map != "de_nuke" {
		t.Fatalf("cards %+v", cards)
	}
	by := map[string]vetoCard{}
	for _, c := range cards {
		by[c.Map] = c
	}
	if c := by["de_ancient"]; c.State != "ban" || c.Side != 1 || c.N != 1 {
		t.Fatalf("ancient %+v", c)
	}
	if c := by["de_mirage"]; c.State != "pick" || c.Side != 1 || c.N != 3 || c.SideBy != 2 || c.SideChoice != "ct" {
		t.Fatalf("mirage %+v", c)
	}
	if c := by["de_nuke"]; c.State != "open" {
		t.Fatalf("nuke %+v", c)
	}
	if v := ts.vetoOf(t, m.ID); v.LastAction() != "side" {
		t.Fatalf("last action %q", v.LastAction())
	}
	if v := (&vetoView{}); v.LastAction() != "" {
		t.Fatal("last action of an empty veto")
	}
	// The latest step (the side on Mirage) marks its card, which the board flashes once.
	for _, c := range cards {
		if c.New != (c.Map == "de_mirage") {
			t.Fatalf("new mark %+v", c)
		}
	}
	ts.moves(t, m.ID, 5, vetoMv{2, "de_nuke"}, vetoMv{1, "t"}, vetoMv{1, "de_cache"}, vetoMv{2, "de_dust2"})
	for _, c := range ts.vetoOf(t, m.ID).Cards() {
		if c.Map == "de_inferno" && c.State != "decider" {
			t.Fatalf("decider %+v", c)
		}
	}
}

// The time left on the veto, as the page shows it before its clock script ticks.
func TestVetoRemain(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	now := ts.Now()
	for _, c := range []struct {
		in   time.Duration
		want string
	}{{12*time.Minute + 5*time.Second, "12:05"}, {2*time.Hour + 3*time.Minute + 4*time.Second, "2:03:04"}, {27 * time.Hour, "1 өдөр 3 цаг"}} {
		ts.Now = func() time.Time { return now }
		ts.DB.Model(&models.MatchVeto{}).Where("match_id = ?", m.ID).Delete(&models.MatchVeto{})
		ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", now.Add(c.in+vetoGrace))
		if got := ts.vetoOf(t, m.ID).Remain(); got != c.want {
			t.Fatalf("%v: %q, want %q", c.in, got, c.want)
		}
	}
}

// The config turns GOTV on, which demos need, and lets the other team end a technical pause after 10 minutes.
func TestMatchzyConfigCvars(t *testing.T) {
	ts, m, token, _, _ := vetoCup(t, "1")
	res := ts.bearer(t, http.MethodGet, fmt.Sprintf("/api/matchzy/match/%d", m.ID), token, "")
	var cfg struct {
		Cvars map[string]string `json:"cvars"`
	}
	if err := json.Unmarshal([]byte(body(t, res)), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Cvars["tv_enable"] != "1" || cfg.Cvars["matchzy_tech_pause_time"] != "600" || cfg.Cvars["matchzy_demo_recording_enabled"] != "true" {
		t.Fatalf("cvars %v", cfg.Cvars)
	}
}

// Round 1 and the second chance are numbered #1… like other brackets, not 1·1, which reads like a map score.
func TestMatchNumbers(t *testing.T) {
	ts, _, _, _, _ := vetoCup(t, "1")
	b := ts.bracketState(t)
	for _, m := range b.Opening {
		if !strings.HasPrefix(m.Code, "#") {
			t.Fatalf("opening code %q", m.Code)
		}
	}
	// The whole card opens the match.
	page := body(t, ts.get(t, "/bracket"))
	if m := b.Playoff[0].Matches[0]; !strings.Contains(page, fmt.Sprintf(`<a class="m-link" href="/matches/%d"`, m.ID)) {
		t.Fatal("card is not a link to its match")
	}
}

// An organizer can make the step on the match page itself, for the team whose turn it is.
func TestVetoOrganizerOnMatchPage(t *testing.T) {
	ts, m, _, cookie, csrf := vetoCup(t, "1")
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID), cookie))
	if strings.Count(page, `name="choice"`) != 2 || !strings.Contains(page, "өмнөөс") {
		t.Fatal("organizer sees no order buttons")
	}
	if res := ts.ban(t, m.ID, cookie, csrf, 0, "first"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer order: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID), cookie)); strings.Count(page, `name="choice"`) != 7 {
		t.Fatal("organizer sees no ban buttons")
	}
	if res := ts.ban(t, m.ID, cookie, csrf, 1, "de_ancient"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer ban: %d", res.StatusCode)
	}
	if res := ts.ban(t, m.ID, cookie, csrf, 2, "de_anubis"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("organizer ban for team 2: %d", res.StatusCode)
	}
	v := ts.vetoOf(t, m.ID)
	if len(v.Steps) != 3 || v.Steps[1].Side != 1 || v.Steps[2].Side != 2 || v.Steps[1].By != "900" {
		t.Fatalf("steps %+v", v.Steps)
	}
}
