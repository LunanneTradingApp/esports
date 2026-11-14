package handlers

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
)

type fakeDiscord struct {
	id, name string
	joinedAt *time.Time
	roles    []string
	fail     bool
	added    []string
	addFail  bool
	posts    []string
	profiles map[string][2]string // Discord ID → name, avatar
}

func (f *fakeDiscord) AuthURL(state string) string { return "https://discord.test/?state=" + state }

func (f *fakeDiscord) Exchange(string) (string, error) {
	if f.fail {
		return "", errors.New("discord down")
	}
	return "token", nil
}

func (f *fakeDiscord) User(string) (string, string, error) { return f.id, f.name, nil }

func (f *fakeDiscord) Member(string) (*time.Time, []string, error) { return f.joinedAt, f.roles, nil }

func (f *fakeDiscord) AddRole(userID, roleID string) error {
	if f.addFail {
		return errors.New("discord down")
	}
	f.added = append(f.added, userID+":"+roleID)
	return nil
}

func (f *fakeDiscord) Profile(userID string) (string, string, error) {
	if p, ok := f.profiles[userID]; ok {
		return p[0], p[1], nil
	}
	return "", "", errNotMember
}

func (f *fakeDiscord) PostMessage(channelID, content string) error {
	f.posts = append(f.posts, channelID+":"+content)
	return nil
}

type testServer struct {
	*Server
	app     *fiber.App
	discord *fakeDiscord
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	db, err := models.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	joined := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fake := &fakeDiscord{id: "100", name: "bat", joinedAt: &joined, roles: []string{rules.RequiredRole}}
	s := &Server{
		DB:       db,
		Discord:  fake,
		Now:      func() time.Time { return time.Date(2026, 11, 5, 4, 0, 0, 0, time.UTC) },
		BaseURL:  "http://localhost",
		Admins:   map[string]bool{"900": true},
		BankName: "LUNANNE", BankNumber: "5000123456", Templates: os.DirFS(".."),
		Random: func(int) int { return 0 }, // the wheel lands on the first captain left, in the order they were entered
	}
	app := fiber.New()
	s.Routes(app)
	return &testServer{Server: s, app: app, discord: fake}
}

func (ts *testServer) do(t *testing.T, req *http.Request) *http.Response {
	t.Helper()
	res, err := ts.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (ts *testServer) get(t *testing.T, path string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return ts.do(t, req)
}

func (ts *testServer) post(t *testing.T, path string, form url.Values, cookie *http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://localhost"+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return ts.do(t, req)
}

// login makes a session for player and returns its cookie and CSRF token.
func (ts *testServer) login(t *testing.T, player *models.Player) (*http.Cookie, string) {
	t.Helper()
	token, session, err := ts.newSession(player.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: token}, session.CSRFToken
}

func (ts *testServer) addPlayer(t *testing.T, p models.Player) *models.Player {
	t.Helper()
	if err := ts.DB.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	return &p
}

func body(t *testing.T, res *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func cookieNamed(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name && c.Value != "" {
			return c
		}
	}
	return nil
}
