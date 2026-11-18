package handlers

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
)

// The veto as ESL Pro Tour's (FACEIT's «EPT veto»): the higher seed first chooses whether to be team A, who
// starts, or team B; then in a best of one A removes one map, B two, A two and B one, and the last map is played.
func TestVetoEPTBestOfOne(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	hi := vetoChooser(&m)
	lo := 3 - hi
	if hi != 1 {
		t.Fatalf("the test cup's higher seed is team %d; bo1Bans assumes team 1", hi)
	}
	v := ts.vetoOf(t, m.ID)
	if v.Turn == nil || *v.Turn != (vetoTurn{hi, "order"}) || len(v.Left) != 7 {
		t.Fatalf("fresh veto %+v", v.Turn)
	}
	if err := ts.move(t, m.ID, lo, 0, "first"); !errors.Is(err, errNotYourTurn) {
		t.Fatalf("the lower seed chose the order: %v", err)
	}
	for _, bad := range []string{"de_ancient", "ct", ""} {
		if err := ts.move(t, m.ID, hi, 0, bad); !errors.Is(err, errConflict) {
			t.Fatalf("order %q: %v", bad, err)
		}
	}
	// The higher seed goes second: the other team is A.
	ts.moves(t, m.ID, 0, vetoMv{hi, "second"})
	want := []int{lo, hi, hi, lo, lo, hi}
	maps := []string{"de_ancient", "de_anubis", "de_cache", "de_dust2", "de_inferno", "de_mirage"}
	for i, side := range want {
		v := ts.vetoOf(t, m.ID)
		if v.Turn == nil || *v.Turn != (vetoTurn{side, "ban"}) {
			t.Fatalf("ban %d: turn %+v, want team %d", i+1, v.Turn, side)
		}
		ts.moves(t, m.ID, i+1, vetoMv{side, maps[i]})
	}
	v = ts.vetoOf(t, m.ID)
	if got, _ := v.MatchZy(); !v.Done || !slices.Equal(got, []string{"de_nuke"}) {
		t.Fatalf("done %+v %v", v, got)
	}
	// The board numbers the bans 1–6; the order choice is not one of them.
	for _, c := range v.Cards() {
		if c.Map == "de_ancient" && c.N != 1 || c.Map == "de_mirage" && c.N != 6 {
			t.Fatalf("card %+v", c)
		}
	}
}

// In a best of three the higher seed chooses the order too; the rest is unchanged: ban, ban, pick (the other
// team's side), pick (the other team's side), ban, ban, the decider.
func TestVetoEPTBestOfThree(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "3")
	hi := vetoChooser(&m)
	lo := 3 - hi
	ts.moves(t, m.ID, 0, vetoMv{hi, "first"}, vetoMv{hi, "de_ancient"}, vetoMv{lo, "de_anubis"}, vetoMv{hi, "de_mirage"}, vetoMv{lo, "ct"},
		vetoMv{lo, "de_nuke"}, vetoMv{hi, "t"}, vetoMv{hi, "de_cache"}, vetoMv{lo, "de_dust2"})
	v := ts.vetoOf(t, m.ID)
	maps, sides := v.MatchZy()
	if !v.Done || !slices.Equal(maps, []string{"de_mirage", "de_nuke", "de_inferno"}) ||
		!slices.Equal(sides, []string{fmt.Sprintf("team%d_ct", lo), fmt.Sprintf("team%d_t", hi), "knife"}) {
		t.Fatalf("bo3 %v %v", maps, sides)
	}
	// The board numbers the bans and picks 1–6: neither the order choice nor the side choices count.
	want := map[string]int{"de_ancient": 1, "de_anubis": 2, "de_mirage": 3, "de_nuke": 4, "de_cache": 5, "de_dust2": 6, "de_inferno": 0}
	for _, c := range v.Cards() {
		if c.N != want[c.Map] {
			t.Errorf("%s numbered %d, want %d", c.Map, c.N, want[c.Map])
		}
	}
}

// Past the deadline the site makes the order choice at random too, and the rest after it.
func TestVetoEPTDeadlineChoosesOrder(t *testing.T) {
	ts, m, _, _, _ := vetoCup(t, "1")
	now := ts.Now()
	ts.DB.Model(&models.Match{}).Where("id = ?", m.ID).Update("scheduled_at", now.Add(15*time.Minute))
	ts.vetoOf(t, m.ID)
	ts.Now = func() time.Time { return now.Add(11 * time.Minute) }
	v := ts.vetoOf(t, m.ID)
	if !v.Done || len(v.Steps) != 7 || v.Steps[0].Action != "order" || (v.Steps[0].Choice != "first" && v.Steps[0].Choice != "second") || v.Steps[0].By != "random" {
		t.Fatalf("random veto %+v", v.Steps)
	}
}

// The higher seed's captain sees the two order buttons; the other captain sees whose choice it is.
func TestVetoEPTOrderButtons(t *testing.T) {
	ts, m, _, cookie, _ := vetoCup(t, "1")
	page := body(t, ts.get(t, fmt.Sprintf("/matches/%d", m.ID), cookie))
	for _, want := range []string{`name="choice" value="first"`, `name="choice" value="second"`, "Эхэлж хасах", "Хоёрдугаарт хасах", "хасах дарааллаа сонгоно"} {
		if !strings.Contains(page, want) {
			t.Errorf("order step page lacks %q", want)
		}
	}
}
