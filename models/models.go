// Package models defines the database tables.
package models

import (
	"fmt"
	"time"
)

const (
	PaymentMatched  = "matched"
	PaymentReview   = "review"
	PaymentResolved = "resolved"
	// PaymentIgnored is a transfer with no known code and not the fee, kept so organizers can still find it.
	PaymentIgnored = "ignored"

	ReasonWrongAmount = "wrong_amount"
	ReasonUnknownCode = "unknown_code"
	ReasonDuplicate   = "duplicate"
	ReasonLate        = "late"
	ReasonEarly       = "early"
	ReasonIneligible  = "ineligible"
)

// Tournament is one event the site runs. Every new table for teams, the draft or matches
// carries a TournamentID, so the site can host more than one tournament later.
type Tournament struct {
	ID       uint   `gorm:"primaryKey"`
	Slug     string `gorm:"uniqueIndex;not null"`
	Name     string `gorm:"not null"`
	Game     string `gorm:"not null"`
	TeamSize int    `gorm:"not null"`
	// DraftTeams is how many teams the organizer last planned on the captains' form, chosen or empty, so a
	// team can wait for its captain before enough players have registered for it. The board shows at least
	// as many teams as the ready players make.
	DraftTeams int   `gorm:"not null;default:0"`
	Fee        int64 `gorm:"not null"`
	OpenAt     time.Time
	CloseAt    time.Time // exclusive
	// BracketDrawnAt is when the bracket was made by a shuffle draw; the bracket pages play the draw
	// for viewers in the first minute after it. Nil for a bracket seeded by level total.
	BracketDrawnAt *time.Time
	// LiveToken lets the game server's MatchZy plugin load matches and send their events; empty until an
	// organizer makes one.
	LiveToken string `gorm:"not null;default:''" json:"-"`
	// ServerAddress is the cup's game server as host:port, and ServerPassword its join password; a match's
	// players see both on its page once the veto is done. Empty until an organizer sets them.
	ServerAddress  string `gorm:"not null;default:''" json:"-"`
	ServerPassword string `gorm:"not null;default:''" json:"-"`
	// RelayAddress is a second way to the same server, host:port of a UDP relay on another network, for players
	// whose ISP takes a long road to ServerAddress (Univision's goes through Singapore). Same password. Empty
	// when there is none.
	RelayAddress string `gorm:"not null;default:''" json:"-"`
	// StreamURL is the cup's YouTube stream (a video link or a channel ID); match pages embed it while their
	// match is live. Empty when there is none.
	StreamURL string `gorm:"not null;default:''" json:"-"`
	// TeamsLockedAt is when an organizer locked team names and logos; nil while captains can change them.
	TeamsLockedAt *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// Team is one team in one tournament. A drafted team starts with its captain and fills up pick by pick.
type Team struct {
	ID           uint   `gorm:"primaryKey"`
	TournamentID uint   `gorm:"not null;uniqueIndex:idx_team_captain;uniqueIndex:idx_team_order"`
	Name         string `gorm:"not null;default:''"`
	// CaptainPlayerID is unique per tournament: one player captains at most one team.
	CaptainPlayerID uint `gorm:"not null;uniqueIndex:idx_team_captain"`
	// DraftOrder is the team's place in the first draft round, from 1, set when the wheel lands on its
	// captain; nil until then. SQLite lets many teams share NULL under the unique index.
	DraftOrder *int `gorm:"uniqueIndex:idx_team_order"`
	// Seed is the team's bracket position; nil until the bracket is made.
	Seed *int
	// ChanceRank is the team's place among the round-1 losers of the second-chance format, 1 = most rounds
	// won (ties drawn); nil for every other team and format.
	ChanceRank *int
	// WinRank is the team's place among the round-1 winners of the second-chance format, which seeds the
	// quarter-finals: 1 = the biggest win (ties drawn), a forfeit win last; nil for every other team and format.
	WinRank *int
	// LogoAt is when the team's current logo was approved; nil while the team has none. Its time is in the
	// logo's address, so a new logo is never served from a browser's cache of the old one.
	LogoAt *time.Time
	// VoiceURL is the team's private Discord voice channel (https://discord.com/channels/guild/channel); its
	// players get a button to it on their match pages. Empty until an organizer sets it.
	VoiceURL string `gorm:"not null;default:''" json:"-"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

// LogoURL is the address of the team's approved logo; "" when it has none.
func (t Team) LogoURL() string {
	if t.LogoAt == nil {
		return ""
	}
	return fmt.Sprintf("/teams/%d/logo.png?v=%d", t.ID, t.LogoAt.UnixMilli())
}

const (
	LogoPending  = "pending"
	LogoApproved = "approved"
	LogoRejected = "rejected"
)

// TeamLogo is a picture a captain uploaded for their team, already cut square and saved as PNG. A team has
// at most one of each status: the approved logo stays shown while a newer upload waits for an organizer.
type TeamLogo struct {
	ID     uint   `gorm:"primaryKey"`
	TeamID uint   `gorm:"not null;uniqueIndex:idx_logo_team_status"`
	Status string `gorm:"not null;uniqueIndex:idx_logo_team_status"`
	PNG    []byte `gorm:"not null"`
	// UploadedBy is the player who uploaded it.
	UploadedBy uint

	CreatedAt time.Time
	UpdatedAt time.Time
}

// TeamMember puts one player on one team. The unique index keeps a player on at most one team per tournament.
type TeamMember struct {
	ID           uint `gorm:"primaryKey"`
	TournamentID uint `gorm:"not null;uniqueIndex:idx_member_player"`
	TeamID       uint `gorm:"not null;index"`
	PlayerID     uint `gorm:"not null;uniqueIndex:idx_member_player"`
	// PickedRound is the draft round the player was picked in; 0 is the captain.
	PickedRound int `gorm:"not null;default:0"`

	CreatedAt time.Time
}

// WheelSpin is one spin of the captains' wheel: which team it landed on and which teams were on it,
// in the order drawn, so every viewer's wheel shows the same segments and stops on the same one.
type WheelSpin struct {
	ID           uint   `gorm:"primaryKey"`
	TournamentID uint   `gorm:"not null;index"`
	TeamID       uint   `gorm:"not null"`
	Order        int    `gorm:"not null"`
	Candidates   string `gorm:"not null"` // team IDs, comma-separated
	SpunBy       string
	SpunAt       time.Time
}

// DraftPick is one pick of the live draft, in order. An undone pick keeps its row with UndoneAt set,
// so the next pick reuses its number and the history stays.
type DraftPick struct {
	ID           uint `gorm:"primaryKey"`
	TournamentID uint `gorm:"not null;index"`
	Round        int  `gorm:"not null"`
	PickNo       int  `gorm:"not null"`
	TeamID       uint `gorm:"not null"`
	PlayerID     uint `gorm:"not null"`
	MadeBy       string
	MadeAt       time.Time
	UndoneAt     *time.Time
}

// Match states: pending waits for a team from an earlier match, ready can be played, done has a
// winner, and bye is a first-round slot with one team, who goes through without playing.
const (
	MatchPending = "pending"
	MatchReady   = "ready"
	MatchDone    = "done"
	MatchBye     = "bye"

	StageGroup   = "group"
	StagePlayoff = "playoff"
	// The second-chance format for 10 teams: round 1 (opening), the losers' second chance, then the playoff
	// with a third-place match.
	StageOpening = "opening"
	StageChance  = "chance"
	StageThird   = "third"
)

// Match is one series between two teams. Playoff matches name the match their winner goes to.
type Match struct {
	ID           uint   `gorm:"primaryKey"`
	TournamentID uint   `gorm:"not null;index"`
	Stage        string `gorm:"not null"`
	GroupNo      int    `gorm:"not null;default:0"` // 1, 2… in the group stage; 0 in the playoff
	Round        int    `gorm:"not null"`
	Position     int    `gorm:"not null"`
	Team1ID      *uint
	Team2ID      *uint
	NextMatchID  *uint
	NextSlot     int    `gorm:"not null;default:0"` // 1 or 2: which side of the next match the winner takes
	LoserMatchID *uint  // the match the loser goes to: a semi-final's loser plays for third place
	LoserSlot    int    `gorm:"not null;default:0"` // 1 or 2: which side of that match the loser takes
	BestOf       int    `gorm:"not null"`
	Status       string `gorm:"not null"`
	WinnerTeamID *uint
	ScheduledAt  *time.Time
	ReportedBy   string `gorm:"not null;default:''"`
	Note         string `gorm:"not null;default:''"` // why a result was changed or cleared

	CreatedAt time.Time
	UpdatedAt time.Time
}

// SlotTime is a planned start time for a match the bracket has not made yet, kept by its place in the bracket
// (stage, round, position): the bracket pages show it on the empty card, and the match takes it when it is made.
type SlotTime struct {
	ID           uint      `gorm:"primaryKey"`
	TournamentID uint      `gorm:"not null;uniqueIndex:idx_slot_time"`
	Stage        string    `gorm:"not null;uniqueIndex:idx_slot_time"`
	Round        int       `gorm:"not null;uniqueIndex:idx_slot_time"`
	Position     int       `gorm:"not null;uniqueIndex:idx_slot_time"`
	At           time.Time `gorm:"not null"`

	UpdatedAt time.Time
}

// MatchGame is one map of a match, with each side's rounds.
type MatchGame struct {
	ID      uint `gorm:"primaryKey"`
	MatchID uint `gorm:"not null;index"`
	N       int  `gorm:"not null"`
	Map     string
	Score1  int
	Score2  int
}

type Player struct {
	ID              uint   `gorm:"primaryKey"`
	DiscordID       string `gorm:"uniqueIndex;not null"`
	DiscordUsername string
	// DiscordName is the player's Discord display name;
	// DiscordAvatar is the avatar image URL. The bot refreshes both; empty until it has.
	DiscordName      string `gorm:"not null;default:''"`
	DiscordAvatar    string `gorm:"not null;default:''"`
	DiscordCheckedAt *time.Time
	// FaceitNick is the player's FACEIT nickname, found from their Steam ID with the FACEIT API or
	// typed by an organizer; it links their FACEIT profile. FaceitCheckedAt stops repeat lookups.
	FaceitNick          string `gorm:"not null;default:''"`
	FaceitCheckedAt     *time.Time
	JoinedAt            *time.Time
	HasRole             bool
	EligibilityOverride bool
	Status              string  `gorm:"index"`
	PayCode             *string `gorm:"uniqueIndex"`
	PaidAt              *time.Time
	DraftRoleAt         *time.Time
	// Level is the organizers' 1–10 skill rating for the draft; nil until rated.
	Level *int
	// Review is the organizers' Steam and rank check: "", "ok" or "suspect" (rules.Review*).
	Review   string `gorm:"not null;default:''"`
	RankNote string `gorm:"not null;default:''"`
	Captain  bool   `gorm:"not null;default:false"`
	RankedBy string `gorm:"not null;default:''"`
	RankedAt *time.Time
	// DraftPot is the pot the player was put in when the draft's wheel first turned (1 = strongest);
	// 0 when not in one: not ready then, or past the last pot.
	DraftPot int `gorm:"not null;default:0"`
	// RemovedAt is set when an organizer took the player out of the cup after the draft (a smurf, say): they
	// leave their team and do not go back to the reserve. RemovedNote is the organizer's reason, shown to
	// organizers only; RemovedBy is the organizer's Discord ID.
	RemovedAt   *time.Time
	RemovedNote string `gorm:"not null;default:''"`
	RemovedBy   string `gorm:"not null;default:''"`
	// Smurf marks a player organizers found playing on a lower account than their real level. The public
	// player list shows them with a red SMURF tag, also after they were removed from the cup.
	Smurf    bool    `gorm:"not null;default:false"`
	SteamURL *string `gorm:"uniqueIndex"`
	Abroad   bool
	Region   string
	Country  string

	// Steam Web API data for SteamURL, refreshed at startup; all empty until SteamCheckedAt is set.
	SteamID          string
	SteamName        string
	SteamAvatar      string
	SteamPublic      bool
	SteamSince       *time.Time // account creation; hidden on private profiles
	SteamCountry     string
	SteamLevel       *int // nil when the profile hides it
	CS2Minutes       *int `gorm:"column:cs2_minutes"`        // nil when game details are private
	CS2RecentMinutes *int `gorm:"column:cs2_recent_minutes"` // last two weeks
	VACBans          int  `gorm:"column:vac_bans"`
	GameBans         int
	DaysSinceBan     int
	CommunityBanned  bool
	EconomyBan       string // "none", "probation" or "banned"
	SteamCheckedAt   *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

type Payment struct {
	ID           uint   `gorm:"primaryKey"`
	UID          string `gorm:"uniqueIndex;not null"`
	Amount       int64
	Description  string
	BankTime     time.Time
	PlayerID     *uint
	State        string `gorm:"index"`
	ReviewReason string
	ResolvedBy   string
	ResolvedNote string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Session struct {
	ID        uint   `gorm:"primaryKey"`
	TokenHash string `gorm:"uniqueIndex;not null"`
	CSRFToken string
	PlayerID  uint
	ExpiresAt time.Time
}

// LiveMatch is what the game server's MatchZy plugin last told about a match: the veto, the map being played,
// its score and every player's line, and the latest kills. Pages show it while it is fresh and the match has
// no result.
type LiveMatch struct {
	ID        uint   `gorm:"primaryKey"`
	MatchID   uint   `gorm:"uniqueIndex;not null"`
	Phase     string `gorm:"not null;default:''"` // "veto", "live" or "done"
	MapNumber int    `gorm:"not null;default:0"`  // MatchZy counts maps from 0
	Map       string `gorm:"not null;default:''"` // de_mirage
	Round     int    `gorm:"not null;default:0"`  // rounds played on the map
	Score1    int    `gorm:"not null;default:0"`  // the match's team 1 on this map
	Score2    int    `gorm:"not null;default:0"`
	Paused    bool   `gorm:"not null;default:false"`
	Players   string `gorm:"not null;default:''"` // JSON: each player's line on this map
	Kills     string `gorm:"not null;default:''"` // JSON: the latest kills, newest first
	Veto      string `gorm:"not null;default:''"` // JSON: bans and picks in order
	Maps      string `gorm:"not null;default:''"` // JSON: the picked maps by map number
	Recorded  string `gorm:"not null;default:''"` // map numbers already saved as results, comma separated
	Rounds    string `gorm:"not null;default:''"` // JSON: each finished round on this map, for the round history
	Notes     string `gorm:"not null;default:''"` // JSON: the game log's other lines (bomb, disconnect, restore), newest first
	BombAt    *time.Time                        // when the bomb went down this round; nil when none is planted
	BombSite  string `gorm:"not null;default:''"`
	HeardAt   time.Time // when the server last reported, by the site's clock
	// The pause being taken (team 1 or 2, "technical", "tactical"…) and each team's technical pause seconds
	// on this map so far, not counting the running one.
	PauseTeam  int    `gorm:"not null;default:0"`
	PauseType  string `gorm:"not null;default:''"`
	PauseSince *time.Time
	TechUsed1  int `gorm:"not null;default:0"`
	TechUsed2  int `gorm:"not null;default:0"`
	UpdatedAt time.Time
}

// MapLog is a finished map's round history and game log, as the live state had them when the map ended, for
// the match page once the map is over.
type MapLog struct {
	ID        uint   `gorm:"primaryKey"`
	MatchID   uint   `gorm:"uniqueIndex:idx_map_log;not null"`
	MapNumber int    `gorm:"uniqueIndex:idx_map_log;not null"`
	Rounds    string `gorm:"not null;default:''"` // JSON, as LiveMatch.Rounds
	Kills     string `gorm:"not null;default:''"` // JSON, as LiveMatch.Kills
	Notes     string `gorm:"not null;default:''"` // JSON, as LiveMatch.Notes
}

// MatchVeto is the web map veto of one match: the two teams it was opened for (steps made for other teams
// do not count), when it opened, and when the MatchZy server loaded the match, which locks it.
type MatchVeto struct {
	ID        uint      `gorm:"primaryKey"`
	MatchID   uint      `gorm:"uniqueIndex;not null"`
	Team1ID   uint      `gorm:"not null"`
	Team2ID   uint      `gorm:"not null"`
	OpenedAt  time.Time `gorm:"not null"`
	ServedAt  *time.Time
	UpdatedAt time.Time
}

// VetoStep is one step of a web veto: a ban, a pick, or a side chosen on the map picked just before.
type VetoStep struct {
	ID        uint   `gorm:"primaryKey"`
	MatchID   uint   `gorm:"not null;uniqueIndex:idx_veto_step"`
	N         int    `gorm:"not null;uniqueIndex:idx_veto_step"` // from 0
	Side      int    `gorm:"not null"`                           // the team that made it: 1 or 2
	Action    string `gorm:"not null"`                           // "ban", "pick" or "side"
	Map       string `gorm:"not null"`                           // de_mirage
	Choice    string `gorm:"not null;default:''"`                // "ct" or "t" on a side step
	By        string `gorm:"not null"`                           // the captain's or organizer's Discord ID, or "random"
	CreatedAt time.Time
}

// MapStat is one player's line over one finished map, as MatchZy counted it.
type MapStat struct {
	ID          uint   `gorm:"primaryKey"`
	MatchID     uint   `gorm:"not null;index"`
	MapNumber   int    `gorm:"not null"`
	Map         string `gorm:"not null;default:''"`
	Side        int    `gorm:"not null"` // the match's team 1 or 2
	Steam       string `gorm:"not null"`
	Name        string `gorm:"not null;default:''"`
	Rounds      int
	Kills       int
	Deaths      int
	Assists     int
	Damage      int
	Headshots   int
	KAST        int // rounds with a kill, assist, survival or trade
	FirstKills  int
	FirstDeaths int
	K1, K2, K3  int // rounds with exactly that many kills
	K4, K5      int
}
