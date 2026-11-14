package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

const (
	publicID  = "76561198000000001"
	privateID = "76561198000000002"
)

// fakeSteamAPI answers like the Steam Web API for one public and one private (custom URL) account.
func fakeSteamAPI(t *testing.T, ownedGames string) {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "k" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		id := r.URL.Query().Get("steamid")
		var reply string
		switch r.URL.Path {
		case "/ISteamUser/ResolveVanityURL/v1/":
			reply = `{"response":{"success":1,"steamid":"` + privateID + `"}}`
			if r.URL.Query().Get("vanityurl") != "hidden" {
				reply = `{"response":{"success":42}}`
			}
		case "/ISteamUser/GetPlayerSummaries/v2/":
			reply = `{"response":{"players":[
				{"steamid":"` + publicID + `","personaname":"bat","avatarmedium":"https://avatars.test/a.jpg","communityvisibilitystate":3,"timecreated":1420070400,"loccountrycode":"MN"},
				{"steamid":"` + privateID + `","personaname":"ghost","communityvisibilitystate":1}]}}`
		case "/ISteamUser/GetPlayerBans/v1/":
			reply = `{"players":[
				{"SteamId":"` + publicID + `","CommunityBanned":false,"NumberOfVACBans":1,"DaysSinceLastBan":120,"NumberOfGameBans":0,"EconomyBan":"none"},
				{"SteamId":"` + privateID + `","CommunityBanned":false,"NumberOfVACBans":0,"DaysSinceLastBan":0,"NumberOfGameBans":0,"EconomyBan":"none"}]}`
		case "/IPlayerService/GetOwnedGames/v1/":
			reply = `{"response":{}}`
			if id == publicID {
				reply = ownedGames
			}
		case "/IPlayerService/GetSteamLevel/v1/":
			reply = `{"response":{}}`
			if id == publicID {
				reply = `{"response":{"player_level":12}}`
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte(reply))
	}))
	t.Cleanup(fake.Close)
	oldAPI, oldPause := steamAPI, steamPause
	steamAPI, steamPause = fake.URL, 0
	t.Cleanup(func() { steamAPI, steamPause = oldAPI, oldPause })
}

func ptr[T any](v T) *T { return &v }

func TestRefreshSteam(t *testing.T) {
	fakeSteamAPI(t, `{"response":{"game_count":2,"games":[{"appid":570,"playtime_forever":60},{"appid":730,"playtime_forever":90000,"playtime_2weeks":600}]}}`)
	ts := newTestServer(t)
	ts.SteamKey = "k"

	public := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusPaid, SteamURL: ptr("https://steamcommunity.com/profiles/" + publicID)})
	private := ts.addPlayer(t, models.Player{DiscordID: "2", Status: rules.StatusCompleted, SteamURL: ptr("https://steamcommunity.com/id/hidden")})
	unknown := ts.addPlayer(t, models.Player{DiscordID: "3", Status: rules.StatusCompleted, SteamURL: ptr("https://steamcommunity.com/id/nobody")})
	noSteam := ts.addPlayer(t, models.Player{DiscordID: "4", Status: rules.StatusEligible})

	ts.RefreshSteam()

	reload := func(p *models.Player) models.Player {
		var got models.Player
		if err := ts.DB.First(&got, p.ID).Error; err != nil {
			t.Fatal(err)
		}
		return got
	}

	got := reload(public)
	if got.SteamID != publicID || got.SteamName != "bat" || !got.SteamPublic || got.SteamCountry != "MN" || got.SteamSince == nil || got.SteamSince.Year() != 2015 {
		t.Errorf("public summary: %+v", got)
	}
	if got.VACBans != 1 || got.DaysSinceBan != 120 || got.EconomyBan != "none" {
		t.Errorf("public bans: vac %d, days %d, economy %q", got.VACBans, got.DaysSinceBan, got.EconomyBan)
	}
	if got.CS2Minutes == nil || *got.CS2Minutes != 90000 || got.CS2RecentMinutes == nil || *got.CS2RecentMinutes != 600 || got.SteamLevel == nil || *got.SteamLevel != 12 {
		t.Errorf("public games: cs2 %v recent %v level %v", got.CS2Minutes, got.CS2RecentMinutes, got.SteamLevel)
	}
	if got.SteamCheckedAt == nil || got.Status != rules.StatusPaid {
		t.Errorf("public checked %v, status %s", got.SteamCheckedAt, got.Status)
	}

	got = reload(private)
	if got.SteamID != privateID || got.SteamName != "ghost" || got.SteamPublic || got.CS2Minutes != nil || got.SteamLevel != nil || got.SteamCheckedAt == nil {
		t.Errorf("private: %+v", got)
	}
	for _, p := range []*models.Player{unknown, noSteam} {
		if got := reload(p); got.SteamCheckedAt != nil {
			t.Errorf("player %s should not be checked", p.DiscordID)
		}
	}
}

// A failed owned-games call must keep the hours from the last good run.
func TestRefreshSteamKeepsHoursOnFailure(t *testing.T) {
	fakeSteamAPI(t, `not json`)
	ts := newTestServer(t)
	ts.SteamKey = "k"
	p := ts.addPlayer(t, models.Player{DiscordID: "1", SteamURL: ptr("https://steamcommunity.com/profiles/" + publicID), CS2Minutes: ptr(3000)})

	ts.RefreshSteam()

	var got models.Player
	ts.DB.First(&got, p.ID)
	if got.CS2Minutes == nil || *got.CS2Minutes != 3000 || got.SteamCheckedAt == nil {
		t.Fatalf("cs2 %v, checked %v", got.CS2Minutes, got.SteamCheckedAt)
	}
}

func TestSteamErrorHidesKey(t *testing.T) {
	ts := newTestServer(t)
	ts.SteamKey = "SECRETKEY"
	old := steamAPI
	steamAPI = "http://127.0.0.1:1"
	defer func() { steamAPI = old }()

	err := ts.steamGet("/ISteamUser/GetPlayerBans/v1/", map[string][]string{"steamids": {publicID}}, &struct{}{})
	if err == nil || strings.Contains(err.Error(), "SECRETKEY") {
		t.Fatalf("error %v", err)
	}
}

func TestAdminShowsSteamInfo(t *testing.T) {
	ts := newTestServer(t)
	admin := ts.addPlayer(t, models.Player{DiscordID: "900", Status: rules.StatusEligible})
	now := ts.Now()
	ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "bat", Status: rules.StatusCompleted, SteamURL: ptr("https://steamcommunity.com/profiles/" + publicID),
		SteamName: "batcs", SteamPublic: true, VACBans: 2, DaysSinceBan: 30, EconomyBan: "none", CS2Minutes: ptr(6000), SteamCheckedAt: &now})
	cookie, _ := ts.login(t, admin)

	page := body(t, ts.get(t, "/admin", cookie))
	for _, want := range []string{"batcs", "VAC ban 2", "30 хоногийн өмнө", "CS2: 100 ц", "Нээлттэй"} {
		if !strings.Contains(page, want) {
			t.Errorf("admin page missing %q", want)
		}
	}
}
