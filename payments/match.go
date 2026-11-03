// Package payments matches bank transfers to players.
package payments

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

var (
	codeRe       = regexp.MustCompile(rules.CodePattern)
	commaDecimal = regexp.MustCompile(`^[\d.]*,\d{2}$`)
)

type Transaction struct {
	UID         string `json:"uid"`
	Amount      string `json:"amount"`
	Description string `json:"description"`
	Epoch       int64  `json:"epoch"`
}

type Decision struct {
	Skip, MarkPaid bool
	State, Reason  string
}

// ParseAmount accepts the separators a bank might use: 50,000.00, 50 000.00, 50000,00.
func ParseAmount(s string) (float64, error) {
	s = strings.NewReplacer(" ", "", "\u00a0", "").Replace(s)
	if commaDecimal.MatchString(s) {
		s = strings.ReplaceAll(s, ".", "")
		s = strings.Replace(s, ",", ".", 1)
	}

	return strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
}

// FindCodes returns the uppercase pay code candidates in a bank description.
func FindCodes(description string) []string {
	matches := codeRe.FindAllString(strings.ToLower(description), -1)
	if matches == nil {
		return nil
	}

	codes := make([]string, len(matches))
	for i, m := range matches {
		codes[i] = strings.ToUpper(m)
	}

	return codes
}

// Classify decides what a transaction means; player is nil when no known code was found.
func Classify(amount float64, bankTime time.Time, player *models.Player) Decision {
	isFee := amount == rules.Fee
	early := bankTime.Before(rules.Open)

	if player == nil && (early || !isFee) {
		return Decision{Skip: true}
	}
	review := func(reason string) Decision {
		return Decision{State: models.PaymentReview, Reason: reason}
	}

	switch {
	case early:
		return review(models.ReasonEarly)
	case !bankTime.Before(rules.Close):
		return review(models.ReasonLate)
	case player == nil:
		return review(models.ReasonUnknownCode)
	case !isFee:
		return review(models.ReasonWrongAmount)
	case player.Status == rules.StatusPaid || player.Status == rules.StatusCompleted:
		return review(models.ReasonDuplicate)
	case player.Status != rules.StatusEligible:
		return review(models.ReasonIneligible)
	}

	return Decision{State: models.PaymentMatched, MarkPaid: true}
}

// Process stores new transactions. A failed row doesn't stop the others; it is
// returned as an error and retried on the next poll. It returns how many new payments were saved.
func Process(db *gorm.DB, txs []Transaction) (int, error) {
	saved := 0
	var errs []error
	for _, tx := range txs {
		var ok bool
		err := db.Transaction(func(d *gorm.DB) (err error) {
			ok, err = processOne(d, tx)
			return err
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("transaction %s: %w", tx.UID, err))
		} else if ok {
			saved++
		}
	}

	return saved, errors.Join(errs...)
}

// processOne reports whether it saved a new payment.
func processOne(db *gorm.DB, tx Transaction) (bool, error) {
	var seen int64
	if err := db.Model(&models.Payment{}).Where("uid = ?", tx.UID).Count(&seen).Error; err != nil {
		return false, err
	}
	if seen > 0 {
		return false, nil
	}

	amount, err := ParseAmount(tx.Amount)
	if err != nil {
		return false, err
	}

	bankTime := time.Unix(tx.Epoch, 0)
	player, err := findPlayer(db, tx.Description)
	if err != nil {
		return false, err
	}

	decision := Classify(amount, bankTime, player)
	if decision.Skip {
		return false, nil
	}

	payment := models.Payment{
		UID:          tx.UID,
		Amount:       int64(math.Round(amount)),
		Description:  tx.Description,
		BankTime:     bankTime,
		State:        decision.State,
		ReviewReason: decision.Reason,
	}
	if player != nil {
		payment.PlayerID = &player.ID
	}
	if err := db.Create(&payment).Error; err != nil {
		return false, err
	}

	event := log.Info().Str("uid", tx.UID).Int64("amount", payment.Amount).Str("state", payment.State).Str("reason", payment.ReviewReason)
	if player != nil {
		event = event.Uint("player_id", player.ID)
	}

	event.Msg("Payment recorded")
	if !decision.MarkPaid {
		return true, nil
	}

	return true, db.Model(player).Updates(map[string]any{"status": rules.StatusPaid, "paid_at": bankTime}).Error
}

func findPlayer(db *gorm.DB, description string) (*models.Player, error) {
	for _, code := range FindCodes(description) {
		var found []models.Player
		if err := db.Where("pay_code = ?", code).Limit(1).Find(&found).Error; err != nil {
			return nil, err
		}
		if len(found) > 0 {
			return &found[0], nil
		}
	}

	return nil, nil
}
