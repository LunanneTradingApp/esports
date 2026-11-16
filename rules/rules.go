// Package rules holds the tournament's registration rules.
package rules

import (
	"crypto/rand"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// TournamentSlug names this cup's row in the tournaments table; new tournament-scoped tables point at it.
	TournamentSlug = "cs2-cup-2026"
	TournamentName = "LUNANNE CS2 CUP 2026"
	GameCS2        = "cs2"

	Fee = 50000

	StatusIneligible = "ineligible"
	StatusEligible   = "eligible"
	StatusPaid       = "paid"
	StatusCompleted  = "completed"

	// CodePattern finds a pay code in a lowercased bank description; \b keeps words like "esports" from matching.
	CodePattern = `\be[ac-hj-np-z1-9]{6}\b`
	RegionOther = "Other"

	// RequiredRole is the Discord role a player must hold to register.
	RequiredRole = "1351199999278579845"
	// MemberMonths is how long a player must have been in the Discord server.
	MemberMonths = 2
	// DraftRole opens the draft room; it is granted once the fee is paid.
	DraftRole = "1567876557853171733"

	// ReviewOK and ReviewSuspect are the organizers' verdicts on a player's Steam account and rank; "" is not checked yet.
	ReviewOK      = "ok"
	ReviewSuspect = "suspect"
	// LevelMin and LevelMax bound the draft skill rating.
	LevelMin = 1
	LevelMax = 10
	// LevelUnknown is the level "?": the organizers checked the player but found no rank to go by.
	// The player still drafts, shows as "?" and adds nothing to a team's total.
	LevelUnknown = 0
	// TeamSize is how many players a drafted team has.
	TeamSize = 5

	// No B, so a code never starts "EB".
	codeAlphabet = "ACDEFGHJKLMNPQRSTUVWXYZ123456789"

	// DraftChannel and DraftEventURL come from the organizers; empty hides them on the success screen.
	DraftChannel  = "🎯 │ CS2 CUP 2026 Draft"
	DraftEventURL = "https://discord.com/events/1039783402737516584/1568254667807264789"
)

var (
	Open = mustTime("2026-11-04T00:00:00+08:00")
	// Close seeds the tournament row's CloseAt, which organizers then move on the admin page; exclusive.
	Close = mustTime("2026-11-16T00:00:00+08:00")
	// Zone is the organizers' clock, for times people read and type.
	Zone = time.FixedZone("+08:00", 8*60*60)

	steamURL = regexp.MustCompile(`^https://steamcommunity\.com/(id/[A-Za-z0-9_-]+|profiles/\d{17})/?$`)
)

// CloseText is how the site writes a close time, like "11.16, 19:00"; a midnight close reads as the
// last minute of the day before, so 11.16 00:00 is "11.15, 23:59".
func CloseText(t time.Time) string {
	t = t.In(Zone)
	if t.Hour() == 0 && t.Minute() == 0 {
		t = t.Add(-time.Minute)
	}
	return t.Format("01.02, 15:04")
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}

	return t
}

// Region stores Name; Label and Covers are what players read.
type Region struct{ Name, Label, Covers string }

var Regions = []Region{
	{"Mongolia", "Монгол", "Монгол Улс"},
	{"East Asia", "Зүүн Ази", "Өмнөд Солонгос, Япон, Хятад, Тайвань, Хонконг"},
	{"Southeast Asia and Oceania", "Зүүн өмнөд Ази, Далайн орнууд", "Сингапур, Малайз, Тайланд, Вьетнам, Филиппин, Индонез, Австрали, Шинэ Зеланд"},
	{"Central Asia and Russia", "Төв Ази, Орос", "Казахстан, Узбекстан, Киргиз, Орос"},
	{"Europe", "Европ", "Европын бүх улс, Турк"},
	{"North America", "Хойд Америк", "АНУ, Канад"},
	{RegionOther, "Бусад", "Бусад улс, доор улсаа бичнэ үү"},
}

type Details struct {
	SteamURL string
	Abroad   bool
	Region   string
	Country  string
}

// RoleRequired gates eligibility on RequiredRole; main sets it from REQUIRE_ANGEL_ROLE.
var RoleRequired = true

// MonthsRequired gates eligibility on MemberMonths of membership; main sets it from REQUIRE_TWO_MONTH_MEMBERSHIP.
var MonthsRequired = true

// MembershipRequired gates eligibility on being in the Discord server; main sets it from REQUIRE_SERVER_MEMBERSHIP.
// Turning it off only lets non-members through when RoleRequired and MonthsRequired are off too, since both need membership.
var MembershipRequired = true

// IsEligible requires the role when RoleRequired, server membership when MembershipRequired,
// and MemberMonths of it as of now when MonthsRequired; an organizer override always passes.
func IsEligible(joinedAt *time.Time, hasRole, override bool, now time.Time) bool {
	switch {
	case override:
		return true
	case RoleRequired && !hasRole:
		return false
	case joinedAt == nil:
		return !MembershipRequired && !MonthsRequired
	}
	return !MonthsRequired || !joinedAt.After(now.AddDate(0, -MemberMonths, 0))
}

func NewPayCode() (string, error) {
	code := []byte("E")
	for range 6 {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeAlphabet))))
		if err != nil {
			return "", err
		}
		code = append(code, codeAlphabet[n.Int64()])
	}
	return string(code), nil
}

// NormalizeSteamURL makes one Steam account always store as the same string.
func NormalizeSteamURL(s string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), "/")
}

// ValidateDetails returns Mongolian messages keyed by field; empty means valid.
func ValidateDetails(d Details) map[string]string {
	errs := map[string]string{}
	if !steamURL.MatchString(d.SteamURL) {
		errs["SteamURL"] = "Steam profile URL буруу байна. Жишээ: https://steamcommunity.com/id/нэр"
	}
	if !d.Abroad {
		return errs
	}
	known := slices.ContainsFunc(Regions, func(r Region) bool { return r.Name == d.Region })
	switch {
	case !known:
		errs["Region"] = "Region сонгоно уу."
	case d.Region == RegionOther && d.Country == "":
		errs["Country"] = "Аль улсаас оролцож байгаагаа бичнэ үү."
	}
	return errs
}

// DraftReady reports whether a player can go into the draft: registration done, account checked and a level set ("?" counts).
func DraftReady(status, review string, level *int) bool {
	return status == StatusCompleted && review == ReviewOK && level != nil
}

// RegionLabel is what players read for a stored region name; "" or Mongolia reads as Mongolia.
func RegionLabel(abroad bool, name, country string) string {
	if !abroad {
		return Regions[0].Label
	}
	if name == RegionOther && country != "" {
		return country
	}
	for _, r := range Regions {
		if r.Name == name {
			return r.Label
		}
	}
	return name
}
