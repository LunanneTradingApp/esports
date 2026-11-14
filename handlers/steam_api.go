package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"lunanne-esports/models"

	"github.com/rs/zerolog/log"
)

// steamAPI is a var so tests can point it at a fake Steam Web API.
var steamAPI = "https://api.steampowered.com"

// steamPause spaces the per-player calls so a full refresh stays far below Steam's rate limit.
var steamPause = 300 * time.Millisecond

const (
	steamBatch = 100 // GetPlayerSummaries and GetPlayerBans take at most 100 IDs a call
	cs2AppID   = 730
)

var steamProfile = regexp.MustCompile(`^https://steamcommunity\.com/(id|profiles)/([^/]+)$`)

// steamColumns are the Player fields a refresh writes; the guarded update touches nothing else.
var steamColumns = []string{
	"SteamID", "SteamName", "SteamAvatar", "SteamPublic", "SteamSince", "SteamCountry",
	"VACBans", "GameBans", "DaysSinceBan", "CommunityBanned", "EconomyBan", "SteamCheckedAt",
}

type steamSummary struct {
	SteamID    string `json:"steamid"`
	Name       string `json:"personaname"`
	Avatar     string `json:"avatarmedium"`
	Visibility int    `json:"communityvisibilitystate"` // 3 is public
	Created    int64  `json:"timecreated"`
	Country    string `json:"loccountrycode"`
}

type steamBan struct {
	SteamID          string `json:"SteamId"`
	CommunityBanned  bool
	NumberOfVACBans  int
	DaysSinceLastBan int
	NumberOfGameBans int
	EconomyBan       string
}

// RefreshSteam fetches profile, ban and CS2 playtime data for every player with a Steam URL.
// It is meant to run in the background at startup; a failed lookup keeps the previous data.
func (s *Server) RefreshSteam() {
	if s.SteamKey == "" {
		log.Info().Msg("STEAM_API_KEY not set; skipping Steam refresh")
		return
	}
	var players []models.Player
	if err := s.DB.Where("steam_url IS NOT NULL").Find(&players).Error; err != nil {
		log.Error().Err(err).Msg("Steam refresh query failed")
		return
	}
	updated := s.refreshSteam(players)
	log.Info().Int("players", len(players)).Int("updated", updated).Msg("Steam info refreshed")
}

// refreshSteamPlayer refreshes one player, such as right after they log in with Steam.
func (s *Server) refreshSteamPlayer(id uint) {
	if s.SteamKey == "" {
		return
	}
	var p models.Player
	if err := s.DB.First(&p, id).Error; err != nil || p.SteamURL == nil {
		return
	}
	s.refreshSteam([]models.Player{p})
}

// refreshSteam returns how many players it updated.
func (s *Server) refreshSteam(players []models.Player) int {
	ids := map[uint]string{}
	var all []string
	for _, p := range players {
		id, err := s.steamID(*p.SteamURL)
		if err != nil {
			log.Warn().Err(err).Str("discord_id", p.DiscordID).Str("steam_url", *p.SteamURL).Msg("Steam ID lookup failed")
			continue
		}
		ids[p.ID] = id
		all = append(all, id)
	}

	summaries, err := s.steamSummaries(all)
	if err != nil {
		log.Error().Err(err).Msg("Steam summaries failed")
		return 0
	}
	bans, err := s.steamBans(all)
	if err != nil {
		log.Error().Err(err).Msg("Steam bans failed")
		return 0
	}

	updated := 0
	for _, p := range players {
		id, ok := ids[p.ID]
		if !ok {
			continue
		}
		now := s.Now()
		info := models.Player{SteamID: id, SteamCheckedAt: &now}
		columns := slices.Clone(steamColumns)
		if sum, ok := summaries[id]; ok {
			info.SteamName, info.SteamAvatar, info.SteamCountry = sum.Name, sum.Avatar, sum.Country
			info.SteamPublic = sum.Visibility == 3
			if sum.Created > 0 {
				since := time.Unix(sum.Created, 0)
				info.SteamSince = &since
			}
		}
		if ban, ok := bans[id]; ok {
			info.VACBans, info.GameBans, info.DaysSinceBan = ban.NumberOfVACBans, ban.NumberOfGameBans, ban.DaysSinceLastBan
			info.CommunityBanned, info.EconomyBan = ban.CommunityBanned, ban.EconomyBan
		}
		// A failed call leaves its columns out, so a rate-limited run keeps the last good values.
		if total, recent, err := s.steamCS2(id); err == nil {
			info.CS2Minutes, info.CS2RecentMinutes = total, recent
			columns = append(columns, "CS2Minutes", "CS2RecentMinutes")
		} else {
			log.Warn().Err(err).Str("steam_id", id).Msg("Steam owned games failed")
		}
		if level, err := s.steamLevel(id); err == nil {
			info.SteamLevel = level
			columns = append(columns, "SteamLevel")
		} else {
			log.Warn().Err(err).Str("steam_id", id).Msg("Steam level failed")
		}

		// The URL guard skips a player who switched Steam accounts while this ran.
		res := s.DB.Model(&models.Player{}).Where("id = ? AND steam_url = ?", p.ID, *p.SteamURL).Select(columns).Updates(&info)
		if res.Error != nil {
			log.Error().Err(res.Error).Str("discord_id", p.DiscordID).Msg("Steam info save failed")
		} else if res.RowsAffected > 0 {
			updated++
		}
		time.Sleep(steamPause)
	}
	return updated
}

