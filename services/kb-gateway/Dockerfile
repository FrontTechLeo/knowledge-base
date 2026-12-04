FROM golang:1.24-alpine AS builder

WORKDIR /src
ENV GOTOOLCHAIN=auto \
    GOPROXY=https://goproxy.cn,direct

RUN apk add --no-cache git ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o /app/kb-gateway ./services/kb-gateway/cmd

FROM alpine:latest

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata curl

COPY --from=builder /app/kb-gateway /app/kb-gateway
COPY services/kb-gateway/conf /app/conf

ENV TZ=Asia/Shanghai \
    HTTP_PORT=:18180 \
    METRICS_PORT=:18190

EXPOSE 18180 18190

CMD ["/app/kb-gateway"]
