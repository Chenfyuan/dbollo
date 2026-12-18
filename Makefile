# Dbollo 大菠萝配置中心
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)
BIN     ?= bin/dbollo
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all web build run demo test test-go test-web test-java load dist docker clean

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

load:           ## 本地压测：推送扇出与拉取吞吐
	cd server && DBOLLO_LOAD=1 go test -count=1 -run TestLoad -v ./internal/httpapi/

dist: web       ## 交叉编译 linux/darwin/windows 发行包到 dist/
	./scripts/dist.sh $(VERSION)

docker:         ## 构建 Docker 镜像
	docker build -t dbollo:$(VERSION) .

clean:
	rm -rf bin dist data data-demo
