package handlers

import (
	"time"

	"lunanne-esports/models"
)

// The organizer's check that a loaded match's server is reporting to the site: next to each console line, the
// server's last word, or a warning when it has gone quiet or never spoke.

const (
	// linkLoading is how long a match just loaded on the server may stay silent before the page warns.
	linkLoading = time.Minute
	// linkQuiet is how long a reporting server may stay silent before the page warns; a live round has kills
	// and round ends well inside it, a warmup has none, which the page says.
	linkQuiet = 2 * time.Minute
)

// liveLink is a ready match's connection to its server.
type liveLink struct {
	State                 string // "", "loading", "waiting", "live" or "quiet"
	Phase                 string // the live state's phase: "veto" (warmup), "live" or "done"
	Round, Score1, Score2 int    // Round is the round being played
	Paused                bool
	At                    time.Time // when the server last reported
	Served                time.Time // when the server loaded the match
}

// liveLinks are the connections of the given matches, by match.
func (s *Server) liveLinks(ids []uint) (map[uint]liveLink, error) {
	out := map[uint]liveLink{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []models.LiveMatch
	if err := s.DB.Where("match_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	var vetos []models.MatchVeto
	if err := s.DB.Where("match_id IN ? AND served_at IS NOT NULL", ids).Find(&vetos).Error; err != nil {
		return nil, err
	}
	served := map[uint]time.Time{}
	for _, v := range vetos {
		served[v.MatchID] = *v.ServedAt
	}
	live := map[uint]models.LiveMatch{}
	for _, r := range rows {
		live[r.MatchID] = r
	}
	now := s.Now()
	for _, id := range ids {
		l := liveLink{Served: served[id]}
		r, heard := live[id]
		heard = heard && r.Phase != "" && !r.HeardAt.IsZero() && !r.HeardAt.Before(l.Served)
		switch {
		case heard:
			l.Phase, l.Score1, l.Score2, l.Paused, l.At = r.Phase, r.Score1, r.Score2, r.Paused, r.HeardAt
			l.Round = r.Round + 1
			l.State = "live"
			if now.Sub(r.HeardAt) > linkQuiet {
				l.State = "quiet"
			}
		case !l.Served.IsZero() && now.Sub(l.Served) < linkLoading:
			l.State = "loading"
		case !l.Served.IsZero():
			l.State = "waiting"
		}
		out[id] = l
	}
	return out, nil
}