// steamID returns the 64-bit Steam ID a stored profile URL points at, resolving custom /id/ names.
func (s *Server) steamID(profile string) (string, error) {
	m := steamProfile.FindStringSubmatch(profile)
	if m == nil {
		return "", errSteam("unrecognised profile URL")
	}
	if m[1] == "profiles" {
		return m[2], nil
	}
	var out struct {
		Response struct {
			Success int    `json:"success"`
			SteamID string `json:"steamid"`
		} `json:"response"`
	}
	if err := s.steamGet("/ISteamUser/ResolveVanityURL/v1/", url.Values{"vanityurl": {m[2]}}, &out); err != nil {
		return "", err
	}
	if out.Response.Success != 1 {
		return "", errSteam("custom URL not found")
	}
	return out.Response.SteamID, nil
}

func (s *Server) steamSummaries(ids []string) (map[string]steamSummary, error) {
	found := map[string]steamSummary{}
	for batch := range slices.Chunk(ids, steamBatch) {
		var out struct {
			Response struct {
				Players []steamSummary `json:"players"`
			} `json:"response"`
		}
		if err := s.steamGet("/ISteamUser/GetPlayerSummaries/v2/", url.Values{"steamids": {strings.Join(batch, ",")}}, &out); err != nil {
			return nil, err
		}
		for _, p := range out.Response.Players {
			found[p.SteamID] = p
		}
	}
	return found, nil
}

func (s *Server) steamBans(ids []string) (map[string]steamBan, error) {
	found := map[string]steamBan{}
	for batch := range slices.Chunk(ids, steamBatch) {
		var out struct {
			Players []steamBan `json:"players"`
		}
		if err := s.steamGet("/ISteamUser/GetPlayerBans/v1/", url.Values{"steamids": {strings.Join(batch, ",")}}, &out); err != nil {
			return nil, err
		}
		for _, p := range out.Players {
			found[p.SteamID] = p
		}
	}
	return found, nil
}

// steamCS2 returns total and two-week CS2 minutes, both nil when game details are private.
func (s *Server) steamCS2(id string) (*int, *int, error) {
	var out struct {
		Response struct {
			GameCount *int `json:"game_count"`
			Games     []struct {
				AppID    int `json:"appid"`
				Forever  int `json:"playtime_forever"`
				TwoWeeks int `json:"playtime_2weeks"`
			} `json:"games"`
		} `json:"response"`
	}
	q := url.Values{"steamid": {id}, "include_played_free_games": {"1"}}
	if err := s.steamGet("/IPlayerService/GetOwnedGames/v1/", q, &out); err != nil {
		return nil, nil, err
	}
	if out.Response.GameCount == nil {
		return nil, nil, nil // private: Steam returns an empty response
	}
	total, recent := 0, 0
	for _, g := range out.Response.Games {
		if g.AppID == cs2AppID {
			total, recent = g.Forever, g.TwoWeeks
		}
	}
	return &total, &recent, nil
}

func (s *Server) steamLevel(id string) (*int, error) {
	var out struct {
		Response struct {
			Level *int `json:"player_level"`
		} `json:"response"`
	}
	if err := s.steamGet("/IPlayerService/GetSteamLevel/v1/", url.Values{"steamid": {id}}, &out); err != nil {
		return nil, err
	}
	return out.Response.Level, nil
}

func (s *Server) steamGet(path string, q url.Values, out any) error {
	q.Set("key", s.SteamKey)
	res, err := steamHTTP.Get(steamAPI + path + "?" + q.Encode())
	if err != nil {
		// Drop the *url.Error wrapper: its text includes the URL, which carries the key.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return fmt.Errorf("steam %s: %w", path, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("steam %s: status %d", path, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
}

