// Package models defines the database tables.
package models

import "time"

const (
	PaymentMatched  = "matched"
	PaymentReview   = "review"
	PaymentResolved = "resolved"

	ReasonWrongAmount = "wrong_amount"
	ReasonUnknownCode = "unknown_code"
	ReasonDuplicate   = "duplicate"
	ReasonLate        = "late"
	ReasonEarly       = "early"
	ReasonIneligible  = "ineligible"
)

type Player struct {
	ID                  uint   `gorm:"primaryKey"`
	DiscordID           string `gorm:"uniqueIndex;not null"`
	DiscordUsername     string
	JoinedAt            *time.Time
	HasRole             bool
	EligibilityOverride bool
	Status              string  `gorm:"index"`
	PayCode             *string `gorm:"uniqueIndex"`
	PaidAt              *time.Time
	SteamURL            *string `gorm:"uniqueIndex"`
	Abroad              bool
	Region              string
	Country             string
	CreatedAt           time.Time
	UpdatedAt           time.Time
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
