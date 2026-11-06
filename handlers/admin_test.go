package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"gorm.io/gorm"
)

func (ts *testServer) organizer(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	return ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "900", DiscordUsername: "org", Status: rules.StatusIneligible}))
}

func (ts *testServer) addPayment(t *testing.T, state string) *models.Payment {
	t.Helper()
	p := &models.Payment{UID: "u" + state, Amount: 50000, BankTime: ts.Now(), State: state, ReviewReason: models.ReasonUnknownCode}
	if err := ts.DB.Create(p).Error; err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAdminHidden(t *testing.T) {
	ts := newTestServer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "100", Status: rules.StatusEligible})
	cookie, csrf := ts.login(t, player)
	pay := ts.addPayment(t, models.PaymentReview)

	if res := ts.get(t, "/admin"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("anonymous %d", res.StatusCode)
	}
	if res := ts.get(t, "/admin", cookie); res.StatusCode != http.StatusNotFound {
		t.Fatalf("player %d", res.StatusCode)
	}
	for _, path := range []string{
		fmt.Sprintf("/admin/payments/%d/link", pay.ID),
		fmt.Sprintf("/admin/payments/%d/resolve", pay.ID),
		fmt.Sprintf("/admin/players/%d/override", player.ID),
		fmt.Sprintf("/admin/players/%d/details", player.ID),
	} {
		if res := ts.post(t, path, url.Values{"csrf": {csrf}, "note": {"x"}}, cookie); res.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
}

func TestAdminSearch(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "batbold", Status: rules.StatusPaid})
	ts.addPlayer(t, models.Player{DiscordID: "2", DiscordUsername: "saraa", Status: rules.StatusCompleted})

	page := body(t, ts.get(t, "/admin?q=batb", cookie))
	if !strings.Contains(page, "batbold") || strings.Contains(page, "saraa") {
		t.Fatal("q filter")
	}
	page = body(t, ts.get(t, "/admin?status=completed", cookie))
	if !strings.Contains(page, "saraa") || strings.Contains(page, "batbold") {
		t.Fatal("status filter")
	}
}

func TestAdminQueue(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	review := ts.addPayment(t, models.PaymentReview)
	ts.DB.Model(review).Update("description", "needs-look")
	matched := ts.addPayment(t, models.PaymentMatched)
	ts.DB.Model(matched).Update("description", "already-fine")
	page := body(t, ts.get(t, "/admin", cookie))
	if !strings.Contains(page, "needs-look") || strings.Contains(page, "already-fine") {
		t.Fatal("queue wrong")
	}
	if !strings.Contains(page, "50,000 ₮") {
		t.Fatal("amount not formatted")
	}
}

func TestAdminPaymentTabs(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", DiscordUsername: "batbold", Status: rules.StatusPaid})
	for state, desc := range map[string]string{models.PaymentReview: "needs-look", models.PaymentIgnored: "forty-k", models.PaymentMatched: "auto-ok"} {
		p := ts.addPayment(t, state)
		ts.DB.Model(p).Update("description", desc)
		if state == models.PaymentMatched {
			ts.DB.Model(p).Update("player_id", player.ID)
		}
	}

	cases := map[string][]string{
		"":        {"needs-look"},
		"bogus":   {"needs-look"},
		"ignored": {"forty-k"},
		"matched": {"auto-ok", "batbold"},
		"all":     {"needs-look", "forty-k", "auto-ok"},
	}
	all := []string{"needs-look", "forty-k", "auto-ok"}
	for tab, want := range cases {
		page := body(t, ts.get(t, "/admin?pay="+tab, cookie))
		for _, desc := range all {
			if strings.Contains(page, desc) != slices.Contains(want, desc) {
				t.Fatalf("tab %q: %s shown=%v", tab, desc, !slices.Contains(want, desc))
			}
		}
		for _, w := range want {
			if !strings.Contains(page, w) {
				t.Fatalf("tab %q missing %s", tab, w)
			}
		}
	}
	if page := body(t, ts.get(t, "/admin?pay=all", cookie)); !strings.Contains(page, `Бүгд <span class="dim">3</span>`) {
		t.Fatal("all count")
	}
}

func TestLinkIgnoredPaymentKeepsTab(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentIgnored)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusEligible})
	res := ts.post(t, fmt.Sprintf("/admin/payments/%d/link", pay.ID), url.Values{"csrf": {csrf}, "player_id": {fmt.Sprint(player.ID)}, "pay": {"ignored"}}, cookie)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin?pay=ignored" {
		t.Fatalf("status %d, location %q", res.StatusCode, res.Header.Get("Location"))
	}
	ts.DB.First(player, player.ID)
	if player.Status != rules.StatusPaid {
		t.Fatalf("player %+v", player)
	}
}

func TestLinkPayment(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentReview)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusEligible})
	res := ts.post(t, fmt.Sprintf("/admin/payments/%d/link", pay.ID), url.Values{"csrf": {csrf}, "player_id": {fmt.Sprint(player.ID)}}, cookie)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(player, player.ID)
	ts.DB.First(pay, pay.ID)
	if player.Status != rules.StatusPaid || player.PaidAt == nil || !player.PaidAt.Equal(pay.BankTime) {
		t.Fatalf("player %+v", player)
	}
	if pay.State != models.PaymentMatched || pay.ResolvedBy != "900" || pay.PlayerID == nil || *pay.PlayerID != player.ID {
		t.Fatalf("payment %+v", pay)
	}
}

