package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog/log"
)

type responseWriterInterceptor struct {
	gin.ResponseWriter
	body *bytes.Buffer
}

func (w *responseWriterInterceptor) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

func (w *responseWriterInterceptor) WriteString(s string) (int, error) {
	w.body.WriteString(s)
	return w.ResponseWriter.WriteString(s)
}

type IdempotencyConfig struct {
	Expiration time.Duration
	KeyHeader  string
}

func Idempotency(rdb *redis.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader("X-Idempotency-Key")
		if key == "" {
			c.Next()
			return
		}

		ctx := c.Request.Context()
		redisKey := fmt.Sprintf("idempotency:%s", key)

		// Check if key exists
		val, err := rdb.Get(ctx, redisKey).Result()
		if err == nil {
			// Key exists. If it's a cached response, return it.
			// If it's "processing", return 409 Conflict (or 429).
			if val == "PROCESSING" {
				c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "Request already in progress"})
				return
			}

			// If we stored the response, we could return it here.
			// For simplicity in this boilerplate, we return the stored status/response.
			// Assuming we store JSON of the response.
			var cachedResp map[string]interface{}
			if json.Unmarshal([]byte(val), &cachedResp) == nil {
				c.AbortWithStatusJSON(http.StatusOK, cachedResp) // Simplified: assumes 200 OK for cached responses
				return
			}

			// Fallback
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "Request already processed"})
			return
		} else if err != redis.Nil {
			log.Error().Err(err).Msg("Redis error in idempotency middleware")
			c.Next() // Fail open or closed? Usually fail open or error. Let's proceed.
			return
		}

		// Set key to PROCESSING with a short TTL to prevent deadlock if crash
		if setErr := rdb.SetNX(ctx, redisKey, "PROCESSING", 1*time.Minute).Err(); setErr != nil {
			log.Error().Err(setErr).Msg("Redis error setting idempotency key")
			c.Next()
			return
		}

		// Use interceptor to capture response
		writer := &responseWriterInterceptor{
			ResponseWriter: c.Writer,
			body:           bytes.NewBufferString(""),
		}
		c.Writer = writer

		c.Next()

		// After request is processed
		if c.Writer.Status() >= 200 && c.Writer.Status() < 300 {
			// Save response to Redis
			// In a real system, you might want to save headers too.
			// Here we just save the body.
			// Also, we should parse the body to JSON to store it if we want to return JSON.
			// Or just store the raw string.

			// We can try to unmarshal the body to map[string]interface{} to ensure it is valid JSON
			// and then store it.
			var respBody interface{}
			if err := json.Unmarshal(writer.body.Bytes(), &respBody); err == nil {
				respBytes, _ := json.Marshal(respBody)
				rdb.Set(context.Background(), redisKey, respBytes, 24*time.Hour)
			} else {
				// If not JSON, maybe just mark as completed?
				rdb.Set(context.Background(), redisKey, "COMPLETED", 24*time.Hour)
			}
		} else {
			// If request failed, remove the key so it can be retried
			rdb.Del(context.Background(), redisKey)
		}
	}
}
