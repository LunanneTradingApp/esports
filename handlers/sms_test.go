package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"
)

// signedSMS builds a request the way worker-api's App.Post signs it.
func signedSMS(secret string, at time.Time, body string) *http.Request {
	timestamp := strconv.FormatInt(at.Unix(), 10)
	sum := sha256.Sum256([]byte(body))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.Join([]string{"POST", "/payments/sms", timestamp, "n1", hex.EncodeToString(sum[:])}, "\n")))

	req := httptest.NewRequest(http.MethodPost, "http://localhost/payments/sms", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Worker-Timestamp", timestamp)
	req.Header.Set("X-Worker-Nonce", "n1")
	req.Header.Set("X-Worker-Signature", hex.EncodeToString(mac.Sum(nil)))
	return req
}

const smsBody = `{"transactions":[{"uid":"m1","text":"...","amount":50000,"description":"EAC2C34","update_at":"2026-11-05T03:00:00.123456Z"}]}`

func TestSMSMarksPlayerPaid(t *testing.T) {
	ts := newTestServer(t)
	ts.WorkerSecret = "s3cret"
	code := "EAC2C34"
	p := ts.addPlayer(t, models.Player{DiscordID: "1", PayCode: &code, Status: rules.StatusEligible})

	res := ts.do(t, signedSMS("s3cret", ts.Now(), smsBody))
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || string(body) != `{"processed":1}` {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	ts.DB.First(p, p.ID)
	if p.Status != rules.StatusPaid {
		t.Fatalf("status %s", p.Status)
	}
}

func TestSMSRejectsBadSignature(t *testing.T) {
	ts := newTestServer(t)
	ts.WorkerSecret = "s3cret"
	cases := map[string]*http.Request{
		"wrong secret": signedSMS("other", ts.Now(), smsBody),
		"stale":        signedSMS("s3cret", ts.Now().Add(-10*time.Minute), smsBody),
	}
	tampered := signedSMS("s3cret", ts.Now(), smsBody)
	tampered.Body = io.NopCloser(strings.NewReader(strings.Replace(smsBody, "50000", "50001", 1)))
	cases["tampered body"] = tampered

	for name, req := range cases {
		if res := ts.do(t, req); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: status %d", name, res.StatusCode)
		}
	}

	ts.WorkerSecret = ""
	if res := ts.do(t, signedSMS("", ts.Now(), smsBody)); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("empty secret: status %d", res.StatusCode)
	}
	var count int64
	ts.DB.Model(&models.Payment{}).Count(&count)
	if count != 0 {
		t.Fatalf("stored %d", count)
	}
}
