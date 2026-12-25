package handler

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"

	"qianfilm/internal/billing"
	"qianfilm/internal/features"
	"qianfilm/internal/model"
)

func (m *MiniContentSafety) verifySignature(signature, timestamp, nonce, encrypted string) bool {
	if m.pushToken == "" || signature == "" || timestamp == "" || nonce == "" {
		return false
	}
	return hmac.Equal([]byte(m.pushSignature(timestamp, nonce, encrypted)), []byte(strings.ToLower(signature)))
}

func (m *MiniContentSafety) pushSignature(timestamp, nonce, encrypted string) string {
	parts := []string{m.pushToken, timestamp, nonce}
	if encrypted != "" {
		parts = append(parts, encrypted)
	}
	sort.Strings(parts)
	digest := sha1.Sum([]byte(strings.Join(parts, ""))) // WeChat message-push signature format.
	return hex.EncodeToString(digest[:])
}

func (m *MiniContentSafety) VerifyPush(c *gin.Context) {
	if !m.verifySignature(c.Query("signature"), c.Query("timestamp"), c.Query("nonce"), "") {
		c.Status(http.StatusUnauthorized)
		return
	}
	c.String(http.StatusOK, "%s", c.Query("echostr"))
}

// decodePush authenticates the ciphertext first and then opens the official
// WeChat AES envelope: random prefix, network-order length, payload, AppID.
func (m *MiniContentSafety) decodePush(key []byte, signature, timestamp, nonce, encrypted string) ([]byte, error) {
	invalid := fmt.Errorf("invalid WeChat message")
	if len(key) != 32 || m.client.appID == "" || encrypted == "" || !m.verifySignature(signature, timestamp, nonce, encrypted) {
		return nil, invalid
	}
	data, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil || len(data) < 32 || len(data)%aes.BlockSize != 0 {
		return nil, invalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, invalid
	}
	cipher.NewCBCDecrypter(block, key[:aes.BlockSize]).CryptBlocks(data, data)
	padding := int(data[len(data)-1])
	if padding < 1 || padding > 32 || padding > len(data) {
		return nil, invalid
	}
	for _, value := range data[len(data)-padding:] {
		if int(value) != padding {
			return nil, invalid
		}
	}
	data = data[:len(data)-padding]
	if len(data) < 20 {
		return nil, invalid
	}
	length := int(binary.BigEndian.Uint32(data[16:20]))
	if length < 1 || length > len(data)-20 || string(data[20+length:]) != m.client.appID {
		return nil, invalid
	}
	return data[20 : 20+length], nil
}

type miniPushEnvelope struct {
	Event   string `json:"Event" xml:"Event"`
	Encrypt string `json:"Encrypt" xml:"Encrypt"`
}

type miniPushReply struct {
	XMLName      xml.Name `json:"-" xml:"xml"`
	Encrypt      string   `json:"Encrypt" xml:"Encrypt"`
	MsgSignature string   `json:"MsgSignature" xml:"MsgSignature"`
	TimeStamp    int64    `json:"TimeStamp" xml:"TimeStamp"`
	Nonce        string   `json:"Nonce" xml:"Nonce"`
}

// Encrypted payment notifications require a structured acknowledgement in
// WeChat's encrypted envelope. Generic notifications can just reply success.
func (m *MiniContentSafety) encodePushReply(key []byte, message, nonce string) (miniPushReply, error) {
	data := make([]byte, 20)
	if _, err := rand.Read(data[:16]); err != nil {
		return miniPushReply{}, err
	}
	binary.BigEndian.PutUint32(data[16:], uint32(len(message)))
	data = append(data, message...)
	data = append(data, m.client.appID...)
	padding := 32 - len(data)%32
	data = append(data, bytes.Repeat([]byte{byte(padding)}, padding)...)
	block, err := aes.NewCipher(key)
	if err != nil {
		return miniPushReply{}, err
	}
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(data, data)
	reply := miniPushReply{Encrypt: base64.StdEncoding.EncodeToString(data), TimeStamp: time.Now().Unix(), Nonce: nonce}
	reply.MsgSignature = m.pushSignature(strconv.FormatInt(reply.TimeStamp, 10), reply.Nonce, reply.Encrypt)
	return reply, nil
}

