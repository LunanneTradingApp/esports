// Package handlers serves login, registration and organizer pages.
package handlers

import (
	"bytes"
	"html/template"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lunanne-esports/rules"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type Server struct {
	DB         *gorm.DB
	Discord    Discord
	Now        func() time.Time
	BaseURL    string
	Admins     map[string]bool
	BankName   string
	BankNumber string
	Templates  fs.FS
	// WorkerSecret is the HMAC key worker-api signs SMS callbacks with.
	WorkerSecret string
	// SteamKey is the Steam Web API key; empty turns Steam lookups off.
	SteamKey string
	// DraftChannel is the Discord text channel ID draft picks are posted to; empty posts nothing.
	DraftChannel string
	// FaceitKey is the FACEIT Data API key used to find players' FACEIT nicknames; empty turns it off.
	FaceitKey string
	// Random picks a number in [0, n) for the captains' wheel; nil uses crypto/rand.
	Random func(n int) int

	hub liveHub // the live pages' event streams
	// logClock orders the game log's lines: milliseconds, never repeating (see logTick).
	logClock atomic.Int64

	parseOnce sync.Once
	templates *template.Template
}

func (s *Server) Routes(app *fiber.App) {
	app.Get("/auth/discord", s.login)
	app.Get("/auth/discord/callback", s.callback)
	app.Get("/auth/steam", s.steamLogin)
	app.Get("/auth/steam/callback", s.steamCallback)
	app.Post("/auth/logout", s.logout)
	app.Get("/register", s.register)
	app.Get("/register/status", s.registerStatus)
	app.Post("/register/details", s.registerDetails)
	app.Get("/static/htmx.min.js", s.htmx)
	app.Get("/", s.home)
	app.Get("/players", s.players)
	app.Get("/draft", s.draft)
	app.Get("/draft/board", s.draftBoard)
	app.Post("/team/name", s.teamName)
	app.Post("/team/logo", s.teamLogo)
	app.Get("/teams/:id/logo.png", s.teamLogoImage)
	app.Post("/draft/pick", s.captainPick)
	app.Get("/bracket", s.bracket)
	app.Get("/bracket/board", s.bracketBoard)
	app.Get("/home/matches", s.homeMatchesFragment)
	app.Get("/matches", s.cupMatchesPage)
	app.Get("/stats", s.cupStatsPage)
	app.Get("/matches/:id", s.matchPageHandler)
	app.Get("/matches/:id/board", s.matchBoard)
	app.Get("/matches/:id/peek", s.matchPeek)
	app.Post("/matches/:id/veto", s.captainVeto)
	app.Get("/live", s.liveStream)
	app.Get("/api/matchzy/match/:id", s.matchzyConfig)
	app.Post("/api/matchzy/events", s.apiMatchzyEvents)
	app.Post("/payments/sms", s.sms)

	s.adminRoutes(app)
}

func (s *Server) render(c fiber.Ctx, name string, data any) error {
	s.parseTemplates()
	var page bytes.Buffer
	if err := s.templates.ExecuteTemplate(&page, name, data); err != nil {
		return err
	}
	c.Type("html")
	return c.Send(page.Bytes())
}

// parseTemplates parses templates/*.html once, the first time a page needs them.
func (s *Server) parseTemplates() {
	s.parseOnce.Do(func() {
		s.templates = template.Must(template.New("").Funcs(template.FuncMap{"money": money, "hours": hours, "add": func(a, b int) int { return a + b }, "deref": func(n *int) int { return *n }, "steamID": steamID, "teamCard": teamCard, "teamCardOf": teamCardOf, "seq": seq, "gameAt": gameAt, "ub": ub, "madmin": madmin, "stattab": statTab, "livetab": liveTab, "maplabel": mapLabel, "wpnicon": s.weaponIcon, "clock": clock, "steamalt": steamAlt, "dayclock": dayClock, "evhead": evHead, "list": func(s ...string) []string { return s }, "maphue": mapHue, "teamlock": teamLock, "band": levelBand, "arc": levelArc, "lvltext": levelText, "pairs": pairs, "side": side, "rhist": roundHist, "initial": initial}).ParseFS(s.Templates, "templates/*.html"))
	})
}

