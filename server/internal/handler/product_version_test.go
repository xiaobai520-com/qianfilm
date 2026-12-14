package handler

import (
	"testing"

	"qianfilm/internal/billing"
)

func TestEditingExistingProductKeepsVersion(t *testing.T) {
	_, db := bonnieTestDatabase(t)
	store := &billing.Store{DB: db}
	var saved map[string]any

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	saved, err = store.SaveProduct(tx, "admin", map[string]any{
		"id": "fixture-plan", "name": "基础套餐", "kind": "membership", "tier": 1,
		"membershipDays": 30, "amountFen": 4900, "credits": 4900,
		"creditValidityDays": 30, "refundPolicy": "测试退款说明", "published": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if intValMap(saved["version"]) != 1 || intValMap(saved["revision"]) != 1 {
		t.Fatalf("new product version/revision = %v/%v, want 1/1", saved["version"], saved["revision"])
	}

	saved, err = store.SaveProduct(tx, "admin", map[string]any{
		"id": "fixture-plan", "version": 1, "revision": 1, "name": "基础套餐（改）", "kind": "membership", "tier": 1,
		"membershipDays": 30, "amountFen": 4900, "credits": 4900,
		"creditValidityDays": 30, "refundPolicy": "测试退款说明", "published": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if intValMap(saved["version"]) != 1 || intValMap(saved["revision"]) != 2 || strOfMap(saved["data"].(map[string]any)["name"]) != "基础套餐（改）" {
		t.Fatalf("editing created another version: %+v", saved)
	}

	saved, err = store.SetProductPricing(tx, "admin", "fixture-plan", 4900, 0, 4900, nil, nil)
	if err != nil || intValMap(saved["version"]) != 1 || intValMap(saved["revision"]) != 3 {
		t.Fatalf("pricing created another version: %+v %v", saved, err)
	}
	saved, err = store.SetProductBenefits(tx, "admin", "fixture-plan", "新权益")
	if err != nil || intValMap(saved["version"]) != 1 || intValMap(saved["revision"]) != 4 {
		t.Fatalf("benefits created another version: %+v %v", saved, err)
	}
	saved, err = store.SetProductPublished(tx, "admin", "fixture-plan", false)
	if err != nil || intValMap(saved["version"]) != 1 || intValMap(saved["revision"]) != 5 || saved["published"] == true {
		t.Fatalf("publishing created another version: %+v %v", saved, err)
	}

	var count, latest int
	if err := tx.QueryRow("SELECT COUNT(*),MAX(version) FROM billing_products WHERE id=?", "fixture-plan").Scan(&count, &latest); err != nil {
		t.Fatal(err)
	}
	if count != 1 || latest != 1 {
		t.Fatalf("product rows = %d, latest version = %d; want 1 row at v1", count, latest)
	}
	if _, err := store.SaveProduct(tx, "admin", map[string]any{
		"id": "fixture-plan", "version": 1, "revision": 1, "name": "过期草稿", "kind": "membership", "tier": 1,
		"membershipDays": 30, "amountFen": 4900, "credits": 4900,
		"creditValidityDays": 30, "refundPolicy": "测试退款说明",
	}); err == nil {
		t.Fatal("stale product revision was accepted")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
