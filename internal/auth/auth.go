// Package auth 負責 LINE 登入驗證與 API 存取控制。
//
// 流程：前端以 LIFF 取得 ID token → POST /api/login → 後端向 LINE 驗證 ID token、
// 確認白名單 → 發給前端由後端簽章的 session token。之後所有受保護 API 都需在
// Authorization: Bearer <session token> 帶上它；後端只信任 token 內的 userId，
// 不再信任前端自行傳送的 lineUserId。
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SessionTTL 是 session token 的有效期限，到期後前端需重新走 LINE 登入。
const SessionTTL = 30 * 24 * time.Hour

// ErrInvalidIDToken 表示 LINE 拒絕此 ID token（過期、偽造或不屬於本 channel）。
var ErrInvalidIDToken = errors.New("invalid id token")

// IDTokenClaims 是 LINE 驗證 ID token 後回傳的欄位中本服務需要的部分。
type IDTokenClaims struct {
	Sub  string `json:"sub"`  // LINE userId
	Name string `json:"name"` // 顯示名稱，LIFF 需有 profile scope 才會有
}

// IDTokenVerifier 驗證 LIFF ID token；抽成介面方便測試替換。
type IDTokenVerifier interface {
	Verify(ctx context.Context, idToken string) (IDTokenClaims, error)
}

// LineVerifier 透過 LINE 官方端點驗證 ID token，會一併檢查簽章、期限與 client_id。
type LineVerifier struct {
	ChannelID string
	Endpoint  string
	Client    *http.Client
}

const lineVerifyEndpoint = "https://api.line.me/oauth2/v2.1/verify"

// NewLineVerifier 以 LINE Login channel ID 建立驗證器。
func NewLineVerifier(channelID string) *LineVerifier {
	return &LineVerifier{
		ChannelID: channelID,
		Endpoint:  lineVerifyEndpoint,
		Client:    &http.Client{Timeout: 10 * time.Second},
	}
}

// ChannelIDFromLiffID 取出 LIFF ID 的 channel ID 部分（LIFF ID 格式為 <channelId>-<亂碼>）。
func ChannelIDFromLiffID(liffID string) string {
	id, _, found := strings.Cut(strings.TrimSpace(liffID), "-")
	if !found {
		return ""
	}
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return ""
	}
	return id
}

func (v *LineVerifier) Verify(ctx context.Context, idToken string) (IDTokenClaims, error) {
	form := url.Values{"id_token": {idToken}, "client_id": {v.ChannelID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.Endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return IDTokenClaims{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := v.Client.Do(req)
	if err != nil {
		return IDTokenClaims{}, fmt.Errorf("呼叫 LINE 驗證端點失敗: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusBadRequest {
		// LINE 對過期、偽造或 client_id 不符的 token 一律回 400。
		return IDTokenClaims{}, ErrInvalidIDToken
	}
	if res.StatusCode != http.StatusOK {
		return IDTokenClaims{}, fmt.Errorf("LINE 驗證端點回應 HTTP %d", res.StatusCode)
	}
	var claims IDTokenClaims
	if err := json.NewDecoder(res.Body).Decode(&claims); err != nil {
		return IDTokenClaims{}, fmt.Errorf("解析 LINE 驗證結果失敗: %w", err)
	}
	if claims.Sub == "" {
		return IDTokenClaims{}, ErrInvalidIDToken
	}
	return claims, nil
}

// Sessions 簽發與驗證 session token。token 格式：base64url(userId|expUnix).base64url(HMAC)。
type Sessions struct {
	key []byte
	now func() time.Time
}

func NewSessions(key []byte) *Sessions {
	return &Sessions{key: key, now: time.Now}
}

// LoadOrCreateKey 讀取 session 簽章金鑰；檔案不存在時產生 32 bytes 隨機金鑰並存檔。
// 金鑰外流等於任何人都能偽造登入，檔案需與資料庫同樣保管，且不可提交 Git。
func LoadOrCreateKey(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(data)))
		if err != nil || len(key) < 32 {
			return nil, fmt.Errorf("session 金鑰檔格式錯誤: %s", path)
		}
		return key, nil
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("讀取 session 金鑰失敗: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("產生 session 金鑰失敗: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("建立 session 金鑰目錄失敗: %w", err)
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(key)), 0600); err != nil {
		return nil, fmt.Errorf("寫入 session 金鑰失敗: %w", err)
	}
	return key, nil
}

func (s *Sessions) sign(payload string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Issue 為 userId 簽發 session token，回傳 token 與到期時間。
func (s *Sessions) Issue(userID string) (string, time.Time) {
	exp := s.now().Add(SessionTTL).Truncate(time.Second)
	payload := base64.RawURLEncoding.EncodeToString([]byte(userID + "|" + strconv.FormatInt(exp.Unix(), 10)))
	return payload + "." + s.sign(payload), exp
}

// Parse 驗證 token 簽章與期限，成功時回傳 userId。
func (s *Sessions) Parse(token string) (string, error) {
	payload, sig, found := strings.Cut(token, ".")
	if !found || payload == "" || sig == "" {
		return "", errors.New("malformed token")
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(s.sign(payload))) != 1 {
		return "", errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", errors.New("malformed token")
	}
	userID, expStr, found := strings.Cut(string(raw), "|")
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if !found || userID == "" || err != nil {
		return "", errors.New("malformed token")
	}
	if s.now().Unix() >= exp {
		return "", errors.New("token expired")
	}
	return userID, nil
}

// WhitelistPerson 查詢 userId 是否在白名單，回傳其 person（尼／拿，可能為空）。
func WhitelistPerson(ctx context.Context, db *sql.DB, userID string) (person string, ok bool, err error) {
	err = db.QueryRowContext(ctx,
		`SELECT person FROM lineUserWhitelist WHERE user_id = ?`, userID).Scan(&person)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return person, true, nil
}
