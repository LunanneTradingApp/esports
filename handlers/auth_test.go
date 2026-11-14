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

	"gorm.io/gorm"
)

func (ts *testServer) callback(t *testing.T) *http.Response {
	t.Helper()
	return ts.get(t, "/auth/discord/callback?code=c&state=s", &http.Cookie{Name: stateCookie, Value: "s"})
}

func (ts *testServer) player(t *testing.T) models.Player {
	t.Helper()
	var p models.Player
	if err := ts.DB.Where("discord_id = ?", ts.discord.id).First(&p).Error; err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDiscordRedirect(t *testing.T) {
	ts := newTestServer(t)
	ts.Discord = NewDiscordClient("id", "secret", "guild", "http://localhost/auth/discord/callback", "bot")
	res := ts.get(t, "/auth/discord")
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(loc.String(), "https://discord.com/") {
		t.Fatalf("location %s", loc)
	}
	if got := loc.Query().Get("scope"); got != "identify guilds.members.read" {
		t.Fatalf("scope %q", got)
	}
	c := cookieNamed(res, stateCookie)
	if c == nil || c.Value != loc.Query().Get("state") {
		t.Fatalf("state cookie %+v", c)
	}
}

func TestLoginMovesToBaseHost(t *testing.T) {
	ts := newTestServer(t)
	res := ts.do(t, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/auth/discord", nil))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "http://localhost/auth/discord?moved=1" {
		t.Fatalf("status %d location %s", res.StatusCode, res.Header.Get("Location"))
	}
	if cookieNamed(res, stateCookie) != nil {
		t.Fatal("state cookie set on wrong host")
	}
	// A proxy that rewrites Host must not cause a redirect loop.
	res = ts.do(t, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/auth/discord?moved=1", nil))
	if cookieNamed(res, stateCookie) == nil {
		t.Fatal("no state cookie after move")
	}
}

func TestCallbackBadState(t *testing.T) {
	ts := newTestServer(t)
	res := ts.get(t, "/auth/discord/callback?code=c&state=x", &http.Cookie{Name: stateCookie, Value: "s"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", res.StatusCode)
	}
	var n int64
	ts.DB.Model(&models.Player{}).Count(&n)
	if n != 0 {
		t.Fatal("player created")
	}
}

func TestCallbackMissingState(t *testing.T) {
	ts := newTestServer(t)
	if res := ts.get(t, "/auth/discord/callback?code=c"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestCallbackNewEligible(t *testing.T) {
	ts := newTestServer(t)
	res := ts.callback(t)
	if res.StatusCode != http.StatusSeeOther || cookieNamed(res, sessionCookie) == nil {
		t.Fatalf("status %d", res.StatusCode)
	}
	p := ts.player(t)
	if p.Status != rules.StatusEligible || p.PayCode == nil || p.DiscordUsername != "bat" {
		t.Fatalf("player %+v", p)
	}
}

func TestCallbackNotMember(t *testing.T) {
	ts := newTestServer(t)
	ts.discord.joinedAt = nil
	ts.callback(t)
	p := ts.player(t)
	if p.Status != rules.StatusIneligible || p.PayCode != nil {
		t.Fatalf("player %+v", p)
	}
}

func TestCallbackNotMemberAllowed(t *testing.T) {
	rules.MembershipRequired, rules.RoleRequired, rules.MonthsRequired = false, false, false
	defer func() { rules.MembershipRequired, rules.RoleRequired, rules.MonthsRequired = true, true, true }()
	ts := newTestServer(t)
	ts.discord.joinedAt, ts.discord.roles = nil, nil
	ts.callback(t)
	if p := ts.player(t); p.Status != rules.StatusEligible || p.PayCode == nil {
		t.Fatalf("player %+v", p)
	}
}

func TestCallbackMissingRole(t *testing.T) {
	ts := newTestServer(t)
	ts.discord.roles = []string{"1"}
	ts.callback(t)
	p := ts.player(t)
	if p.Status != rules.StatusIneligible || p.PayCode != nil || p.HasRole {
		t.Fatalf("player %+v", p)
	}
}

func TestCallbackNewMemberIneligible(t *testing.T) {
	ts := newTestServer(t)
	joined := ts.Now().AddDate(0, -rules.MemberMonths, 0).Add(time.Second)
	ts.discord.joinedAt = &joined
	ts.callback(t)
	if p := ts.player(t); p.Status != rules.StatusIneligible || p.PayCode != nil {
		t.Fatalf("player %+v", p)
	}
}

func TestCallbackDiscordFails(t *testing.T) {
	ts := newTestServer(t)
	ts.discord.fail = true
	res := ts.callback(t)
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", res.StatusCode)
	}
	if !strings.Contains(body(t, res), "/auth/discord") {
		t.Fatal("no retry link")
	}
	if cookieNamed(res, sessionCookie) != nil {
		t.Fatal("session set")
	}
}

func TestCallbackKeepsPaid(t *testing.T) {
	for _, status := range []string{rules.StatusPaid, rules.StatusCompleted} {
		ts := newTestServer(t)
		ts.addPlayer(t, models.Player{DiscordID: "100", Status: status})
		late := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
		ts.discord.joinedAt = &late
		ts.callback(t)
		if got := ts.player(t); got.Status != status {
			t.Fatalf("%s became %s", status, got.Status)
		}
	}
}

func TestCallbackKeepsCode(t *testing.T) {
	ts := newTestServer(t)
	ts.callback(t)
	first := *ts.player(t).PayCode
	ts.callback(t)
	if got := *ts.player(t).PayCode; got != first {
		t.Fatalf("code changed %s → %s", first, got)
	}
}

func TestCallbackOverrideEligible(t *testing.T) {
	ts := newTestServer(t)
	ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusIneligible, EligibilityOverride: true})
	late := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	ts.discord.joinedAt = &late
	ts.callback(t)
	p := ts.player(t)
	if p.Status != rules.StatusEligible || p.PayCode == nil {
		t.Fatalf("player %+v", p)
	}
}

func TestStoredTokenIsHashed(t *testing.T) {
	ts := newTestServer(t)
	res := ts.callback(t)
	var session models.Session
	ts.DB.First(&session)
	c := cookieNamed(res, sessionCookie)
	if session.TokenHash == "" || session.TokenHash == c.Value {
		t.Fatalf("hash %q", session.TokenHash)
	}
}

func TestExpiredSessionIsIgnored(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100"})
	cookie, _ := ts.login(t, p)
	ts.DB.Model(&models.Session{}).Where("1 = 1").Update("expires_at", ts.Now().Add(-time.Hour))
	if res := ts.post(t, "/auth/logout", url.Values{}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestLogoutNeedsCSRF(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100"})
	cookie, csrf := ts.login(t, p)
	if res := ts.post(t, "/auth/logout", url.Values{}, cookie); res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
	if res := ts.post(t, "/auth/logout", url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
	var n int64
	ts.DB.Model(&models.Session{}).Count(&n)
	if n != 0 {
		t.Fatal("session kept")
	}
}

// A payment landing between the login read and write must survive.
func TestCallbackDoesNotOverwriteConcurrentPayment(t *testing.T) {
	ts := newTestServer(t)
	p := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible, PayCode: code()})
	fired := false
	err := ts.DB.Callback().Update().Before("gorm:update").Register("test:pay", func(d *gorm.DB) {
		if fired {
			return
		}
		fired = true
		d.Session(&gorm.Session{NewDB: true}).Exec("UPDATE players SET status = ? WHERE id = ?", rules.StatusPaid, p.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	ts.callback(t)
	if got := ts.player(t); got.Status != rules.StatusPaid {
		t.Fatalf("status %s", got.Status)
	}
}
