BINARY  := steward
PKG     := ./cmd/steward
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
TARGETS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64

.PHONY: all build test vet fmt fmt-check install dist clean e2e e2e-live bench-build bench-check

all: fmt-check vet test build

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) $(PKG)

test:
	go test -race ./...

# 장애 주입 시나리오: 빌드한 bin/steward와 가짜 CLI 스크립트로 6건을 실행하고 결과 표를 출력한다(실패 시 비0).
e2e: build
	STEWARD_E2E_BIN=$(CURDIR)/bin/$(BINARY) go test -count=1 -tags=e2e -run '^TestFaultInjection$$' -v ./e2e

# 정책 우회 시나리오: 실제 claude CLI(로그인 필요)로 관리 세션 hook을 시험한다. CI에서는 돌리지 않는다.
# 기록 파일 경로는 STEWARD_E2E_REPORT(기본 e2e/reports/policy-bypass-<시각>.md, 같은 이름의 .json도 씀).
e2e-live: build
	STEWARD_E2E_BIN=$(CURDIR)/bin/$(BINARY) go test -count=1 -tags=e2elive -timeout 60m -run '^TestPolicyBypassLive$$' -v ./e2e

# 평가 벤치마크(bench/README.md). bench-check는 실제 CLI 없이 과제의 기준 해답과 채점기가 맞는지만 본다.
bench-build:
	go build -o bin/steward-bench ./cmd/steward-bench

bench-check:
	go run ./cmd/steward-bench check

vet:
	go vet ./...

fmt:
	gofmt -w .

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt 적용이 필요한 파일:"; echo "$$out"; exit 1; fi

install:
	./scripts/install.sh

dist:
	@for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; \
		out=bin/$(BINARY)-$$os-$$arch; \
		echo "빌드: $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o $$out $(PKG) || exit 1; \
	done

clean:
	rm -rf bin
