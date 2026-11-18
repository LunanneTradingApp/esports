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

func code() *string { c := "EAC2C34"; return &c }

// steam is a URL Steam login saved; the form's steam_url (validForm) must be ignored.
func steam() *string { u := "https://steamcommunity.com/profiles/76561198000000001"; return &u }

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
		{"too new with role", models.Player{Status: rules.StatusIneligible, JoinedAt: mustJoined(), HasRole: true}, []string{"2 сар болоогүй", "«Гарах»"}},
		{"no role", models.Player{Status: rules.StatusIneligible, JoinedAt: mustJoined()}, []string{"@Lunanne Angel"}},
		{"eligible", models.Player{Status: rules.StatusEligible, PayCode: code()}, []string{"EAC2C34", "50,000 ₮", "5000123456", "LUNANNE", `hx-get="/register/status"`, "Хураамж төлөх", "500,000 ₮", "85588882", "Төлбөр шилжүүлсэн"}},
		{"paid", models.Player{Status: rules.StatusPaid}, []string{"Зөвхөн өөрийн Steam хаягийн холбоосыг оруулна уу", "Өмнөд Солонгос", `id="region-field" hidden`}},
		{"completed", models.Player{Status: rules.StatusCompleted}, []string{"11-р сарын 16, 19:00", "Draft-д хэрхэн нэгдэх", `href="https://discord.com/events/1039783402737516584/1568254667807264789"`, "Discord Event харах", "<strong>🎯 │ CS2 CUP 2026 Draft</strong> өрөөнд"}},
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

func TestDetailsNeedsSteamLogin(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid}))
	res := ts.post(t, "/register/details", validForm(csrf), cookie)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body(t, res), "Эхлээд Steam-ээр нэвтэрнэ үү") {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestDetailsSaved(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid, SteamURL: steam()})
	cookie, csrf := ts.login(t, p)
	form := validForm(csrf)
	form.Set("abroad", "1")
	form.Set("region", "Europe")
	res := ts.post(t, "/register/details", form, cookie)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register" {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(p, p.ID)
	if p.Status != rules.StatusCompleted || *p.SteamURL != *steam() || !p.Abroad || p.Region != "Europe" {
		t.Fatalf("player %+v", p)
	}
}

func TestDetailsDropsRegionWhenInMongolia(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusPaid, SteamURL: steam()})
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
	if !strings.Contains(page, "11.04-нд нээгдэнэ") || strings.Contains(page, "EAC2C34") {
		t.Fatal("bank step shown before opening")
	}
}

func TestOrganizerSeesStepsBeforeOpen(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Open.Add(-time.Hour) }
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "900", Status: rules.StatusEligible, PayCode: code()}))
	if !strings.Contains(body(t, ts.get(t, "/register", cookie)), "EAC2C34") {
		t.Fatal("organizer can't test the flow")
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

func TestRegisterIneligibleWithoutRole(t *testing.T) {
	rules.RoleRequired = false
	defer func() { rules.RoleRequired = true }()
	ts := newTestServer(t)
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusIneligible}))
	page := body(t, ts.get(t, "/register", cookie))
	if strings.Contains(page, "Angel") || !strings.Contains(page, "элсээгүй байна") {
		t.Fatal("ineligible step still mentions the Angel role")
	}
}

func TestRegisterIneligibleWithoutMonths(t *testing.T) {
	rules.MonthsRequired = false
	defer func() { rules.MonthsRequired = true }()
	ts := newTestServer(t)
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusIneligible, HasRole: true}))
	page := body(t, ts.get(t, "/register", cookie))
	if strings.Contains(page, "2 сар") || !strings.Contains(page, "серверийн гишүүн байх") {
		t.Fatal("ineligible step still mentions the 2-month rule")
	}
}

// The rules say how a tied map is settled, as the server plays it (MatchZy live.cfg): MR3 overtime with $10,000,
// again until there is a winner.
func TestRulesOvertime(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Close }
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible, PayCode: code()}))
	page := body(t, ts.get(t, "/register", cookie))
	for _, want := range []string{"<strong>Overtime.</strong>", "12–12", "MR3", "$10,000", "ялагч гартал"} {
		if !strings.Contains(page, want) {
			t.Errorf("rules lack %q", want)
		}
	}
}

// The server rule says where players find how to join: the match page's Connect card, not Discord.
func TestRulesServerConnect(t *testing.T) {
	ts := newTestServer(t)
	ts.Now = func() time.Time { return rules.Close }
	cookie, _ := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible, PayCode: code()}))
	page := body(t, ts.get(t, "/register", cookie))
	if strings.Contains(page, "Discord-оор өгнө") {
		t.Error("the rules still say the server is given on Discord")
	}
	if !strings.Contains(page, "Connect") {
		t.Error("the rules do not point to the Connect card")
	}
}
