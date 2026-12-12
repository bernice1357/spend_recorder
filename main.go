package main

import (
	"database/sql"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"

	"cash_carole_record/internal/auth"
	"cash_carole_record/internal/config"
	"cash_carole_record/internal/line"
	"cash_carole_record/internal/logging"
	"cash_carole_record/internal/record"
)

func main() {
	appLog, err := logging.NewDailyWriter("logs", "app")
	if err != nil {
		log.Fatalf("[log] 開啟一般日誌失敗: %v", err)
	}
	log.SetOutput(io.MultiWriter(os.Stderr, appLog))
	defer func() {
		log.SetOutput(os.Stderr)
		if err := appLog.Close(); err != nil {
			log.Printf("[log] 關閉一般日誌失敗: %v", err)
		}
	}()

	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("[config] %v", err)
	}

	ginLog, err := logging.NewDailyWriter("logs", "gin")
	if err != nil {
		log.Fatalf("[log] 開啟 Gin 日誌失敗: %v", err)
	}
	defer func() {
		if err := ginLog.Close(); err != nil {
			log.Printf("[log] 關閉 Gin 日誌失敗: %v", err)
		}
	}()
	webhookLog, err := logging.NewDailyWriter("logs", "webhook")
	if err != nil {
		log.Fatalf("[log] 開啟 webhook 日誌失敗: %v", err)
	}
	defer func() {
		if err := webhookLog.Close(); err != nil {
			log.Printf("[log] 關閉 webhook 日誌失敗: %v", err)
		}
	}()
	webhookLogger := log.New(webhookLog, "", log.LstdFlags)
	gin.DisableConsoleColor()
	gin.DefaultWriter = ginLog
	gin.DefaultErrorWriter = ginLog

	client, err := line.NewClient(cfg.ChannelAccessToken)
	if err != nil {
		log.Fatalf("[line] 初始化 client 失敗: %v", err)
	}

	db, err := record.InitDB("data/records.db")
	if err != nil {
		log.Fatalf("[record] 初始化 SQLite 失敗: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Printf("[record] 關閉 SQLite 失敗: %v", err)
		}
	}()
	analyzer := record.NewAnalyzer(db, cfg.GeminiAPIKey, cfg.GeminiModel)
	stopMealReminder := line.StartDailyMealReminder(db, client, cfg.PublicBaseURL)
	defer stopMealReminder()

	channelID := cfg.LineLoginChannelID
	if channelID == "" {
		channelID = auth.ChannelIDFromLiffID(cfg.LiffID)
	}
	if channelID == "" {
		log.Printf("[auth] 無法取得 LINE Login channel ID（請設定 LIFF_ID 或 LINE_LOGIN_CHANNEL_ID），網頁登入將失敗")
	}
	sessionKey, err := auth.LoadOrCreateKey("data/session.key")
	if err != nil {
		log.Fatalf("[auth] %v", err)
	}
	authHandler := auth.NewHandler(db, auth.NewLineVerifier(channelID), auth.NewSessions(sessionKey))

	r := newRouter(db, authHandler, cfg.LiffID,
		line.WebhookHandler(client, cfg.ChannelSecret, db, analyzer, webhookLogger))

	addr := ":" + cfg.Port
	log.Printf("[main] 服務啟動，監聽 %s", addr)
	if err := r.Run(addr); err != nil {
		log.Fatalf("[main] %v", err)
	}
}

// newRouter 設定所有路由。除了 webhook（LINE 簽章驗證）、登入、LIFF 設定、前端日誌與靜態檔案外，
// 所有 /api 路由都需通過 session 驗證。
func newRouter(db *sql.DB, authHandler *auth.Handler, liffID string, webhook gin.HandlerFunc) *gin.Engine {
	recHandler := record.NewHandler(db)
	r := gin.Default()

	r.POST("/webhook", webhook)
	r.POST("/api/login", authHandler.Login)
	r.POST("/api/log", func(c *gin.Context) {
		var req struct {
			Msg   string `json:"msg" binding:"required,max=4096"`
			Level string `json:"level" binding:"omitempty,oneof=info warn error"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			log.Printf("[frontend-log] 解析日誌請求失敗: %v", err)
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		if req.Level == "" {
			req.Level = "info"
		}
		log.Printf("[frontend-log] level=%s message=%q", req.Level, req.Msg)
		c.JSON(200, gin.H{"ok": true})
	})
	r.GET("/api/liff-config", func(c *gin.Context) {
		c.JSON(200, gin.H{"liffId": liffID})
	})

	api := r.Group("/api", authHandler.Middleware())
	api.POST("/records", recHandler.Create)
	api.PUT("/records/:id", recHandler.Update)
	api.DELETE("/records/:id", recHandler.Delete)
	api.GET("/records", recHandler.List)
	api.GET("/settlement", recHandler.Settlement)
	api.GET("/me", recHandler.Me)
	api.GET("/spend-categories", recHandler.ListSpendCategories)
	api.POST("/spend-categories", recHandler.CreateSpendCategory)

	// 未匹配到路由時，fallback 到靜態檔案
	fileServer := http.FileServer(http.Dir("internal/web-frontend"))
	r.NoRoute(func(c *gin.Context) {
		// 要求瀏覽器每次向伺服器確認是否有新版（未變更時回 304），避免 LINE 內建瀏覽器沿用舊版 JS。
		c.Header("Cache-Control", "no-cache")
		fileServer.ServeHTTP(c.Writer, c.Request)
	})
	return r
}
