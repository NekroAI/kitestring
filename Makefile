# 显示的版本号与 VERSION 文件、Release 包一致，不带前导 v（标签仍叫 v0.2.0）
VERSION ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo dev))
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
# 构建时间（UTC），网页「关于」显示（R-544）
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X github.com/NekroAI/kitestring/internal/version.Version=$(VERSION) -X github.com/NekroAI/kitestring/internal/version.Commit=$(COMMIT) -X github.com/NekroAI/kitestring/internal/version.BuildTime=$(BUILD_TIME)

.PHONY: build test vet clean deploy

# 构建和测试降优先级（R-382）：本机的 Hub 和全量测试 / 构建抢 CPU 时网页接口会慢到几秒，
# 所以 go build / go test 用 nice -n 10，测试再限 -p 4（同时最多 4 个包）。要全速跑时：make test NICE= GOTEST_P=
NICE     ?= nice -n 10
GOTEST_P ?= -p 4

# bin/ks-launcher 是 Hub 的固定启动器（R-354，macOS 用）：不带版本号，内容只随源码和 Go 版本变；装好后部署不替换它
build:
	CGO_ENABLED=0 $(NICE) go build -trimpath -ldflags "$(LDFLAGS)" -o bin/ks ./cmd/ks
	CGO_ENABLED=0 $(NICE) go build -trimpath -ldflags "-s -w" -o bin/ks-launcher ./cmd/ks-launcher

test:
	$(NICE) go test $(GOTEST_P) ./...

vet:
	go vet ./...

# 本机部署：构建、备份、替换、重启、核对，失败自动回滚。可传 DEPLOY_REF=<提交> 部署指定提交。
deploy: DEPLOY_REF ?=
deploy:
	scripts/deploy.sh $(DEPLOY_REF)

clean:
	rm -rf bin dist
