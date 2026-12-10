FROM golang:1.24-alpine AS builder

WORKDIR /src
ENV GOTOOLCHAIN=auto \
    GOPROXY=https://goproxy.cn,direct

RUN apk add --no-cache git ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o /app/kb-gateway ./services/kb-gateway/cmd

# Cross-compile self-hosted kb-sync CLI binaries for one-line install.sh distribution
RUN mkdir -p /app/cli-bin && \
    CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -ldflags="-s -w" -o /app/cli-bin/kb-sync-linux-amd64       ./cli/kb-sync && \
    CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -ldflags="-s -w" -o /app/cli-bin/kb-sync-linux-arm64       ./cli/kb-sync && \
    CGO_ENABLED=0 GOOS=darwin  GOARCH=amd64 go build -ldflags="-s -w" -o /app/cli-bin/kb-sync-darwin-amd64      ./cli/kb-sync && \
    CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -ldflags="-s -w" -o /app/cli-bin/kb-sync-darwin-arm64      ./cli/kb-sync && \
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o /app/cli-bin/kb-sync-windows-amd64.exe ./cli/kb-sync && \
    CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -ldflags="-s -w" -o /app/cli-bin/kb-sync-windows-arm64.exe ./cli/kb-sync

FROM alpine:latest

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata curl

COPY --from=builder /app/kb-gateway /app/kb-gateway
COPY --from=builder /app/cli-bin /app/cli-bin
COPY services/kb-gateway/conf /app/conf

ENV TZ=Asia/Shanghai \
    HTTP_PORT=:18180 \
    METRICS_PORT=:18190 \
    KB_CLI_BIN_DIR=/app/cli-bin

EXPOSE 18180 18190

CMD ["/app/kb-gateway"]
