# Dbollo 大菠萝配置中心
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)
BIN     ?= bin/dbollo
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all web build run demo test test-go test-web test-java test-python test-node test-mysql test-postgres load load-cluster bench apollo-e2e keys-e2e dist docker clean

all: build

web:            ## 构建前端（输出到 server/internal/webui/dist，被二进制内嵌）
	cd web && npm ci && npm run build

build: web      ## 构建单个可执行文件 bin/dbollo
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../$(BIN) ./cmd/dbollo

run: build      ## 启动（空库）
	./$(BIN) -addr :8080 -data ./data

demo: build     ## 启动并导入演示数据
	./$(BIN) -addr :8080 -data ./data-demo -demo

test: test-go test-web   ## 运行全部测试

test-go:
	cd server && go vet ./... && go test -race -count=1 ./...

test-web:
	cd web && npx tsc -b && npx vitest run

test-java:      ## Java SDK 测试（集成测试会启动 bin/dbollo，需要 JDK 17+ 与 Maven）
	cd server && CGO_ENABLED=0 go build -o ../$(BIN) ./cmd/dbollo
	cd sdk/java && mvn -B verify -Ddbollo.server.binary=$(CURDIR)/$(BIN) -Ddbollo.it.required=true

test-python:    ## Python SDK 测试（集成测试会启动 bin/dbollo，需要 Python 3.10+，先 pip install -e "sdk/python[test]"）
	cd server && CGO_ENABLED=0 go build -o ../$(BIN) ./cmd/dbollo
	cd sdk/python && DBOLLO_SERVER_BINARY=$(CURDIR)/$(BIN) DBOLLO_IT_REQUIRED=1 python3 -m pytest

test-node:      ## Node.js SDK 测试（集成测试会启动 bin/dbollo，需要 Node.js 20+）
	cd server && CGO_ENABLED=0 go build -o ../$(BIN) ./cmd/dbollo
	cd sdk/node && npm ci && DBOLLO_SERVER_BINARY=$(CURDIR)/$(BIN) DBOLLO_IT_REQUIRED=1 npm test

DB_MYSQL    ?= mysql://root:dbollo@127.0.0.1:3306/
DB_POSTGRES ?= postgres://postgres:dbollo@127.0.0.1:5432/postgres?sslmode=disable

test-mysql:     ## 在 MySQL 上跑服务端测试（含集群与故障切换），需要一个可建库的账号，地址用 DB_MYSQL 覆盖
	cd server && DBOLLO_TEST_DB='$(DB_MYSQL)' go test -race -count=1 ./...

test-postgres:  ## 在 PostgreSQL 上跑服务端测试（含集群与故障切换），地址用 DB_POSTGRES 覆盖
	cd server && DBOLLO_TEST_DB='$(DB_POSTGRES)' go test -race -count=1 ./...

load:           ## 本地压测：推送扇出与拉取吞吐
	cd server && DBOLLO_LOAD=1 go test -count=1 -run TestLoad -v ./internal/httpapi/

load-cluster:   ## 压测 3 副本集群（同一进程内），DBOLLO_TEST_DB 指向 MySQL 或 PostgreSQL
	cd server && DBOLLO_LOAD=1 go test -count=1 -run TestLoadCluster -v ./internal/httpapi/

bench:          ## 完整压测（docs/BENCHMARK.md）：独立进程跑 SQLite 与 PostgreSQL / MySQL 单副本、三副本（需要 Docker），结果写到 bench/results/
	./bench/run.sh

apollo-e2e:     ## 用 Docker 起双环境 Apollo 2.4.0，实测 dbollo import-apollo（需要 Docker、jq、Python 3 + pyyaml）
	./deploy/apollo-e2e/run.sh

keys-e2e:       ## 用 Docker 起 PostgreSQL、Vault、LocalStack，实测从 1.2 升级、三副本在线轮换、迁到 KMS、恢复密钥找回（OLD_BIN 指向 1.2 的二进制）
	python3 -I scripts/keys-e2e.py

dist: web       ## 交叉编译 linux/darwin/windows 发行包到 dist/
	./scripts/dist.sh $(VERSION)

docker:         ## 构建 Docker 镜像
	docker build -t dbollo:$(VERSION) .

clean:
	rm -rf bin dist data data-demo
