package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"lunanne-esports/payments"

	"github.com/gofiber/fiber/v3"
)

// workerMaxSkew bounds how old a signed worker-api request may be.
const workerMaxSkew = 5 * time.Minute

// sms receives the bank SMS transactions worker-api pushes as they arrive.
func (s *Server) sms(c fiber.Ctx) error {
	if !s.signedByWorker(c) {
		return fiber.ErrUnauthorized
	}

	var body struct {
		Transactions []payments.Transaction `json:"transactions"`
	}
	if err := json.Unmarshal(c.Body(), &body); err != nil {
		return fiber.ErrBadRequest
	}

	saved, err := payments.Process(s.DB, body.Transactions)
	if err != nil {
		return err
	}
	if saved > 0 {
		go s.GrantDraftRoles()
	}

	return c.JSON(fiber.Map{"processed": saved})
}

// signedByWorker checks worker-api's HMAC over method, path, timestamp, nonce and body hash.
// shortcut: nonces are not stored; a replay inside the skew window is harmless because Process skips seen UIDs.
func (s *Server) signedByWorker(c fiber.Ctx) bool {
	if s.WorkerSecret == "" {
		return false
	}

	timestamp := c.Get("X-Worker-Timestamp")
	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || s.Now().Sub(time.Unix(unix, 0)).Abs() > workerMaxSkew {
		return false
	}

	bodyHash := sha256.Sum256(c.Body())
	canonical := strings.Join([]string{"POST", c.Path(), timestamp, c.Get("X-Worker-Nonce"), hex.EncodeToString(bodyHash[:])}, "\n")
	mac := hmac.New(sha256.New, []byte(s.WorkerSecret))
	mac.Write([]byte(canonical))

	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(c.Get("X-Worker-Signature")))
}
