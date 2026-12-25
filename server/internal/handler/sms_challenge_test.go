package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"qianfilm/internal/apperr"
)

func TestSMSChallengeUsesEmbeddedPhotoBackground(t *testing.T) {
	images := smsBackgrounds()
	if len(images) < 5 {
		t.Fatalf("expected the embedded photo set, got %d images", len(images))
	}
	for _, img := range images {
		if img.Bounds().Dx() < smsPuzzleWidth || img.Bounds().Dy() < smsPuzzleHeight {
			t.Fatalf("background too small: %v", img.Bounds())
		}
	}
	background, piece := smsPuzzleImages(180, 36, 12345)
	decode := func(raw, prefix string) []byte {
		t.Helper()
		encoded, ok := strings.CutPrefix(raw, prefix)
		if !ok {
			t.Fatalf("expected image data URL with prefix %s", prefix)
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	bg, err := jpeg.Decode(bytes.NewReader(decode(background, "data:image/jpeg;base64,")))
	if err != nil {
		t.Fatalf("background JPEG invalid: %v", err)
	}
	if bg.Bounds().Dx() != smsPuzzleWidth || bg.Bounds().Dy() != smsPuzzleHeight {
		t.Fatalf("unexpected background dimensions: %v", bg.Bounds())
	}
	pc, err := png.Decode(bytes.NewReader(decode(piece, "data:image/png;base64,")))
	if err != nil {
		t.Fatalf("piece PNG invalid: %v", err)
	}
	if pc.Bounds().Dx() != smsPieceSize || pc.Bounds().Dy() != smsPieceSize {
		t.Fatalf("unexpected piece dimensions: %v", pc.Bounds())
	}
	// The cutout must contain pixels; an empty transparent square means the
	// photo crop or the mask regressed.
	opaque := 0
	for y := 0; y < smsPieceSize; y++ {
		for x := 0; x < smsPieceSize; x++ {
			_, _, _, a := pc.At(x, y).RGBA()
			if a > 0 {
				opaque++
			}
		}
	}
	if opaque < 400 {
		t.Fatalf("piece mask is empty or too small: %d opaque pixels", opaque)
	}
}

func TestWebPhoneCodeRequiresSingleUseChallenge(t *testing.T) {
	t.Setenv("WECHAT_MINI_APP_ID", "wx-test")
	gin.SetMode(gin.TestMode)
	h := NewAuthHandler(nil, false)
	app := gin.New()
	app.Use(apperr.Recovery())
	app.POST("/auth/sms-challenge", h.SMSChallenge)
	app.GET("/qianapi/auth/sms-challenge/:id/:kind", h.SMSChallengeImage)
	app.POST("/auth/phone/code", h.PhoneCode)
	post := func(path string, value any, ref string) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Referer", ref)
		if ref == "https://qianfilm.example/login" {
			request.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		return response
	}
	const phone = "13800138000"
	const site = "https://qianfilm.example/login"
	if result := post("/auth/phone/code", gin.H{"phone": phone}, site); result.Code != http.StatusForbidden {
		t.Fatalf("a web request reached SMS without an answer: %s", result.Body)
	}
	result := post("/auth/sms-challenge", gin.H{"phone": phone, "flow": "phone"}, site)
	var public map[string]any
	if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &public) != nil || public["offset"] != nil ||
		!strings.HasPrefix(strOf(public["image"]), "data:image/jpeg;base64,") ||
		!strings.HasPrefix(strOf(public["piece"]), "data:image/png;base64,") ||
		!strings.HasPrefix(strOf(public["imageUrl"]), "https://example.com/qianapi/auth/sms-challenge/") ||
		!strings.HasPrefix(strOf(public["pieceUrl"]), "https://example.com/qianapi/auth/sms-challenge/") ||
		int(numOr(public["width"], 0)) != smsPuzzleWidth ||
		int(numOr(public["height"], 0)) != smsPuzzleHeight ||
		int(numOr(public["pieceSize"], 0)) != smsPieceSize ||
		int(numOr(public["maxOffset"], 0)) != smsPuzzleWidth-smsPieceSize {
		t.Fatal("challenge image unavailable, malformed, or contained its answer")
	}
	id := strOf(public["id"])
	imageRequest := httptest.NewRequest(http.MethodGet, strOf(public["imageUrl"]), nil)
	imageResponse := httptest.NewRecorder()
	app.ServeHTTP(imageResponse, imageRequest)
	if imageResponse.Code != http.StatusOK || imageResponse.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("challenge image URL failed: %d %s", imageResponse.Code, imageResponse.Body)
	}
	if _, err := png.Decode(bytes.NewReader(imageResponse.Body.Bytes())); err != nil {
		t.Fatalf("challenge image URL is not a PNG: %v", err)
	}
	answer := smsChallengeAnswer{ID: id, Offset: h.smsChallenges.pending[id].offset}
	if result := post("/auth/phone/code", gin.H{"phone": "13900139000", "challenge": answer}, site); result.Code != http.StatusForbidden {
		t.Fatal("an answer was accepted for a different phone")
	}
	request := gin.H{"phone": phone, "challenge": answer}
	if result := post("/auth/phone/code", request, site); result.Code != http.StatusServiceUnavailable {
		t.Fatal("a valid challenge must reach the SMS handler even with its test provider disabled")
	}
	if result := post("/auth/phone/code", request, site); result.Code != http.StatusForbidden {
		t.Fatal("the same challenge was accepted after use")
	}
	const wechat = "https://servicewechat.com/wx-test/19/page-frame.html"
	if result := post("/auth/phone/code", request, wechat); result.Code != http.StatusForbidden {
		t.Fatal("mini-program requests that send a challenge must also consume a valid answer")
	}
	if result := post("/auth/phone/code", gin.H{"phone": phone}, wechat); result.Code != http.StatusServiceUnavailable {
		t.Fatal("the existing mini-program request should still reach its SMS provider")
	}
}
