package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"lunanne-esports/configs"
	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
)

func fullEnv() map[string]string {
	env := map[string]string{}
	for _, name := range configs.Required {
		env[name] = "x"
	}
	env["ADMIN_DISCORD_IDS"] = "1, 2"
	return env
}

func TestLoadConfigMissing(t *testing.T) {
	env := fullEnv()
	delete(env, "DISCORD_GUILD_ID")
	_, err := configs.Load(func(k string) string { return env[k] })
	if err == nil || !strings.Contains(err.Error(), "DISCORD_GUILD_ID") {
		t.Fatalf("err %v", err)
	}
}

func TestLoadConfigAdmins(t *testing.T) {
	env := fullEnv()
	cfg, err := configs.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Admins["1"] || !cfg.Admins["2"] || len(cfg.Admins) != 2 {
		t.Fatalf("admins %v", cfg.Admins)
	}
}

func testApp(t *testing.T) func(path string) (int, string) {
	t.Helper()
	db, err := models.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(configs.Config{BaseURL: "http://localhost"}, db)
	return func(path string) (int, string) {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
}

func TestEmbeddedAssets(t *testing.T) {
	get := testApp(t)
	if status, page := get("/"); status != 200 || !strings.Contains(page, "LUNANNE") || strings.Contains(page, "%BASE_URL%") {
		t.Fatalf("index %d", status)
	}
	for _, path := range []string{"/og.jpg", "/static/htmx.min.js", "/media/emblem.webp", "/media/trailer.webp", "/media/cs2.svg"} {
		if status, _ := get(path); status != 200 {
			t.Fatalf("%s %d", path, status)
		}
	}
}

func TestMediaTypesAndRanges(t *testing.T) {
	db, err := models.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(configs.Config{BaseURL: "http://localhost"}, db)
	for path, want := range map[string]string{"/media/emblem.webp": "image/webp", "/media/cs2.svg": "image/svg+xml", "/media/trailer.mp4": "video/mp4", "/media/stripes-red.svg": "image/svg+xml", "/media/montserrat-digits-outline.woff": "font/woff"} {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, want) {
			t.Fatalf("%s type %q", path, got)
		}
	}
	// Safari will not play an mp4 the server cannot serve in byte ranges.
	req := httptest.NewRequest(http.MethodGet, "/media/trailer.mp4", nil)
	req.Header.Set("Range", "bytes=0-99")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(res.Body); res.StatusCode != 206 || len(b) != 100 {
		t.Fatalf("range %d %d bytes", res.StatusCode, len(b))
	}
	for _, path := range []string{"/media/nope.png", "/media/..%2Fmain.go", "/media/%2E%2E%2Fgo.mod"} {
		res, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 404 {
			t.Fatalf("%s %d", path, res.StatusCode)
		}
	}
}

func TestNoFileLeak(t *testing.T) {
	get := testApp(t)
	for _, path := range []string{"/go.mod", "/.env", "/database.db", "/main.go", "/templates/layout.html"} {
		if status, _ := get(path); status != 404 {
			t.Fatalf("%s %d", path, status)
		}
	}
}

func TestErrorsStayPrivate(t *testing.T) {
	db, err := models.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	app := newApp(configs.Config{BaseURL: "http://localhost"}, db)
	app.Get("/boom", func(fiber.Ctx) error { return errors.New("UNIQUE constraint failed: secret") })
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/boom", nil))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 500 || strings.Contains(string(b), "secret") {
		t.Fatalf("%d %s", res.StatusCode, b)
	}
}

func TestSecurityHeaders(t *testing.T) {
	db, err := models.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := newApp(configs.Config{BaseURL: "http://localhost"}, db).Test(httptest.NewRequest(http.MethodGet, "/admin", nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Header.Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("X-Frame-Options = %q", got)
	}
	if got := res.Header.Get("Cross-Origin-Embedder-Policy"); got != "unsafe-none" {
		t.Fatalf("COEP = %q, would block Google Fonts", got)
	}
}

func TestHomeWithoutRole(t *testing.T) {
	rules.RoleRequired = false
	defer func() { rules.RoleRequired = true }()
	_, page := testApp(t)("/")
	if strings.Contains(page, "Angel") || !strings.Contains(page, "дор хаяж 2 сарын өмнө элссэн хүн") {
		t.Fatal("landing page still mentions the Angel role")
	}
}

func TestHomeWithoutMonths(t *testing.T) {
	rules.MonthsRequired = false
	defer func() { rules.MonthsRequired = true }()
	_, page := testApp(t)("/")
	if strings.Contains(page, "2 сарын") || !strings.Contains(page, `LUNANNE Discord сервер дээр <span class="role">`) {
		t.Fatal("landing page still mentions the 2-month rule")
	}
	rules.RoleRequired = false
	defer func() { rules.RoleRequired = true }()
	_, page = testApp(t)("/")
	if strings.Contains(page, "2 сарын") || strings.Contains(page, "Angel") || !strings.Contains(page, "серверийн гишүүн хүн бүр") {
		t.Fatal("landing page with both rules off is wrong")
	}
}

func TestHomeWithoutMembership(t *testing.T) {
	rules.MembershipRequired, rules.RoleRequired, rules.MonthsRequired = false, false, false
	defer func() { rules.MembershipRequired, rules.RoleRequired, rules.MonthsRequired = true, true, true }()
	_, page := testApp(t)("/")
	if strings.Contains(page, "серверийн гишүүн") || strings.Count(page, "Discord хаягтай хүн бүр оролцоно.") != 2 {
		t.Fatal("landing page still requires server membership")
	}
}
