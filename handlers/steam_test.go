package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func TestSteamCallback(t *testing.T) {
	for _, c := range []struct {
		name, steamSays, want string
		taken, saved          bool
	}{
		{"valid", "ns:http://specs.openid.net/auth/2.0\nis_valid:true\n", `value="https://steamcommunity.com/profiles/76561198000000001"`, false, true},
		{"forged", "is_valid:false\n", "Steam-ээр нэвтэрч чадсангүй", false, false},
		{"taken", "is_valid:true\n", "өөр тоглогч бүртгүүлсэн", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var gotMode string
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.ParseForm()
				gotMode = r.FormValue("openid.mode")
				w.Write([]byte(c.steamSays))
			}))
			defer fake.Close()
			old := steamOpenID
			steamOpenID = fake.URL
			defer func() { steamOpenID = old }()

			ts := newTestServer(t)
			if c.taken {
				ts.addPlayer(t, models.Player{DiscordID: "200", Status: rules.StatusCompleted, SteamURL: steam()})
			}
			p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid})
			cookie, _ := ts.login(t, p)
			q := url.Values{
				"openid.mode":       {"id_res"},
				"openid.claimed_id": {"https://steamcommunity.com/openid/id/76561198000000001"},
				"openid.return_to":  {"http://localhost/auth/steam/callback"},
				"openid.sig":        {"x"},
			}
			res := ts.get(t, "/auth/steam/callback?"+q.Encode(), cookie)
			if gotMode != "check_authentication" || res.StatusCode != http.StatusSeeOther {
				t.Fatalf("mode %q, status %d", gotMode, res.StatusCode)
			}
			if page := body(t, ts.get(t, res.Header.Get("Location"), cookie)); !strings.Contains(page, c.want) {
				t.Fatalf("page missing %q", c.want)
			}
			ts.DB.First(p, p.ID)
			if saved := p.SteamURL != nil; saved != c.saved || p.Status != rules.StatusPaid {
				t.Fatalf("saved %v, status %s", saved, p.Status)
			}
		})
	}
}

func TestSteamLoginRedirect(t *testing.T) {
	ts := newTestServer(t)
	res := ts.get(t, "/auth/steam")
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || !strings.Contains(loc, "openid.return_to=http%3A%2F%2Flocalhost%2Fauth%2Fsteam%2Fcallback") {
		t.Fatalf("status %d, %s", res.StatusCode, loc)
	}
}

// A reload of the callback replays a used Steam reply; the saved URL must survive it.
func TestSteamSavedURLShown(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid})
	cookie, _ := ts.login(t, p)
	ts.DB.Model(p).Update("steam_url", *steam())
	if page := body(t, ts.get(t, "/register", cookie)); !strings.Contains(page, `value="https://steamcommunity.com/profiles/76561198000000001"`) {
		t.Fatal("saved Steam URL not shown")
	}
}
