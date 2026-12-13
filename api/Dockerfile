# Build stage
FROM golang:1.26-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/api ./cmd/api && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /app/seed-demo ./cmd/seed-demo

# Final runner stage
FROM alpine:3.20

WORKDIR /app

COPY --from=builder /app/api /app/api
COPY --from=builder /app/seed-demo /app/seed-demo

EXPOSE 8080

ENTRYPOINT ["/app/api"]
