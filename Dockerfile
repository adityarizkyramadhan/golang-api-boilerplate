# Stage 1: Build
FROM golang:1.22-alpine AS builder

WORKDIR /app

# Install necessary build tools
RUN apk add --no-cache git

# Copy go.mod and go.sum (if exists)
COPY go.mod go.sum* ./

# Download dependencies
RUN go mod download

# Copy source code
COPY . .

# Build the application
# CGO_ENABLED=0 is required for distroless/static
# -ldflags="-w -s" strips debug information for smaller binary
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o server ./cmd/api

# Stage 2: Production
# Use distroless/static for security and minimal footprint
FROM gcr.io/distroless/static-debian12

WORKDIR /app

# Copy the binary from builder
COPY --from=builder /app/server .

# Run as non-root user (distroless/static defines a non-root user 'nonroot')
USER nonroot:nonroot

# Expose application port
EXPOSE 8080

# Run the application
CMD ["./server"]