// Notify keeps the existing virtual-payment callback on the same WeChat URL.
// Moderation verdicts are accepted only from authenticated encrypted messages.
func (m *MiniContentSafety) Notify(c *gin.Context, payment *BillingHandler) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxNotifyBytes))
	if err != nil {
		c.Status(http.StatusRequestEntityTooLarge)
		return
	}
	var envelope miniPushEnvelope
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("<")) {
		err = xml.Unmarshal(raw, &envelope)
	} else {
		err = json.Unmarshal(raw, &envelope)
	}
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	if envelope.Encrypt == "" {
		if envelope.Event == "wxa_media_check" || c.Query("encrypt_type") == "aes" {
			c.Status(http.StatusUnauthorized)
			return
		}
		if payment != nil {
			c.Request.Body = io.NopCloser(bytes.NewReader(raw))
			payment.XpayNotify(c)
		} else if m.verifySignature(c.Query("signature"), c.Query("timestamp"), c.Query("nonce"), "") {
			c.String(http.StatusOK, "success")
		} else {
			c.Status(http.StatusUnauthorized)
		}
		return
	}
	// Turning review off only stops new checks. Keep handling encrypted payment
	// pushes and callbacks for reviews that were already submitted.
	snap := features.Current()
	key := m.savedPushKey(snap)
	if snap.MiniContentKeyCiphertext == "" {
		key = m.legacyPushKey // v288 installations can continue receiving pushes before saving the key in admin.
	}
	clear, err := m.decodePush(key, c.Query("msg_signature"), c.Query("timestamp"), c.Query("nonce"), envelope.Encrypt)
	if err != nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	var event miniPushEnvelope
	if bytes.HasPrefix(bytes.TrimSpace(clear), []byte("<")) {
		err = xml.Unmarshal(clear, &event)
	} else {
		err = json.Unmarshal(clear, &event)
	}
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	if event.Event == "wxa_media_check" {
		m.saveMediaVerdict(c, clear)
	} else if payment != nil && event.Event == "xpay_goods_deliver_notify" {
		status, code, message := payment.handleVerifiedXpayPush(c, clear)
		xmlRequest := bytes.HasPrefix(bytes.TrimSpace(clear), []byte("<"))
		_, body := billing.XpayAck(xmlRequest, code, message)
		reply, err := m.encodePushReply(key, body, c.Query("nonce"))
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		if xmlRequest {
			c.XML(status, reply)
		} else {
			c.JSON(status, reply)
		}
	} else {
		c.String(http.StatusOK, "success")
	}
}

func (m *MiniContentSafety) saveMediaVerdict(c *gin.Context, raw []byte) {
	var event struct {
		MsgType string `json:"MsgType"`
		AppID   string `json:"appid"`
		TraceID string `json:"trace_id"`
		ErrCode *int   `json:"errcode"`
		Result  struct {
			Suggest string `json:"suggest"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &event) != nil || event.MsgType != "event" || event.AppID != m.client.appID ||
		!miniTracePattern.MatchString(event.TraceID) || event.ErrCode == nil {
		c.Status(http.StatusBadRequest)
		return
	}
	state := "failed"
	if *event.ErrCode == 0 {
		switch event.Result.Suggest {
		case "pass", "review", "risky":
			state = event.Result.Suggest
		}
	}
	db := m.db.WithContext(c.Request.Context())
	verdict := model.WechatMediaVerdict{AppID: event.AppID, TraceID: event.TraceID, State: state, ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&verdict).Error; err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	var review model.WechatMediaReview
	if db.Take(&review, "app_id = ? AND trace_id = ?", event.AppID, event.TraceID).Error == nil {
		m.removeAuditCopy(review)
	}
	c.String(http.StatusOK, "success")
}