func TestLinkPaymentToPaidPlayerRefused(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentReview)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusPaid})
	res := ts.post(t, fmt.Sprintf("/admin/payments/%d/link", pay.ID), url.Values{"csrf": {csrf}, "player_id": {fmt.Sprint(player.ID)}}, cookie)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(pay, pay.ID)
	if pay.State != models.PaymentReview {
		t.Fatalf("state %s", pay.State)
	}
}

func TestLinkTwiceRefused(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentMatched)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusEligible})
	res := ts.post(t, fmt.Sprintf("/admin/payments/%d/link", pay.ID), url.Values{"csrf": {csrf}, "player_id": {fmt.Sprint(player.ID)}}, cookie)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(player, player.ID)
	if player.Status != rules.StatusEligible {
		t.Fatalf("status %s", player.Status)
	}
}

func TestLinkUnknownPlayer(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentReview)
	res := ts.post(t, fmt.Sprintf("/admin/payments/%d/link", pay.ID), url.Values{"csrf": {csrf}, "player_id": {"999"}}, cookie)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestResolveNeedsNote(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentReview)
	path := fmt.Sprintf("/admin/payments/%d/resolve", pay.ID)
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "note": {"  "}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", res.StatusCode)
	}
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "note": {"refunded"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(pay, pay.ID)
	if pay.State != models.PaymentResolved || pay.ResolvedBy != "900" || pay.ResolvedNote != "refunded" {
		t.Fatalf("payment %+v", pay)
	}
}

func TestOverride(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusIneligible})
	ts.post(t, fmt.Sprintf("/admin/players/%d/override", player.ID), url.Values{"csrf": {csrf}}, cookie)
	ts.DB.First(player, player.ID)
	if player.Status != rules.StatusEligible || player.PayCode == nil || !player.EligibilityOverride {
		t.Fatalf("player %+v", player)
	}

	paid := ts.addPlayer(t, models.Player{DiscordID: "2", Status: rules.StatusPaid})
	ts.post(t, fmt.Sprintf("/admin/players/%d/override", paid.ID), url.Values{"csrf": {csrf}}, cookie)
	ts.DB.First(paid, paid.ID)
	if paid.Status != rules.StatusPaid {
		t.Fatalf("status %s", paid.Status)
	}
}

func TestEditDetails(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusCompleted})
	path := fmt.Sprintf("/admin/players/%d/details", player.ID)
	form := url.Values{"csrf": {csrf}, "steam_url": {"https://steamcommunity.com/id/new"}, "abroad": {"1"}, "region": {"Europe"}}
	if res := ts.post(t, path, form, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(player, player.ID)
	if player.SteamURL == nil || *player.SteamURL != "https://steamcommunity.com/id/new" || player.Status != rules.StatusCompleted || player.Region != "Europe" {
		t.Fatalf("player %+v", player)
	}
	form.Set("steam_url", "bad")
	if res := ts.post(t, path, form, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestAdminNeedsCSRF(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	pay := ts.addPayment(t, models.PaymentReview)
	res := ts.post(t, fmt.Sprintf("/admin/payments/%d/resolve", pay.ID), url.Values{"note": {"x"}}, cookie)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestAdminShowsBlankForEmptyFields(t *testing.T) {
	ts := newTestServer(t)
	cookie, _ := ts.organizer(t)
	ts.addPayment(t, models.PaymentReview)
	if strings.Contains(body(t, ts.get(t, "/admin", cookie)), "nil") {
		t.Fatal("nil printed")
	}
}

func TestMarkPaid(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusEligible})
	path := fmt.Sprintf("/admin/players/%d/paid", player.ID)
	if res := ts.post(t, path, url.Values{"csrf": {csrf}}, cookie); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", res.StatusCode)
	}
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "note": {"bank statement"}}, cookie); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d", res.StatusCode)
	}
	ts.DB.First(player, player.ID)
	if player.Status != rules.StatusPaid || player.PaidAt == nil {
		t.Fatalf("player %+v", player)
	}
	var record models.Payment
	ts.DB.Where("player_id = ?", player.ID).First(&record)
	if record.State != models.PaymentResolved || record.ResolvedBy != "900" || record.ResolvedNote != "bank statement" {
		t.Fatalf("record %+v", record)
	}
	if res := ts.post(t, path, url.Values{"csrf": {csrf}, "note": {"again"}}, cookie); res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestMarkPaidHidden(t *testing.T) {
	ts := newTestServer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusEligible})
	cookie, csrf := ts.login(t, player)
	res := ts.post(t, fmt.Sprintf("/admin/players/%d/paid", player.ID), url.Values{"csrf": {csrf}, "note": {"x"}}, cookie)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestEditDetailsKeepsConcurrentStatus(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	player := ts.addPlayer(t, models.Player{DiscordID: "1", Status: rules.StatusEligible})
	err := ts.DB.Callback().Update().Before("gorm:update").Register("test:pay", func(d *gorm.DB) {
		d.Session(&gorm.Session{NewDB: true}).Exec("UPDATE players SET status = ? WHERE id = ?", rules.StatusPaid, player.ID)
	})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf": {csrf}, "steam_url": {"https://steamcommunity.com/id/new"}, "abroad": {"0"}}
	ts.post(t, fmt.Sprintf("/admin/players/%d/details", player.ID), form, cookie)
	ts.DB.First(player, player.ID)
	if player.Status != rules.StatusPaid {
		t.Fatalf("status %s", player.Status)
	}
}

func TestMoney(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 40000: "40,000", 1234567: "1,234,567", -50000: "-50,000"} {
		if got := money(n); got != want {
			t.Errorf("money(%d) = %q, want %q", n, got, want)
		}
	}
}
