package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// discordAPI is Discord's REST API; tests point it at a fake server.
var discordAPI = "https://discord.com/api/v10"

// Discord is the part of Discord's API the login flow needs.
type Discord interface {
	AuthURL(state string) string
	Exchange(code string) (string, error)
	User(token string) (id, username string, err error)
	Member(token string) (joinedAt *time.Time, roles []string, err error)
	AddRole(userID, roleID string) error
	PostMessage(channelID, content string) error
	Profile(userID string) (name, avatar string, err error)
}

// errNotMember is Profile's answer for an account Discord no longer has.
var errNotMember = errors.New("no such discord user")

type discordUser struct {
	ID         string  `json:"id"`
	Username   string  `json:"username"`
	GlobalName *string `json:"global_name"`
	Avatar     *string `json:"avatar"`
}

// Profile reads a member with the bot: their name in the server (nickname, display name, username), and the avatar image
// (the server one if set). Someone not in the server is read as a plain user, with their account avatar.
// A member on Discord's default picture has no avatar, so "" comes back.
func (d *DiscordClient) Profile(userID string) (string, string, error) {
	var member struct {
		Nick   *string     `json:"nick"`
		Avatar *string     `json:"avatar"`
		User   discordUser `json:"user"`
	}
	found, err := d.botGet("/guilds/"+d.guildID+"/members/"+userID, &member)
	if err != nil {
		return "", "", err
	}
	if found {
		return memberName(member.Nick, member.User.GlobalName, member.User.Username), memberAvatar(d.guildID, userID, member.Avatar, member.User.Avatar), nil
	}

	var user discordUser
	found, err = d.botGet("/users/"+userID, &user)
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", errNotMember
	}
	return memberName(nil, user.GlobalName, user.Username), memberAvatar(d.guildID, userID, nil, user.Avatar), nil
}

// botGet reads path with the bot into out; false means Discord answered 404.
func (d *DiscordClient) botGet(path string, out any) (bool, error) {
	req, err := http.NewRequest(http.MethodGet, discordAPI+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bot "+d.botToken)
	res, err := d.http.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return false, nil
	}
	return true, decode(res, out)
}

// memberName is the name a member goes by in the LUNANNE server: their server nickname, else their Discord
// display name, else their username.
func memberName(nick, global *string, username string) string {
	for _, n := range []*string{nick, global} {
		if n != nil && strings.TrimSpace(*n) != "" {
			return strings.TrimSpace(*n)
		}
	}
	return username
}

func memberAvatar(guildID, userID string, guildHash, userHash *string) string {
	switch {
	case guildHash != nil && *guildHash != "":
		return "https://cdn.discordapp.com/guilds/" + guildID + "/users/" + userID + "/avatars/" + *guildHash + ".png?size=64"
	case userHash != nil && *userHash != "":
		return "https://cdn.discordapp.com/avatars/" + userID + "/" + *userHash + ".png?size=64"
	}
	return ""
}

type DiscordClient struct {
	clientID, secret, guildID, redirectURL, botToken string
	http                                             *http.Client
}

func NewDiscordClient(clientID, secret, guildID, redirectURL, botToken string) *DiscordClient {
	return &DiscordClient{clientID, secret, guildID, redirectURL, botToken, &http.Client{Timeout: 15 * time.Second}}
}

// AddRole gives a server member a role with the bot; Discord treats a repeat as a no-op.
func (d *DiscordClient) AddRole(userID, roleID string) error {
	req, err := http.NewRequest(http.MethodPut, discordAPI+"/guilds/"+d.guildID+"/members/"+userID+"/roles/"+roleID, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+d.botToken)
	req.Header.Set("X-Audit-Log-Reason", "LUNANNE CS2 CUP fee paid")

	res, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<10))
		return fmt.Errorf("discord returned %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}

	return nil
}

// PostMessage sends a plain message to a channel with the bot; mentions in it ping no one.
func (d *DiscordClient) PostMessage(channelID, content string) error {
	payload, err := json.Marshal(map[string]any{"content": content, "allowed_mentions": map[string]any{"parse": []string{}}})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, discordAPI+"/channels/"+channelID+"/messages", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+d.botToken)
	req.Header.Set("Content-Type", "application/json")

	res, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<10))
		return fmt.Errorf("discord returned %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}

	return nil
}

func (d *DiscordClient) AuthURL(state string) string {
	q := url.Values{
		"client_id":     {d.clientID},
		"redirect_uri":  {d.redirectURL},
		"response_type": {"code"},
		"scope":         {"identify guilds.members.read"},
		"state":         {state},
	}

	return "https://discord.com/oauth2/authorize?" + q.Encode()
}

func (d *DiscordClient) Exchange(code string) (string, error) {
	res, err := d.http.PostForm(discordAPI+"/oauth2/token", url.Values{
		"client_id":     {d.clientID},
		"client_secret": {d.secret},
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {d.redirectURL},
	})
	if err != nil {
		return "", err
	}

	defer res.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
	}

	if err := decode(res, &out); err != nil {
		return "", err
	}

	if out.AccessToken == "" {
		return "", fmt.Errorf("discord returned no token")
	}

	return out.AccessToken, nil
}

func (d *DiscordClient) get(token, path string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, discordAPI+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	return d.http.Do(req)
}

func (d *DiscordClient) User(token string) (string, string, error) {
	res, err := d.get(token, "/users/@me")
	if err != nil {
		return "", "", err
	}

	defer res.Body.Close()
	var out struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	}
	if err := decode(res, &out); err != nil {
		return "", "", err
	}
	if out.ID == "" {
		return "", "", fmt.Errorf("discord returned no user")
	}

	return out.ID, out.Username, nil
}

// Member returns a nil join date when the user isn't in the server.
func (d *DiscordClient) Member(token string) (*time.Time, []string, error) {
	res, err := d.get(token, "/users/@me/guilds/"+d.guildID+"/member")

	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusNotFound {
		return nil, nil, nil
	}
	var out struct {
		JoinedAt *time.Time `json:"joined_at"`
		Roles    []string   `json:"roles"`
	}

	if err := decode(res, &out); err != nil {
		return nil, nil, err
	}
	if out.JoinedAt == nil {
		return nil, nil, fmt.Errorf("discord returned no join date")
	}

	return out.JoinedAt, out.Roles, nil
}

func decode(res *http.Response, out any) error {
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}

	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("discord returned %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}

	return json.Unmarshal(body, out)
}