// money formats 40000 as "40,000".
func money(n int64) string {
	s, sign := strconv.FormatInt(n, 10), ""
	if n < 0 {
		s, sign = s[1:], "-"
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

// hours formats Steam playtime minutes as whole hours; nil means the player hides it.
func hours(minutes *int) string {
	if minutes == nil {
		return "нууц"
	}
	return money(int64(*minutes/60)) + " ц"
}

// loggedInLinks relabels the landing page's sign-up buttons for a logged-in player.
var loggedInLinks = strings.NewReplacer("Бүртгүүлэх", "Миний бүртгэл")

// noRoleCopy drops the Angel role from the landing page while rules.RoleRequired is off.
// shortcut: matches exact index.html sentences; TestHomeWithoutRole fails if they drift.
var noRoleCopy = strings.NewReplacer(
	"Discord-оор нэвтэрч, Angel Access-ээ шалгуулаад хураамжаа төлнө.",
	"Discord-оор нэвтэрч, хураамжаа төлнө.",
	`Lunanne Trading Community-д Angel Access-тэй, LUNANNE Discord серверт дор хаяж 2 сарын өмнө элссэн, <span class="role">@Lunanne Angel</span>🌙 цолтой хүн оролцоно.`,
	"LUNANNE Discord серверт дор хаяж 2 сарын өмнө элссэн хүн оролцоно.",
	"Discord-оор нэвтэрч, Angel Access-ээ шалгуулна. Шалгуур хангасан бол хураамжаа төлж, Steam profile URL болон байршлаа бөглөнө.",
	"Discord-оор нэвтэрч, хураамжаа төлөөд Steam profile URL болон байршлаа бөглөнө.",
	`<p class="role-guide">Angel Access байхгүй бол <a href="https://lunannetrading.com/onboarding?intent=learn" target="_blank" rel="noopener">lunannetrading.com</a>-д бүртгүүлж onboarding-оо дуусгаад авна.</p>`,
	"",
)

// noMonthsCopy drops the 2-month rule from the landing page; it runs after noRoleCopy.
var noMonthsCopy = strings.NewReplacer(
	"серверт дор хаяж 2 сарын өмнө элссэн, ", "сервер дээр ",
	"серверт дор хаяж 2 сарын өмнө элссэн хүн оролцоно.", "серверийн гишүүн хүн бүр оролцоно.",
)

// noMemberCopy opens the landing page to anyone with Discord; it runs after the two above,
// and only once membership, the role and the 2-month rule are all off.
var noMemberCopy = strings.NewReplacer(
	"LUNANNE Discord серверийн гишүүн хүн бүр оролцоно.", "Discord хаягтай хүн бүр оролцоно.",
)

// heroOpen is the hero's registration line; once registration closes it just says so.
// It and closedCopy match index.html before %CLOSE_AT% is filled in.
const heroOpen = `<b>Бүртгэл нээлттэй</b> · <span>%CLOSE_AT% хүртэл</span>`

// closedCopy rewrites the landing page once registration closes; it runs after the eligibility replacers.
// shortcut: matches exact index.html strings; TestHomeAfterClose fails if they drift.
var closedCopy = strings.NewReplacer(
	"Бүртгэл %CLOSE_AT% хүртэл нээлттэй.",
	"Бүртгэл хаагдсан. Бүртгүүлсэн тоглогчид 11.16-ны 19:00-д Discord дээр болох draft-аар багт хуваарилагдана.",
	"<h2>Өрсөлдөхөд <em>бэлэн үү?</em></h2>", "<h2>Draft-д <em>бэлэн үү?</em></h2>",
	`<p class="role-guide">Angel Access байхгүй бол <a href="https://lunannetrading.com/onboarding?intent=learn" target="_blank" rel="noopener">lunannetrading.com</a>-д бүртгүүлж onboarding-оо дуусгаад авна.</p>`,
	"",
)

// closedLinks points a guest's sign-up buttons at the player pool once registration closes;
// the nav button turns into a login, since the nav already links the pool.
var closedLinks = strings.NewReplacer(
	`href="/register" class="pill pill-line">Бүртгүүлэх`, `href="/register" class="pill pill-line">Нэвтрэх`,
	`href="/register" class="pill">Бүртгүүлэх`, `href="/players" class="pill">Тоглогчид`,
)

func (s *Server) home(c fiber.Ctx) error {
	file, err := fs.ReadFile(s.Templates, "index.html")
	if err != nil {
		return err
	}
	// Share previews need absolute URLs.
	page := strings.ReplaceAll(string(file), "%BASE_URL%", s.BaseURL)
	if !rules.RoleRequired {
		page = noRoleCopy.Replace(page)
	}
	if !rules.MonthsRequired {
		page = noMonthsCopy.Replace(page)
	}
	if !rules.MembershipRequired && !rules.RoleRequired && !rules.MonthsRequired {
		page = noMemberCopy.Replace(page)
	}
	player, _ := s.Current(c)
	closeAt := s.closeAt()
	if !s.Now().Before(closeAt) {
		page = strings.Replace(page, heroOpen, `<b>Бүртгэл хаагдсан</b>`, 1)
		page = closedCopy.Replace(page)
		if player == nil {
			page = closedLinks.Replace(page)
		}
	}
	page = strings.NewReplacer("%CLOSE_AT%", rules.CloseText(closeAt), "%CLOSE_ISO%", closeAt.In(rules.Zone).Format("2006-01-02T15:04-07:00")).Replace(page)
	matches, err := s.homeMatchesHTML()
	if err != nil {
		return err
	}
	page = withHomeMatches(page, matches)
	c.Type("html")
	if player != nil {
		page = loggedInLinks.Replace(page)
	}
	return c.SendString(page)
}

func (s *Server) htmx(c fiber.Ctx) error {
	file, err := fs.ReadFile(s.Templates, "static/htmx.min.js")
	if err != nil {
		return err
	}
	c.Type("js")
	return c.Send(file)
}
