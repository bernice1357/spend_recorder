package auth

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// ContextUserIDKey 是中介層驗證通過後，存放登入者 LINE userId 的 gin context key。
const ContextUserIDKey = "authLineUserID"

// UserID 取得中介層驗證過的登入者 userId；只能在 Middleware 之後的 handler 使用。
func UserID(c *gin.Context) string {
	return c.GetString(ContextUserIDKey)
}

type Handler struct {
	db       *sql.DB
	verifier IDTokenVerifier
	sessions *Sessions
}

func NewHandler(db *sql.DB, verifier IDTokenVerifier, sessions *Sessions) *Handler {
	return &Handler{db: db, verifier: verifier, sessions: sessions}
}

// Login 處理 POST /api/login：驗證 LIFF ID token 與白名單後簽發 session token。
func (h *Handler) Login(c *gin.Context) {
	var req struct {
		IDToken string `json:"idToken" binding:"required,max=4096"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "idToken is required"})
		return
	}
	claims, err := h.verifier.Verify(c.Request.Context(), req.IDToken)
	if errors.Is(err, ErrInvalidIDToken) {
		log.Printf("[auth] 登入失敗: LINE 拒絕 ID token（過期或無效）")
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid id token", "code": "id_token_invalid"})
		return
	}
	if err != nil {
		log.Printf("[auth] 登入失敗: 驗證 ID token 時發生錯誤: %v", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "failed to verify id token"})
		return
	}
	person, ok, err := WhitelistPerson(c.Request.Context(), h.db, claims.Sub)
	if err != nil {
		log.Printf("[auth] 登入失敗: 查詢白名單錯誤: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to query whitelist"})
		return
	}
	if !ok {
		log.Printf("[auth] 登入拒絕: 使用者不在白名單")
		c.JSON(http.StatusForbidden, gin.H{"error": "line user is not authorized", "code": "not_whitelisted"})
		return
	}
	displayName := strings.TrimSpace(claims.Name)
	if displayName != "" {
		// 名稱來自 LINE 驗證過的 ID token，只用於顯示，更新失敗不影響登入。
		if _, err := h.db.Exec(`UPDATE lineUserWhitelist SET display_name = ? WHERE user_id = ?`,
			displayName, claims.Sub); err != nil {
			log.Printf("[auth] 更新白名單顯示名稱失敗: %v", err)
		}
	}
	token, exp := h.sessions.Issue(claims.Sub)
	log.Printf("[auth] 登入成功: person=%q", person)
	c.JSON(http.StatusOK, gin.H{
		"token":       token,
		"expiresAt":   exp.Unix(),
		"userId":      claims.Sub,
		"person":      person,
		"displayName": displayName,
	})
}

// Middleware 要求有效的 session token，且使用者仍在白名單（移出白名單即時失效）。
func (h *Handler) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		token, found := strings.CutPrefix(header, "Bearer ")
		if !found || strings.TrimSpace(token) == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "login required", "code": "login_required"})
			return
		}
		userID, err := h.sessions.Parse(strings.TrimSpace(token))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid session", "code": "login_required"})
			return
		}
		_, ok, err := WhitelistPerson(c.Request.Context(), h.db, userID)
		if err != nil {
			log.Printf("[auth] 驗證 session 時查詢白名單錯誤: %v", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "failed to query whitelist"})
			return
		}
		if !ok {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "line user is not authorized", "code": "not_whitelisted"})
			return
		}
		c.Set(ContextUserIDKey, userID)
		c.Next()
	}
}
