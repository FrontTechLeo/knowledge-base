.PHONY: all proto-gen build test test-go test-web run-service run-gateway build-cli install-cli docker-build docker-up docker-down clean

export PATH := $(PATH):$(HOME)/Softwares/gopath/bin
export GOPROXY := https://goproxy.cn,direct

all: build

proto-gen:
	mkdir -p gen/go/trpc/kb/v1
	protoc -I proto --go_out=gen/go --go_opt=module=knowledge-base/gen/go proto/kb/v1/kb.proto
	trpc create --protofile=proto/kb/v1/kb.proto --rpconly --nogomod --mock=false --multi-version -o gen/go/trpc/kb/v1 -d proto

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/kb-service ./services/kb-service/cmd
	CGO_ENABLED=0 go build -o bin/kb-gateway ./services/kb-gateway/cmd
	CGO_ENABLED=0 go build -o bin/kb-sync ./cli/kb-sync

build-cli:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/kb-sync ./cli/kb-sync

install-cli: build-cli
	mkdir -p $(HOME)/.local/bin
	cp bin/kb-sync $(HOME)/.local/bin/kb-sync
	chmod +x $(HOME)/.local/bin/kb-sync

test: test-go test-web

test-go:
	go test -v ./...

test-web:
	cd web && npm test && npm run build

docker-build:
	docker compose -p knowledge-base -f deploy/docker-compose.yml build

docker-up:
	docker compose -p knowledge-base -f deploy/docker-compose.yml up -d --remove-orphans

docker-down:
	docker compose -p knowledge-base -f deploy/docker-compose.yml down

clean:
	rm -rf bin web/dist
