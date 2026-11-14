package rules

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func TestIsEligible(t *testing.T) {
	now := *at("2026-11-05T12:00:00+08:00")
	cases := []struct {
		name     string
		joined   *time.Time
		hasRole  bool
		override bool
		want     bool
	}{
		{"not a member", nil, false, false, false},
		{"exactly two months", at("2026-09-05T12:00:00+08:00"), true, false, true},
		{"one second short", at("2026-09-05T12:00:01+08:00"), true, false, false},
		{"one second short in UTC", at("2026-09-05T04:00:01Z"), true, false, false},
		{"no role", at("2026-09-05T12:00:00+08:00"), false, false, false},
		{"late with override", at("2026-10-20T00:00:00+08:00"), false, true, true},
		{"not a member with override", nil, false, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsEligible(c.joined, c.hasRole, c.override, now); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestNewPayCode(t *testing.T) {
	format := regexp.MustCompile(`^E[ACDEFGHJKLMNPQRSTUVWXYZ123456789]{6}$`)
	pattern := regexp.MustCompile("^" + CodePattern + "$")
	for range 1000 {
		code, err := NewPayCode()
		if err != nil {
			t.Fatal(err)
		}
		if !format.MatchString(code) {
			t.Fatalf("bad code %q", code)
		}
		if !pattern.MatchString(strings.ToLower(code)) {
			t.Fatalf("CodePattern misses %q", code)
		}
	}
}

func TestValidateDetails(t *testing.T) {
	good := "https://steamcommunity.com/id/bat"
	cases := []struct {
		name  string
		in    Details
		field string
	}{
		{"mongolia", Details{SteamURL: good}, ""},
		{"profile with slash", Details{SteamURL: "https://steamcommunity.com/profiles/76561198000000000/"}, ""},
		{"http", Details{SteamURL: "http://steamcommunity.com/id/bat"}, "SteamURL"},
		{"other host", Details{SteamURL: "https://evil.com/id/bat"}, "SteamURL"},
		{"short profile", Details{SteamURL: "https://steamcommunity.com/profiles/123"}, "SteamURL"},
		{"empty", Details{}, "SteamURL"},
		{"abroad no region", Details{SteamURL: good, Abroad: true}, "Region"},
		{"abroad bad region", Details{SteamURL: good, Abroad: true, Region: "Mars"}, "Region"},
		{"other no country", Details{SteamURL: good, Abroad: true, Region: RegionOther}, "Country"},
		{"europe", Details{SteamURL: good, Abroad: true, Region: "Europe"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			errs := ValidateDetails(c.in)
			if c.field == "" {
				if len(errs) != 0 {
					t.Fatalf("unexpected %v", errs)
				}
				return
			}
			if errs[c.field] == "" {
				t.Fatalf("want %s error, got %v", c.field, errs)
			}
		})
	}
}

func TestNormalizeSteamURL(t *testing.T) {
	cases := map[string]string{
		"https://steamcommunity.com/id/Bat/":  "https://steamcommunity.com/id/bat",
		" https://steamcommunity.com/id/bat ": "https://steamcommunity.com/id/bat",
	}
	for in, want := range cases {
		if got := NormalizeSteamURL(in); got != want {
			t.Fatalf("%q: got %q", in, got)
		}
	}
}

func TestIsEligibleRoleNotRequired(t *testing.T) {
	RoleRequired = false
	defer func() { RoleRequired = true }()
	now := *at("2026-11-05T12:00:00+08:00")
	if !IsEligible(at("2026-09-05T12:00:00+08:00"), false, false, now) {
		t.Fatal("member without role should pass")
	}
	if IsEligible(at("2026-10-05T12:00:00+08:00"), false, false, now) {
		t.Fatal("new member should still fail")
	}
	if IsEligible(nil, false, false, now) {
		t.Fatal("non-member should still fail")
	}
}

func TestIsEligibleMonthsNotRequired(t *testing.T) {
	MonthsRequired = false
	defer func() { MonthsRequired = true }()
	now := *at("2026-11-05T12:00:00+08:00")
	if !IsEligible(at("2026-11-05T11:00:00+08:00"), true, false, now) {
		t.Fatal("new member with role should pass")
	}
	if IsEligible(nil, true, false, now) {
		t.Fatal("non-member should still fail")
	}
}

func TestIsEligibleMembershipNotRequired(t *testing.T) {
	MembershipRequired = false
	defer func() { MembershipRequired = true }()
	now := *at("2026-11-05T12:00:00+08:00")
	if IsEligible(nil, false, false, now) {
		t.Fatal("non-member should fail while the role is required")
	}
	RoleRequired = false
	defer func() { RoleRequired = true }()
	if IsEligible(nil, false, false, now) {
		t.Fatal("non-member should fail while 2 months are required")
	}
	MonthsRequired = false
	defer func() { MonthsRequired = true }()
	if !IsEligible(nil, false, false, now) {
		t.Fatal("non-member should pass with every rule off")
	}
	if !IsEligible(at("2026-11-05T11:00:00+08:00"), false, false, now) {
		t.Fatal("new member should pass with every rule off")
	}
}
