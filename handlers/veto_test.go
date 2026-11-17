package handlers

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"lunanne-esports/models"

	"gorm.io/gorm"
)

// vetoCup is a two-team cup whose final is best of bo, with a live token; it returns the final, the token,
// the organizer's cookie and CSRF token.
func vetoCup(t *testing.T, bo string) (*testServer, matchView, string, *http.Cookie, string) {
	t.Helper()
	ts := newTestServer(t)
	m, token, cookie := ts.matchzyCup(t, bo)
	var session models.Session
	if err := ts.DB.Where("token_hash = ?", hashToken(cookie.Value)).First(&session).Error; err != nil {
		t.Fatal(err)
	}
	return ts, m, token, cookie, session.CSRFToken
}

// vetoOf is the match's veto as the site reads it now.
func (ts *testServer) vetoOf(t *testing.T, id uint) *vetoView {
	t.Helper()
	b := ts.bracketState(t)
	m := b.findMatch(id)
	var v *vetoView
	if err := ts.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		v, err = ts.loadVeto(tx, m)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return v
}

// move makes one veto step for side as a captain would.
func (ts *testServer) move(t *testing.T, id uint, side, n int, choice string) error {
	t.Helper()
	b := ts.bracketState(t)
	m := b.findMatch(id)
	return ts.DB.Transaction(func(tx *gorm.DB) error {
		if _, err := ts.loadVeto(tx, m); err != nil {
			return err
		}
		return ts.vetoMove(tx, m, side, n, choice, "captain")
	})
}

type vetoMv struct {
	side   int
	choice string
}

func (ts *testServer) moves(t *testing.T, id uint, from int, mv ...vetoMv) {
	t.Helper()
	for i, x := range mv {
		if err := ts.move(t, id, x.side, from+i, x.choice); err != nil {
			t.Fatalf("step %d %v: %v", from+i, x, err)
		}
	}
}

var bo1Bans = []vetoMv{{1, "de_ancient"}, {2, "de_anubis"}, {1, "de_cache"}, {2, "de_dust2"}, {1, "de_inferno"}, {2, "de_mirage"}}

func TestVetoBestOfOneCore(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	v := ts.vetoOf(t, m.ID)
	if v == nil || v.Done || v.Turn == nil || *v.Turn != (vetoTurn{1, "ban"}) || len(v.Left) != 7 {
		t.Fatalf("fresh veto %+v", v)
	}
	ts.moves(t, m.ID, 0, bo1Bans...)
	v = ts.vetoOf(t, m.ID)
	if !v.Done || v.Turn != nil || !slices.Equal(v.Left, []string{"de_nuke"}) {
		t.Fatalf("done veto %+v", v)
	}
	maps, sides := v.MatchZy()
	if !slices.Equal(maps, []string{"de_nuke"}) || !slices.Equal(sides, []string{"knife"}) {
		t.Fatalf("matchzy %v %v", maps, sides)
	}
}

func TestVetoBestOfThreeCore(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	ts.moves(t, m.ID, 0, vetoMv{1, "de_ancient"}, vetoMv{2, "de_anubis"}, vetoMv{1, "de_mirage"}, vetoMv{2, "ct"},
		vetoMv{2, "de_nuke"}, vetoMv{1, "t"}, vetoMv{1, "de_cache"}, vetoMv{2, "de_dust2"})
	v := ts.vetoOf(t, m.ID)
	maps, sides := v.MatchZy()
	if !v.Done || !slices.Equal(maps, []string{"de_mirage", "de_nuke", "de_inferno"}) || !slices.Equal(sides, []string{"team2_ct", "team1_t", "knife"}) {
		t.Fatalf("bo3 %+v: %v %v", v, maps, sides)
	}
	if s := v.Steps[3]; s.Action != "side" || s.Map != "de_mirage" || s.Choice != "ct" || s.Side != 2 {
		t.Fatalf("side step %+v", s)
	}
}

