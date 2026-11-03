package payments

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"lunanne-esports/models"
	"lunanne-esports/rules"

	"gorm.io/gorm"
)

var tOK = time.Date(2026, 11, 5, 4, 0, 0, 0, time.UTC)

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := models.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func addPlayer(t *testing.T, db *gorm.DB, id, code, status string) *models.Player {
	t.Helper()
	p := &models.Player{DiscordID: id, PayCode: &code, Status: status}
	if err := db.Create(p).Error; err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClassify(t *testing.T) {
	eligible := &models.Player{Status: rules.StatusEligible}
	paid := &models.Player{Status: rules.StatusPaid}
	completed := &models.Player{Status: rules.StatusCompleted}
	review := func(r string) Decision { return Decision{State: models.PaymentReview, Reason: r} }

	cases := []struct {
		name   string
		amount float64
		at     time.Time
		player *models.Player
		want   Decision
	}{
		{"before open with code", 50000, rules.Open.Add(-time.Second), eligible, review(models.ReasonEarly)},
		{"before open without code", 50000, rules.Open.Add(-time.Second), nil, Decision{Skip: true}},
		{"match", 50000, tOK, eligible, Decision{State: models.PaymentMatched, MarkPaid: true}},
		{"fee without code", 50000, tOK, nil, review(models.ReasonUnknownCode)},
		{"unrelated", 12000, tOK, nil, Decision{Skip: true}},
		{"wrong amount", 12000, tOK, eligible, review(models.ReasonWrongAmount)},
		{"ineligible with old code", 50000, tOK, &models.Player{Status: rules.StatusIneligible}, review(models.ReasonIneligible)},
		{"fraction", 50000.5, tOK, eligible, review(models.ReasonWrongAmount)},
		{"paid twice", 50000, tOK, paid, review(models.ReasonDuplicate)},
		{"completed twice", 50000, tOK, completed, review(models.ReasonDuplicate)},
		{"at close", 50000, rules.Close, eligible, review(models.ReasonLate)},
		{"unrelated after close", 12000, rules.Close.Add(time.Hour), nil, Decision{Skip: true}},
		{"fee after close", 50000, rules.Close.Add(time.Hour), nil, review(models.ReasonLate)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Classify(c.amount, c.at, c.player); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]float64{
		"50000.00": 50000, "50,000.00": 50000, "50000.50": 50000.5,
		"50 000.00": 50000, "50\u00a0000.00": 50000, "50000,00": 50000, "50.000,00": 50000,
	} {
		got, err := ParseAmount(in)
		if err != nil || got != want {
			t.Fatalf("%s: got %v, %v", in, got, err)
		}
	}
	if _, err := ParseAmount("abc"); err == nil {
		t.Fatal("abc accepted")
	}
}

func TestFindCodes(t *testing.T) {
	cases := map[string][]string{
		"eb -eab2c34 tulbur-": {"EAB2C34"},
		"E":                   nil,
		"eab2c34 bas edf5678": {"EAB2C34", "EDF5678"},
		"EAB2C34":             {"EAB2C34"},
		"esports tulbur":      nil,
		"eab0c34 eabic34":     nil,
	}
	for in, want := range cases {
		if got := FindCodes(in); !slices.Equal(got, want) {
			t.Fatalf("%q: got %v, want %v", in, got, want)
		}
	}
}

func tx(uid, amount, desc string) Transaction {
	return Transaction{UID: uid, Amount: amount, Description: desc, Epoch: tOK.Unix()}
}

func TestProcessMarksPaid(t *testing.T) {
	db := testDB(t)
	p := addPlayer(t, db, "1", "EAB2C34", rules.StatusEligible)
	if _, err := Process(db, []Transaction{tx("a", "50000.00", "eb -eab2c34-")}); err != nil {
		t.Fatal(err)
	}
	db.First(p, p.ID)
	if p.Status != rules.StatusPaid || p.PaidAt == nil || !p.PaidAt.Equal(tOK) {
		t.Fatalf("player %+v", p)
	}
	var pay models.Payment
	db.First(&pay)
	if pay.State != models.PaymentMatched || pay.PlayerID == nil || *pay.PlayerID != p.ID || pay.Amount != 50000 {
		t.Fatalf("payment %+v", pay)
	}
}

func TestProcessIsRepeatable(t *testing.T) {
	db := testDB(t)
	addPlayer(t, db, "1", "EAB2C34", rules.StatusEligible)
	txs := []Transaction{tx("a", "50000.00", "eab2c34")}
	for range 2 {
		if _, err := Process(db, txs); err != nil {
			t.Fatal(err)
		}
	}
	var rows []models.Payment
	db.Find(&rows)
	if len(rows) != 1 || rows[0].State != models.PaymentMatched {
		t.Fatalf("rows %+v", rows)
	}
}

func TestProcessSecondPaymentIsDuplicate(t *testing.T) {
	db := testDB(t)
	addPlayer(t, db, "1", "EAB2C34", rules.StatusEligible)
	saved, err := Process(db, []Transaction{tx("a", "50000", "eab2c34"), tx("b", "50000", "eab2c34")})
	if err != nil || saved != 2 {
		t.Fatalf("saved %d, err %v", saved, err)
	}
	var second models.Payment
	db.Where("uid = ?", "b").First(&second)
	if second.State != models.PaymentReview || second.ReviewReason != models.ReasonDuplicate || second.PlayerID == nil {
		t.Fatalf("second %+v", second)
	}
}

func TestProcessIgnoresUnrelatedDeposit(t *testing.T) {
	db := testDB(t)
	saved, err := Process(db, []Transaction{tx("a", "12000", "trading deposit")})
	if err != nil || saved != 0 {
		t.Fatalf("saved %d, err %v", saved, err)
	}
	var count int64
	db.Model(&models.Payment{}).Count(&count)
	if count != 0 {
		t.Fatalf("stored %d", count)
	}
}

func TestProcessBadAmountSkipsOnlyThatRow(t *testing.T) {
	db := testDB(t)
	addPlayer(t, db, "1", "EAB2C34", rules.StatusEligible)
	_, err := Process(db, []Transaction{tx("a", "abc", "x"), tx("b", "50,000.00", "eab2c34")})
	if err == nil {
		t.Fatal("want error for bad row")
	}
	var count int64
	db.Model(&models.Payment{}).Where("uid = ?", "b").Count(&count)
	if count != 1 {
		t.Fatal("good row not processed")
	}
}

func TestProcessUnknownCodeThenKnownCode(t *testing.T) {
	db := testDB(t)
	p := addPlayer(t, db, "1", "EDF5678", rules.StatusEligible)
	if _, err := Process(db, []Transaction{tx("a", "50000", "eab2c34 edf5678")}); err != nil {
		t.Fatal(err)
	}
	db.First(p, p.ID)
	if p.Status != rules.StatusPaid {
		t.Fatalf("status %s", p.Status)
	}
}
