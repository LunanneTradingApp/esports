package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

func mustJoined() *time.Time {
	t := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	return &t
}

func code() *string { c := "EAB2C34"; return &c }

func validForm(csrf string) url.Values {
	return url.Values{"csrf": {csrf}, "steam_url": {"https://steamcommunity.com/id/bat"}, "abroad": {"0"}}
}

func TestRegisterNotLoggedIn(t *testing.T) {
	ts := newTestServer(t)
	res := ts.get(t, "/register")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/auth/discord" {
		t.Fatalf("status %d, %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestRegisterSteps(t *testing.T) {
	cases := []struct {
		name   string
		player models.Player
		want   []string
	}{
		{"not member", models.Player{Status: rules.StatusIneligible}, []string{"Angel Access авах", "«Гарах»"}},
		{"no role", models.Player{Status: rules.StatusIneligible, JoinedAt: mustJoined()}, []string{"@Lunanne Angel"}},
		{"eligible", models.Player{Status: rules.StatusEligible, PayCode: code()}, []string{"EAB2C34", "50,000 ₮", "5000123456", "LUNANNE", `hx-get="/register/status"`, "Хураамж төлөх", "500,000 ₮", "85588882", "Төлбөр шилжүүлсэн"}},
		{"paid", models.Player{Status: rules.StatusPaid}, []string{"Зөвхөн өөрийн Steam хаягийн холбоосыг оруулна уу", "Өмнөд Солонгос", `id="region-field" hidden`}},
		{"completed", models.Player{Status: rules.StatusCompleted}, []string{"11-р сарын 16, 19:00", "Draft-д хэрхэн нэгдэх"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := newTestServer(t)
			c.player.DiscordID = "100"
			cookie, _ := ts.login(t, ts.addPlayer(t, c.player))
			res := ts.get(t, "/register", cookie)
			page := body(t, res)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status %d", res.StatusCode)
			}
			for _, want := range c.want {
				if !strings.Contains(page, want) {
					t.Fatalf("missing %q", want)
				}
			}
		})
	}
}

func TestRegisterClosed(t *testing.T) {
	closed := "хаагдсан"
	for status, wantClosed := range map[string]bool{
		rules.StatusEligible:   true,
		rules.StatusIneligible: true,
		rules.StatusPaid:       false,
		rules.StatusCompleted:  false,
	} {
		ts := newTestServer(t)
		ts.Now = func() time.Time { return rules.Close }
		cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: status, PayCode: code()}))
		page := body(t, ts.get(t, "/register", cookie))
		if strings.Contains(page, closed) != wantClosed {
			t.Fatalf("%s: closed text shown=%v", status, !wantClosed)
		}
	}
}

func TestStatusNoChange(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible}))
	res := ts.get(t, "/register/status", cookie)
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Refresh") != "" {
		t.Fatalf("status %d", res.StatusCode)
	}
	if page := body(t, res); !strings.Contains(page, "Төлбөр дахин шалгах") {
		t.Fatalf("no recheck button: %s", page)
	}
}

func TestStatusChanged(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid}))
	if got := ts.get(t, "/register/status", cookie).Header.Get("HX-Refresh"); got != "true" {
		t.Fatalf("HX-Refresh %q", got)
	}
}

func TestStatusExpiredSession(t *testing.T) {
	ts := newTestServer(t)
	res := ts.get(t, "/register/status")
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Redirect") != "/auth/discord" {
		t.Fatalf("status %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
}

func TestDetailsRequiresPaid(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible})
	cookie, csrf := ts.login(t, p)
	if res := ts.post(t, "/register/details", validForm(csrf), cookie); res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(p, p.ID)
	if p.SteamURL != nil {
		t.Fatal("saved")
	}
}

func TestDetailsNotLoggedIn(t *testing.T) {
	ts := newTestServer(t)
	if res := ts.post(t, "/register/details", validForm(""), nil); res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestDetailsNeedsCSRF(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid}))
	if res := ts.post(t, "/register/details", validForm(""), cookie); res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestDetailsInvalid(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid}))
	form := validForm(csrf)
	form.Set("steam_url", "https://evil.test/bat")
	res := ts.post(t, "/register/details", form, cookie)
	page := body(t, res)
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", res.StatusCode)
	}
	if !strings.Contains(page, "URL буруу") || !strings.Contains(page, "https://evil.test/bat") {
		t.Fatal("message or input missing")
	}
}

