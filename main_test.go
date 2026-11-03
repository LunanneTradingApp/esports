package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lunanne-esports/configs"
	"lunanne-esports/models"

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

func TestLoadConfigPollInterval(t *testing.T) {
	for raw, want := range map[string]time.Duration{"": time.Minute, "30s": 30 * time.Second} {
		env := fullEnv()
		env["POLL_INTERVAL"] = raw
		cfg, err := configs.Load(func(k string) string { return env[k] })
		if err != nil || cfg.PollInterval != want {
			t.Fatalf("%q: got %v, %v", raw, cfg.PollInterval, err)
		}
	}
	for _, raw := range []string{"abc", "0s", "-1m"} {
		env := fullEnv()
		env["POLL_INTERVAL"] = raw
		if _, err := configs.Load(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("%q: want error", raw)
		}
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
	if status, page := get("/"); status != 200 || !strings.Contains(page, "LUNANNE") {
		t.Fatalf("index %d", status)
	}
	for _, path := range []string{"/hero.webp", "/static/htmx.min.js"} {
		if status, _ := get(path); status != 200 {
			t.Fatalf("%s %d", path, status)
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
