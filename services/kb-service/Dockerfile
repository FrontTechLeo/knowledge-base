FROM golang:1.24-alpine AS builder

WORKDIR /src
ENV GOTOOLCHAIN=auto \
    GOPROXY=https://goproxy.cn,direct

RUN apk add --no-cache git ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o /app/kb-service ./services/kb-service/cmd

FROM alpine:latest

WORKDIR /app
RUN apk add --no-cache git ca-certificates tzdata curl

COPY --from=builder /app/kb-service /app/kb-service
COPY services/kb-service/conf /app/conf

ENV TZ=Asia/Shanghai \
    KB_REPO_DIR=/app/data/repo \
    METRICS_PORT=:19193

EXPOSE 19103 19193

CMD ["/app/kb-service", "-conf", "/app/conf/trpc_go.yaml"]