func TestVetoMoveRefused(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	if err := ts.move(t, m.ID, 2, 0, "de_ancient"); !errors.Is(err, errNotYourTurn) {
		t.Fatalf("wrong side: %v", err)
	}
	if err := ts.move(t, m.ID, 1, 1, "de_ancient"); !errors.Is(err, errConflict) {
		t.Fatalf("future step: %v", err)
	}
	for _, bad := range []string{"de_train", "ct", ""} {
		if err := ts.move(t, m.ID, 1, 0, bad); !errors.Is(err, errConflict) {
			t.Fatalf("ban %q: %v", bad, err)
		}
	}
	ts.moves(t, m.ID, 0, vetoMv{1, "de_ancient"})
	if err := ts.move(t, m.ID, 1, 0, "de_anubis"); !errors.Is(err, errConflict) {
		t.Fatalf("repeated step: %v", err)
	}
	if err := ts.move(t, m.ID, 2, 1, "de_ancient"); !errors.Is(err, errConflict) {
		t.Fatalf("used map: %v", err)
	}
	ts.moves(t, m.ID, 1, vetoMv{2, "de_anubis"}, vetoMv{1, "de_mirage"})
	if err := ts.move(t, m.ID, 2, 3, "de_nuke"); !errors.Is(err, errConflict) {
		t.Fatalf("map on a side step: %v", err)
	}
	var n int64
	ts.DB.Model(&models.VetoStep{}).Where("match_id = ?", m.ID).Count(&n)
	if n != 3 {
		t.Fatalf("steps %d", n)
	}
}

func TestVetoDeadline(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	now := ts.Now()
	at := now.Add(15 * time.Minute)
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", at)
	v := ts.vetoOf(t, m.ID)
	if v.Deadline == nil || !v.Deadline.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("deadline %v", v.Deadline)
	}
	ts.moves(t, m.ID, 0, bo1Bans[0])
	ts.Now = func() time.Time { return now.Add(11 * time.Minute) }
	v = ts.vetoOf(t, m.ID)
	if !v.Done || len(v.Steps) != 6 || v.Steps[0].By != "captain" {
		t.Fatalf("after deadline %+v", v)
	}
	// Random picks the first map left each time.
	want := []string{"de_anubis", "de_cache", "de_dust2", "de_inferno", "de_mirage"}
	for i, s := range v.Steps[1:] {
		if s.By != "random" || s.Map != want[i] || s.Side != 2-i%2 {
			t.Fatalf("random step %d %+v", i+1, s)
		}
	}

	// A start long after the veto opened: ten minutes before it.
	ts2, m2, _, _, _ := vetoCup(t, "1")
	at2 := ts2.Now().Add(time.Hour)
	ts2.DB.Model(&models.Match{}).Where("id = ?", m2.ID).Update("scheduled_at", at2)
	if v := ts2.vetoOf(t, m2.ID); v.Deadline == nil || !v.Deadline.Equal(at2.Add(-10*time.Minute)) {
		t.Fatalf("deadline %v", v.Deadline)
	}

	// No start time: no deadline, nothing random.
	ts3, m3, _, _, _ := vetoCup(t, "1")
	ts3.vetoOf(t, m3.ID)
	start := ts3.Now()
	ts3.Now = func() time.Time { return start.Add(24 * time.Hour) }
	if v := ts3.vetoOf(t, m3.ID); v.Deadline != nil || len(v.Steps) != 0 {
		t.Fatalf("no start time %+v", v)
	}
}

func TestVetoTeamsChanged(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ts.moves(t, m.ID, 0, bo1Bans[:2]...)
	start := ts.Now()
	ts.Now = func() time.Time { return start.Add(time.Minute) }
	// The sides swap: the steps were made for another pairing.
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Updates(map[string]any{"team1_id": m.Team2.ID, "team2_id": m.Team1.ID})
	v := ts.vetoOf(t, m.ID)
	if v == nil || len(v.Steps) != 0 || v.N != 0 {
		t.Fatalf("new teams %+v", v)
	}
	var row models.MatchVeto
	ts.DB.Where("match_id = ?", m.ID).First(&row)
	if row.Team1ID != m.Team2.ID || !row.OpenedAt.Equal(start.Add(time.Minute)) {
		t.Fatalf("row %+v", row)
	}
}

func TestVetoNotForEveryMatch(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("best_of", 5)
	if v := ts.vetoOf(t, m.ID); v != nil {
		t.Fatalf("bo5 %+v", v)
	}
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Updates(map[string]any{"best_of": 1, "team2_id": nil})
	if v := ts.vetoOf(t, m.ID); v != nil {
		t.Fatalf("one team %+v", v)
	}
}

// The live site leaves Server.Random nil: random steps still work.
func TestVetoRandomWithoutTestSource(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	ts.Random = nil
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", ts.Now())
	ts.vetoOf(t, m.ID)
	start := ts.Now()
	ts.Now = func() time.Time { return start.Add(11 * time.Minute) }
	if v := ts.vetoOf(t, m.ID); !v.Done || len(v.Steps) != 8 {
		t.Fatalf("random veto %+v", v)
	}
}
