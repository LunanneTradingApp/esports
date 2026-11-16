package handlers

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"lunanne-esports/models"
)

// testImage is a w×h picture, red on the left half and blue on the right.
func testImage(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{220, 20, 40, 255}
			if x >= w/2 {
				c = color.RGBA{20, 40, 220, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func pngFile(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, testImage(w, h)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegFile(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, testImage(w, h), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// upload posts file as the form's «logo» field, the way the captain's browser sends it.
func (ts *testServer) upload(t *testing.T, csrf string, file []byte, cookie *http.Cookie) *http.Response {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	w.WriteField("csrf", csrf)
	if file != nil {
		part, err := w.CreateFormFile("logo", "logo.png")
		if err != nil {
			t.Fatal(err)
		}
		part.Write(file)
	}
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "http://localhost/team/logo", &b)
	req.Header.Set("Content-Type", w.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return ts.do(t, req)
}

// logoTeams drafts two teams and logs in the first team's captain and one of its members.
func logoTeams(t *testing.T) (ts *testServer, org *http.Cookie, orgCSRF string, team draftTeam, captain, member *http.Cookie, csrf, memberCSRF string) {
	ts = newTestServer(t)
	org, orgCSRF = ts.organizer(t)
	ts.draftTeams(t, org, orgCSRF, 2)
	team = ts.draftState(t).Teams[0]
	var cp, mp models.Player
	ts.DB.First(&cp, team.CaptainPlayerID)
	ts.DB.First(&mp, team.Members[1].PlayerID)
	captain, csrf = ts.login(t, &cp)
	member, memberCSRF = ts.login(t, &mp)
	return
}

func TestCaptainLogoNeedsApproval(t *testing.T) {
	ts, org, orgCSRF, team, captain, member, csrf, memberCSRF := logoTeams(t)
	logo := fmt.Sprintf("/teams/%d/logo.png", team.ID)
	act := func(what string) *http.Response {
		return ts.post(t, fmt.Sprintf("/admin/teams/%d/logo/%s", team.ID, what), url.Values{"csrf": {orgCSRF}}, org)
	}

	if res := ts.upload(t, csrf, pngFile(t, 600, 400), captain); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/register" {
		t.Fatalf("upload: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	page := body(t, ts.get(t, "/register", captain))
	if !strings.Contains(page, "Зохион байгуулагч шалгаж байна") || !strings.Contains(page, "data:image/png;base64,") {
		t.Fatal("captain does not see the logo waiting for approval")
	}
	if res := ts.get(t, logo); res.StatusCode != http.StatusNotFound {
		t.Fatalf("logo served before approval: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/draft")); strings.Contains(page, logo) {
		t.Fatal("draft shows a logo before approval")
	}
	if res := ts.upload(t, memberCSRF, pngFile(t, 64, 64), member); res.StatusCode != http.StatusForbidden {
		t.Fatalf("member uploaded: %d", res.StatusCode)
	}

	admin := body(t, ts.get(t, "/admin/draft", org))
	if !strings.Contains(admin, "Хүлээгдэж буй лого") || !strings.Contains(admin, fmt.Sprintf(`action="/admin/teams/%d/logo/approve"`, team.ID)) {
		t.Fatal("organizer does not see the waiting logo")
	}
	if page := body(t, ts.get(t, "/admin/bracket", org)); !strings.Contains(page, "Хүлээгдэж буй 1 лого") || !strings.Contains(page, `href="/admin/draft#logos"`) {
		t.Fatal("the organizer's bracket page does not point at the waiting logo")
	}
	if res := act("approve"); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/draft#logos" {
		t.Fatalf("approve: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if admin := body(t, ts.get(t, "/admin/draft", org)); strings.Contains(admin, "Хүлээгдэж буй лого") {
		t.Fatal("approved logo still waiting")
	}
	if page := body(t, ts.get(t, "/admin/bracket", org)); strings.Contains(page, "Хүлээгдэж буй") {
		t.Fatal("the bracket page still points at a logo once approved")
	}

	res := ts.get(t, logo)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("logo: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	img, err := png.Decode(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != logoSize || b.Dy() != logoSize {
		t.Fatalf("logo is %v, want %d square", b, logoSize)
	}
	// 600×400 is cut to its middle 400×400: red still fills the left side and blue the right.
	if r, _, b, _ := img.At(10, logoSize/2).RGBA(); r>>8 < 200 || b>>8 > 60 {
		t.Fatalf("left edge colour r=%d b=%d", r>>8, b>>8)
	}
	if r, _, b, _ := img.At(logoSize-10, logoSize/2).RGBA(); b>>8 < 200 || r>>8 > 60 {
		t.Fatalf("right edge colour r=%d b=%d", r>>8, b>>8)
	}

	if page := body(t, ts.get(t, "/draft")); !strings.Contains(page, logo) {
		t.Error("draft lacks the logo")
	}
	if page := body(t, ts.get(t, "/register", member)); !strings.Contains(page, logo) {
		t.Error("member's page lacks the logo")
	}
	if page := body(t, ts.get(t, "/register", captain)); strings.Contains(page, "Зохион байгуулагч шалгаж байна") || !strings.Contains(page, logo) {
		t.Error("captain's page after approval")
	}

	// A new upload waits for approval while the approved logo stays.
	ts.upload(t, csrf, jpegFile(t, 300, 300), captain)
	if res := ts.get(t, logo); res.StatusCode != http.StatusOK {
		t.Fatalf("approved logo gone while the new one waits: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/register", captain)); !strings.Contains(page, "Зохион байгуулагч шалгаж байна") {
		t.Fatal("new logo not waiting")
	}

	ts.post(t, "/admin/bracket/create", url.Values{"csrf": {orgCSRF}, "format": {"single"}, "bo": {"1"}, "final_bo": {"1"}}, org)
	if page := body(t, ts.get(t, "/bracket")); !strings.Contains(page, `<img class="mono logo" src="`+logo) {
		t.Fatal("bracket lacks the logo")
	}
	// The bracket's pairings are out: the captain still uploads until the organizer locks.
	if res := ts.upload(t, csrf, pngFile(t, 64, 64), captain); res.Header.Get("Location") != "/register" {
		t.Fatalf("upload after the bracket: %s", res.Header.Get("Location"))
	}
	// Once locked the captain cannot upload; the organizer can still approve or remove.
	ts.post(t, "/admin/teams/lock", url.Values{"csrf": {orgCSRF}, "lock": {"1"}}, org)
	if res := ts.upload(t, csrf, pngFile(t, 64, 64), captain); !strings.Contains(res.Header.Get("Location"), "logo=locked") {
		t.Fatalf("upload once locked: %s", res.Header.Get("Location"))
	}
	if page := body(t, ts.get(t, "/register?logo=locked", captain)); !strings.Contains(page, logoErrors["locked"]) {
		t.Fatal("locked message not shown")
	}
	if res := act("remove"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("remove: %d", res.StatusCode)
	}
	if res := ts.get(t, logo); res.StatusCode != http.StatusNotFound {
		t.Fatalf("removed logo served: %d", res.StatusCode)
	}
	if page := body(t, ts.get(t, "/bracket")); strings.Contains(page, logo) {
		t.Fatal("bracket keeps a removed logo")
	}
	if res := act("approve"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve after the bracket: %d", res.StatusCode)
	}
	if res := ts.get(t, logo); res.StatusCode != http.StatusOK {
		t.Fatalf("logo approved after the bracket: %d", res.StatusCode)
	}
}

func TestRejectedLogo(t *testing.T) {
	ts, org, orgCSRF, team, captain, _, csrf, _ := logoTeams(t)
	ts.upload(t, csrf, pngFile(t, 128, 128), captain)
	if res := ts.post(t, fmt.Sprintf("/admin/teams/%d/logo/reject", team.ID), url.Values{"csrf": {orgCSRF}}, org); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("reject: %d", res.StatusCode)
	}
	page := body(t, ts.get(t, "/register", captain))
	if !strings.Contains(page, "Лого зөвшөөрөгдсөнгүй") || strings.Contains(page, "Зохион байгуулагч шалгаж байна") {
		t.Fatal("captain does not see the rejection")
	}
	if res := ts.get(t, fmt.Sprintf("/teams/%d/logo.png", team.ID)); res.StatusCode != http.StatusNotFound {
		t.Fatalf("rejected logo served: %d", res.StatusCode)
	}
	if admin := body(t, ts.get(t, "/admin/draft", org)); strings.Contains(admin, "Хүлээгдэж буй лого") {
		t.Fatal("rejected logo still waiting")
	}

	ts.upload(t, csrf, pngFile(t, 128, 128), captain)
	if page := body(t, ts.get(t, "/register", captain)); strings.Contains(page, "Лого зөвшөөрөгдсөнгүй") || !strings.Contains(page, "Зохион байгуулагч шалгаж байна") {
		t.Fatal("a new upload replaces the rejection")
	}
}

func TestBadLogoUploads(t *testing.T) {
	ts, _, _, _, captain, _, csrf, _ := logoTeams(t)
	big := make([]byte, logoMaxBytes+1)
	copy(big, pngFile(t, 8, 8))
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"text":      {[]byte("not a picture"), "logo=format"},
		"missing":   {nil, "logo=format"},
		"too big":   {big, "logo=size"},
		"too large": {pngFile(t, logoMaxSide+1, 4), "logo=format"},
	} {
		if res := ts.upload(t, csrf, c.file, captain); !strings.Contains(res.Header.Get("Location"), c.want) {
			t.Errorf("%s: %d %s, want %s", name, res.StatusCode, res.Header.Get("Location"), c.want)
		}
	}
	if page := body(t, ts.get(t, "/register?logo=format", captain)); !strings.Contains(page, logoErrors["format"]) {
		t.Error("format message not shown")
	}
	if res := ts.upload(t, "wrong", pngFile(t, 8, 8), captain); res.StatusCode != http.StatusForbidden {
		t.Errorf("bad csrf: %d", res.StatusCode)
	}
	outsider, outsiderCSRF := ts.login(t, ts.addPlayer(t, models.Player{DiscordID: "777", DiscordUsername: "nobody"}))
	if res := ts.upload(t, outsiderCSRF, pngFile(t, 8, 8), outsider); res.StatusCode != http.StatusForbidden {
		t.Errorf("player without a team: %d", res.StatusCode)
	}
}

func TestLogoReviewNeedsOrganizer(t *testing.T) {
	ts, _, _, team, captain, _, csrf, _ := logoTeams(t)
	ts.upload(t, csrf, pngFile(t, 8, 8), captain)
	for _, what := range []string{"approve", "reject", "remove"} {
		if res := ts.post(t, fmt.Sprintf("/admin/teams/%d/logo/%s", team.ID, what), url.Values{"csrf": {csrf}}, captain); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s by captain: %d", what, res.StatusCode)
		}
	}
	if res := ts.get(t, fmt.Sprintf("/teams/%d/logo.png", team.ID)); res.StatusCode != http.StatusNotFound {
		t.Fatalf("logo served without approval: %d", res.StatusCode)
	}
}