func TestDetailsSaved(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid})
	cookie, csrf := ts.login(t, p)
	form := validForm(csrf)
	form.Set("abroad", "1")
	form.Set("region", "Europe")
	res := ts.post(t, "/register/details", form, cookie)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register" {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(p, p.ID)
	if p.Status != rules.StatusCompleted || p.SteamURL == nil || !p.Abroad || p.Region != "Europe" {
		t.Fatalf("player %+v", p)
	}
}

func TestDetailsDropsRegionWhenInMongolia(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid})
	cookie, csrf := ts.login(t, p)
	form := validForm(csrf)
	form.Set("region", "Europe")
	form.Set("country", "Germany")
	ts.post(t, "/register/details", form, cookie)
	ts.DB.First(p, p.ID)
	if p.Region != "" || p.Country != "" {
		t.Fatalf("player %+v", p)
	}
}

func TestDetailsLocked(t *testing.T) {
	ts := newTestServer(t)
	saved := "https://steamcommunity.com/id/first"
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusCompleted, SteamURL: &saved})
	cookie, csrf := ts.login(t, p)
	if res := ts.post(t, "/register/details", validForm(csrf), cookie); res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(p, p.ID)
	if *p.SteamURL != saved {
		t.Fatal("changed")
	}
}

func TestDetailsSteamTaken(t *testing.T) {
	ts := newTestServer(t)
	taken := "https://steamcommunity.com/id/bat"
	ts.addPlayer(t, models.Player{DiscordID: "200", Status: rules.StatusCompleted, SteamURL: &taken})
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid})
	cookie, csrf := ts.login(t, p)
	res := ts.post(t, "/register/details", validForm(csrf), cookie)
	page := body(t, res)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "өөр тоглогч бүртгүүлсэн") {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(p, p.ID)
	if p.Status != rules.StatusPaid {
		t.Fatalf("status %s", p.Status)
	}
}

func TestTemplateEscapes(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", DiscordUsername: "<script>x</script>", Status: rules.StatusEligible}))
	if strings.Contains(body(t, ts.get(t, "/register", cookie)), "<script>x") {
		t.Fatal("not escaped")
	}
}

func TestHomeLinksLoggedInPlayerToRegistration(t *testing.T) {
	ts := newTestServer(t)
	if page := body(t, ts.get(t, "/")); !strings.Contains(page, "Бүртгүүлэх") {
		t.Fatal("guest should see sign-up")
	}
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible}))
	page := body(t, ts.get(t, "/", cookie))
	if strings.Contains(page, "Бүртгүүлэх") || !strings.Contains(page, "Миний бүртгэл") {
		t.Fatal("logged-in player still sees sign-up")
	}
}

func TestStaticHtmx(t *testing.T) {
	ts := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/static/htmx.min.js", nil)
	if res := ts.do(t, req); res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestRegisterNotOpen(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Open.Add(-time.Hour) }
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible, PayCode: code()}))
	page := body(t, ts.get(t, "/register", cookie))
	if !strings.Contains(page, "11.04-нд нээгдэнэ") || strings.Contains(page, "EAB2C34") {
		t.Fatal("bank step shown before opening")
	}
}

func TestOrganizerSeesStepsBeforeOpen(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Open.Add(-time.Hour) }
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "900", Status: rules.StatusEligible, PayCode: code()}))
	if !strings.Contains(body(t, ts.get(t, "/register", cookie)), "EAB2C34") {
		t.Fatal("organizer can't test the flow")
	}
}

func TestDetailsSteamTakenIgnoresCase(t *testing.T) {
	ts := newTestServer(t)
	taken := "https://steamcommunity.com/id/bat"
	ts.addPlayer(t, models.Player{DiscordID: "200", Status: rules.StatusCompleted, SteamURL: &taken})
	cookie, csrf := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid}))
	form := validForm(csrf)
	form.Set("steam_url", "https://steamcommunity.com/id/BAT/")
	if res := ts.post(t, "/register/details", form, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestSplitAccount(t *testing.T) {
	cases := map[string][2]string{
		"MN87000 500 5254 573 703": {"MN87000 500", "5254 573 703"},
		"5000123456":               {"", "5000123456"},
		"123":                      {"", "123"},
	}
	for in, want := range cases {
		if p, a := splitAccount(in); p != want[0] || a != want[1] {
			t.Fatalf("%q: got %q %q", in, p, a)
		}
	}
}
