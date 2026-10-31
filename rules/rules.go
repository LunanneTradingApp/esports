// Package rules holds the tournament's registration rules.
package rules

import (
	"crypto/rand"
	"math/big"
	"regexp"
	"slices"
	"time"
)

const (
	Fee = 50000

	StatusIneligible = "ineligible"
	StatusEligible   = "eligible"
	StatusPaid       = "paid"
	StatusCompleted  = "completed"

	// CodePattern finds a pay code in a lowercased bank description.
	CodePattern = "ln[a-hj-km-np-z2-9]{6}"
	RegionOther = "Other"

	codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

var (
	Open   = mustTime("2026-11-04T00:00:00+08:00")
	Cutoff = mustTime("2026-09-16T00:00:00+08:00") // exclusive: joined by end of 09-15
	Close  = mustTime("2026-11-16T00:00:00+08:00") // exclusive

	steamURL = regexp.MustCompile(`^https://steamcommunity\.com/(id/[A-Za-z0-9_-]+|profiles/\d{17})/?$`)
)

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

type Region struct{ Name, Covers string }

var Regions = []Region{
	{"East Asia", "South Korea, Japan, China, Taiwan, Hong Kong"},
	{"Southeast Asia and Oceania", "Singapore, Malaysia, Thailand, Vietnam, the Philippines, Indonesia, Australia, New Zealand"},
	{"Central Asia and Russia", "Kazakhstan, Uzbekistan, Kyrgyzstan, Russia"},
	{"Europe", "All European countries, including Turkey"},
	{"North America", "USA, Canada"},
	{RegionOther, "Anywhere else"},
}

type Details struct {
	SteamURL string
	Abroad   bool
	Region   string
	Country  string
}

// IsEligible applies the fixed membership cutoff; an organizer override always passes.
func IsEligible(joinedAt *time.Time, override bool) bool {
	if override {
		return true
	}
	return joinedAt != nil && joinedAt.Before(Cutoff)
}

func NewPayCode() (string, error) {
	code := []byte("LN")
	for range 6 {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeAlphabet))))
		if err != nil {
			return "", err
		}
		code = append(code, codeAlphabet[n.Int64()])
	}
	return string(code), nil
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
