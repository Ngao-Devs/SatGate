package main

import (
	"database/sql"
	"log"
	"net/http"
	"os"
	"strings"

	"satgate/internal/database"
	"satgate/internal/forms"
	"satgate/internal/invoices"
	"satgate/internal/lightning"
	"satgate/internal/messages"
	"satgate/internal/middleware"
	"satgate/internal/webhooks"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
)

func main() {
	dbURL := getenv("DATABASE_URL", "satgate.db")
	webhookSecret := getenv("LIGHTNING_WEBHOOK_SECRET", "satgate-dev-secret")
	port := getenv("PORT", "8080")

	db, err := sql.Open("sqlite3", dbURL)
	if err != nil {
		log.Fatalf("failed to open db: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(5)

	if err := database.RunMigrations(db); err != nil {
		log.Fatalf("migration failed: %v", err)
	}
	if err := database.SeedDefaultForm(db); err != nil {
		log.Fatalf("seed failed: %v", err)
	}

	appEnv := strings.ToLower(getenv("APP_ENV", "production"))
	jwtSecret := getenv("JWT_SECRET", "")
	allowMockTokens := appEnv == "development"

	if appEnv != "development" && jwtSecret == "" {
		log.Fatal("JWT_SECRET must be configured outside development")
	}

	blinkAPIKey := getenv("BLINK_API_KEY", "")
	blinkWalletID := getenv("BLINK_WALLET_ID", "")
	blinkAPIURL := getenv("BLINK_API_URL", lightning.DefaultBlinkEndpoint)
	blinkMockMode := strings.EqualFold(getenv("BLINK_MODE", ""), "mock")

	log.Printf(
		"Blink configured: api_key=%t wallet_id=%t endpoint=%s",
		blinkAPIKey != "",
		blinkWalletID != "",
		blinkAPIURL,
	)

	var invoiceCreator lightning.InvoiceCreator
	if allowMockTokens && (blinkMockMode || blinkAPIKey == "" || blinkWalletID == "") {
		log.Print("Blink running in development mock mode")
		invoiceCreator = &lightning.MockClient{}
	} else {
		invoiceCreator = lightning.NewBlinkClient(blinkAPIKey, blinkWalletID, blinkAPIURL)
	}

	r := gin.Default()
	r.Use(cors.Default())
	registerRoutes(r, db, invoiceCreator, webhookSecret, jwtSecret, allowMockTokens)

	log.Printf("SatGate API listening on :%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

func registerRoutes(
	r *gin.Engine,
	db *sql.DB,
	invoiceCreator lightning.InvoiceCreator,
	webhookSecret string,
	jwtSecret string,
	allowMockTokens bool,
) {
	formRepository := forms.NewRepository(db)
	formService := forms.NewService(formRepository)
	formHandler := forms.NewHandler(formService)

	messageRepository := messages.NewRepository(db)
	messageService := messages.NewService(messageRepository)
	messageHandler := messages.NewHandler(messageService)

	invoiceRepository := invoices.NewRepository(db)
	invoiceService := invoices.NewServiceWithDependencies(invoiceRepository, formService, invoiceCreator)
	invoiceHandler := invoices.NewHandler(invoiceService)

	webhookRepository := webhooks.NewRepository(db)
	webhookService := webhooks.NewService(webhookRepository, invoiceService, webhookSecret)
	webhookHandler := webhooks.NewHandler(webhookService)

	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	protected := r.Group("/api")
	protected.Use(middleware.Auth(jwtSecret, allowMockTokens))

	protected.GET("/forms", formHandler.List)
	protected.POST("/forms", formHandler.Create)
	protected.PUT("/forms/:id", formHandler.Update)
	protected.DELETE("/forms/:id", formHandler.Delete)
	protected.GET("/messages", messageHandler.List)

	r.POST("/api/invoices", invoiceHandler.Create)
	r.GET("/api/invoices/:id", invoiceHandler.Get)

	if allowMockTokens {
		r.POST("/api/invoices/:id/mock-pay", invoiceHandler.MockPay)
	}

	r.POST("/api/webhooks/lightning", webhookHandler.Handle)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
