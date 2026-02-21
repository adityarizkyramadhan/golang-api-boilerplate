package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bytedance/sonic"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/aditya-project/golang-api-boilerplate/internal/infra/database"
	"github.com/aditya-project/golang-api-boilerplate/internal/infra/redis"
	"github.com/aditya-project/golang-api-boilerplate/internal/middleware"
	"github.com/aditya-project/golang-api-boilerplate/pkg/logger"
	"github.com/aditya-project/golang-api-boilerplate/pkg/telemetry"

	// User Domain
	userHandler "github.com/aditya-project/golang-api-boilerplate/internal/delivery/http"
	userRepo "github.com/aditya-project/golang-api-boilerplate/internal/repository/postgres"
	userUsecase "github.com/aditya-project/golang-api-boilerplate/internal/usecase"
)

func main() {
	// 1. Initialize Logger
	logger.Init("boilerplate-service", false)
	log.Info().Msg("Starting application...")

	// 2. Initialize Telemetry (OpenTelemetry)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	shutdownOTel, err := telemetry.SetupOTelSDK(ctx, "boilerplate-service")
	if err != nil {
		log.Error().Err(err).Msg("Failed to setup OpenTelemetry")
		// Continue without telemetry or exit depending on criticality
	}
	defer func() {
		if shutdownOTel != nil {
			if err := shutdownOTel(context.Background()); err != nil {
				log.Error().Err(err).Msg("Failed to shutdown OpenTelemetry")
			}
		}
	}()

	// 3. Initialize Database
	dbConfig := database.Config{
		Host:     os.Getenv("DB_HOST"),
		Port:     os.Getenv("DB_PORT"),
		User:     os.Getenv("DB_USER"),
		Password: os.Getenv("DB_PASSWORD"),
		DBName:   os.Getenv("DB_NAME"),
		SSLMode:  "disable", // Should be strictly configured in prod
	}
	pool, err := database.NewPool(ctx, dbConfig)
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to connect to database")
	}
	defer pool.Close()

	// 4. Initialize Redis
	redisConfig := redis.Config{
		Addr:     os.Getenv("REDIS_ADDR"),
		Password: os.Getenv("REDIS_PASSWORD"),
		DB:       0,
	}
	rdb, err := redis.New(redisConfig)
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to connect to redis")
	}
	defer rdb.Close()

	// 5. Setup Gin
	gin.SetMode(gin.ReleaseMode)
	r := gin.New() // Use New() to avoid default Logger and Recovery

	// Custom Recovery with Zerolog
	r.Use(gin.Recovery())

	// Request Logging Middleware
	r.Use(func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		query := c.Request.URL.RawQuery

		c.Next()

		latency := time.Since(start)
		log.Info().
			Int("status", c.Writer.Status()).
			Str("method", c.Request.Method).
			Str("path", path).
			Str("query", query).
			Str("ip", c.ClientIP()).
			Dur("latency", latency).
			Msg("Request")
	})

	// Idempotency Middleware
	r.Use(middleware.Idempotency(rdb))

	// 5.1 Initialize User Domain (Dependency Injection)
	// Import the user repository package (add the missing import)
	// Assuming the package path is github.com/aditya-project/golang-api-boilerplate/internal/modules/user/repository
	uRepo := userRepo.NewPostgresUserRepo(pool)
	uUsecase := userUsecase.NewUserUsecase(uRepo, 5*time.Second) // 5s timeout
	userHandler.NewUserHandler(r, uUsecase)

	// Health Check
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Use Sonic for JSON (Example usage in handler)
	r.GET("/sonic-test", func(c *gin.Context) {
		data := map[string]string{"message": "hello world"}
		jsonBytes, err := sonic.Marshal(data)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "application/json", jsonBytes)
	})

	// 6. Server Hardening
	srv := &http.Server{
		Addr:           ":8080",
		Handler:        r,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   10 * time.Second,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 1 << 20, // 1 MB
	}

	// 7. Graceful Shutdown
	go func() {
		log.Info().Msg("Server listening on :8080")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal().Err(err).Msg("Server forced to shutdown")
		}
	}()

	// Wait for interrupt signal to gracefully shutdown the server with a timeout of 5 seconds.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info().Msg("Shutting down server...")

	ctx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()

	if err := srv.Shutdown(ctx); err != nil {
		log.Fatal().Err(err).Msg("Server forced to shutdown")
	}

	log.Info().Msg("Server exiting")
}
