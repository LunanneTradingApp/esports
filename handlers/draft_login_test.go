package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const draftSignIn = `href="/auth/discord?next=/draft"`

// A captain who opens the draft signed out sees no pick buttons, so the board offers a sign-in that comes back.
func TestDraftSignInLink(t *testing.T) {
	ts := newTestServer(t)
	if page := body(t, ts.get(t, "/draft")); !strings.Contains(page, draftSignIn) {
		t.Fatal("signed-out viewer gets no sign-in before the draft")
	}

	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)
	ts.spin(t, cookie, csrf, 0)
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) } // past the wheel's turn

	for _, path := range []string{"/draft", "/draft/board"} {
		page := body(t, ts.get(t, path))
		if !strings.Contains(page, draftSignIn) || !strings.Contains(page, "Ахлагч бол Discord-оор нэвтэрч") {
			t.Fatalf("%s: signed-out viewer gets no sign-in during the draft", path)
		}
	}
	viewer, _ := ts.login(t, p[2])
	if page := body(t, ts.get(t, "/draft", viewer)); strings.Contains(page, draftSignIn) || strings.Contains(page, "Ахлагч бол Discord-оор нэвтэрч") {
		t.Fatal("signed-in viewer is asked to sign in")
	}
	if page := body(t, ts.get(t, "/draft?obs=1")); strings.Contains(page, draftSignIn) || strings.Contains(page, "Ахлагч бол Discord-оор нэвтэрч") {
		t.Fatal("the stream overlay shows the sign-in")
	}
}

func TestLoginReturnsToDraft(t *testing.T) {
	ts := newTestServer(t)
	res := ts.get(t, "/auth/discord?next=/draft")
	next := cookieNamed(res, nextCookie)
	if res.StatusCode != http.StatusSeeOther || next == nil || next.Value != "/draft" {
		t.Fatalf("status %d, next cookie %+v", res.StatusCode, next)
	}
	res = ts.get(t, "/auth/discord/callback?code=c&state=s", &http.Cookie{Name: stateCookie, Value: "s"}, next)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/draft" {
		t.Fatalf("callback: status %d, location %q", res.StatusCode, res.Header.Get("Location"))
	}
	if c := cookieNamed(res, nextCookie); c != nil {
		t.Fatalf("next cookie kept: %+v", c)
	}

	// Only pages of this site are a place to come back to.
	for _, bad := range []string{"//evil.example", "https://evil.example/draft", "/players"} {
		if c := cookieNamed(ts.get(t, "/auth/discord?next="+bad), nextCookie); c != nil {
			t.Fatalf("next %q kept as %+v", bad, c)
		}
		res := ts.get(t, "/auth/discord/callback?code=c&state=s", &http.Cookie{Name: stateCookie, Value: "s"}, &http.Cookie{Name: nextCookie, Value: bad})
		if res.Header.Get("Location") != "/register" {
			t.Fatalf("forged next %q sent to %q", bad, res.Header.Get("Location"))
		}
	}
	if res := ts.callback(t); res.Header.Get("Location") != "/register" {
		t.Fatalf("plain login sent to %q", res.Header.Get("Location"))
	}
}

// The hop to the site's own host keeps where to come back to.
func TestLoginMoveKeepsNext(t *testing.T) {
	ts := newTestServer(t)
	res := ts.do(t, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/auth/discord?next=/draft", nil))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "http://localhost/auth/discord?moved=1&next=/draft" {
		t.Fatalf("status %d, location %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// Some in-app browsers drop confirm() and answer no, so the pick is confirmed by a second tap on the page.
func TestCaptainPickAsksOnPage(t *testing.T) {
	ts := newTestServer(t)
	cookie, csrf := ts.organizer(t)
	p := ts.readyPlayers(t, 10)
	ts.setCaptains(t, cookie, csrf, p[0].ID, p[1].ID)
	ts.spin(t, cookie, csrf, 0)
	ts.Now = func() time.Time { return time.Now().Add(time.Minute) } // past the wheel's turn

	captain, _ := ts.login(t, p[0])
	for _, path := range []string{"/draft", "/draft/board"} {
		page := body(t, ts.get(t, path, captain))
		if !strings.Contains(page, `action="/draft/pick"`) {
			t.Fatalf("%s: captain sees no pick buttons", path)
		}
		if strings.Contains(page, "confirm(") {
			t.Fatalf("%s: the pick still asks through confirm()", path)
		}
		if !strings.Contains(page, "data-pick") || !strings.Contains(page, "Дахин дарж сонгоно") {
			t.Fatalf("%s: the pick has no on-page confirmation", path)
		}
	}
}
