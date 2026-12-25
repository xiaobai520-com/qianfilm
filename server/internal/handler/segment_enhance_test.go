package handler

import (
	"testing"

	"qianfilm/internal/billing"
	"qianfilm/internal/model"
)

func TestValidateSegmentEnhancePrices(t *testing.T) {
	free, low, high, invalid := 0, 7, 20, -1
	prices := map[int]*int{720: &free, 1080: &low, 1440: &high, 2160: &high}
	parsed, err := validateSegmentEnhancePrices(prices)
	if err != nil || parsed[720] != 0 || parsed[1080] != 7 || parsed[2160] != 20 {
		t.Fatalf("valid per-resolution prices: %v, %v", parsed, err)
	}
	for _, value := range []*int{nil, &invalid} {
		prices[1080] = value
		if _, err := validateSegmentEnhancePrices(prices); err == nil {
			t.Fatal("accepted an invalid price")
		}
	}
	delete(prices, 1080)
	prices[999] = &free
	if _, err := validateSegmentEnhancePrices(prices); err == nil {
		t.Fatal("accepted an unsupported resolution")
	}
}

func TestSegmentEnhanceSettlesAcceptedQuote(t *testing.T) {
	for status, want := range map[string]int{"completed": 7, "failed": 0, "cancelled": 0} {
		points, err := billing.BonnieJobCharge(model.JobSegmentEnhance, status, `[{"credits":7}]`, `{}`)
		if err != nil || points != want {
			t.Errorf("%s: charge %d, want %d (%v)", status, points, want, err)
		}
	}
}
