BINARY      := bin/ai-task-bridge
CLI_BINARY  := bin/ai-task-bridge-cli
GO          := go
VERSION     ?= 0.2.2
LDFLAGS     := -s -w -X main.version=$(VERSION)
DIST_DIR    := dist
PKG_NAME    := ai-task-bridge

# nfpm.yaml で使うメタ情報(packaging 時に環境変数で上書き可能)
MAINTAINER  ?= AI Task Bridge Maintainers <babashunsuke@users.noreply.github.com>
VENDOR      ?= AI Task Bridge Project
HOMEPAGE    ?= https://github.com/babashunsuke/ai-task-bridge
export VERSION MAINTAINER VENDOR HOMEPAGE

.PHONY: all build cli test test-race vet fmt lint tidy clean install-config \
        run check gitea-check docs deb deb-verify

all: build cli

build:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) ./cmd/ai-task-bridge

cli:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(CLI_BINARY) ./cmd/ai-task-bridge-cli

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy

lint: vet
	@echo "vet passed"

check: build cli vet test-race
	@echo "check passed"

clean:
	rm -rf bin $(DIST_DIR)

# Debian パッケージ生成 (要: nfpm, dpkg-deb)
deb: build cli
	@command -v nfpm >/dev/null 2>&1 || { echo "nfpm が見つかりません: https://nfpm.goreleaser.com" >&2; exit 1; }
	@mkdir -p $(DIST_DIR)
	nfpm package --config nfpm.yaml --packager deb --target $(DIST_DIR)/
	@echo "生成しました:"; ls -l $(DIST_DIR)/*.deb

# 生成した DEB の内容確認 + ユニットの ExecStart が実在するか検証
deb-verify:
	@f=$$(ls $(DIST_DIR)/*.deb 2>/dev/null | head -1); \
	test -n "$$f" || { echo "DEB がありません。先に make deb" >&2; exit 1; }; \
	dpkg-deb --info "$$f"; \
	echo "==== 収録ファイル ===="; \
	dpkg-deb --contents "$$f"; \
	echo "==== ExecStart / Documentation の整合性 ===="; \
	tmp=$$(mktemp -d); dpkg-deb -x "$$f" "$$tmp"; \
	exec_path=$$(grep -oP '^ExecStart=\K\S+' deploy/systemd/ai-task-bridge.service); \
	doc_path=$$(grep -oP '^Documentation=file://\K\S+' deploy/systemd/ai-task-bridge.service); \
	rc=0; \
	if [ -x "$$tmp$$exec_path" ]; then echo "OK  ExecStart      $$exec_path"; \
	  else echo "NG  ExecStart      $$exec_path (パッケージ内に無い)"; rc=1; fi; \
	if [ -f "$$tmp$$doc_path" ]; then echo "OK  Documentation  $$doc_path"; \
	  else echo "NG  Documentation  $$doc_path (パッケージ内に無い)"; rc=1; fi; \
	rm -rf "$$tmp"; exit $$rc

# 開発用: ローカルでサーバを起動する(設定は環境変数 CONFIG で指定)
CONFIG ?= /tmp/ai-task-bridge-dev/config.yaml
run: build
	$(BINARY) --config $(CONFIG)

# 設定ファイルの検証
validate: cli
	$(CLI_BINARY) --config $(CONFIG) config validate

# Gitea 接続確認(要設定)
gitea-check: cli
	$(CLI_BINARY) --config $(CONFIG) gitea ping

# テスト結果をファイルに保存
test-report:
	@mkdir -p tests/results
	$(GO) test -race -v ./... 2>&1 | tee tests/results/test-$(shell date +%Y%m%d-%H%M%S).log
	$(GO) vet ./... 2>&1 | tee tests/results/vet-$(shell date +%Y%m%d-%H%M%S).log
