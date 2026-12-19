.PHONY: check fmt fmt-check vet test build load proto-check db-check boundary-check

check: fmt-check vet test

fmt:
	gofmt -w .

fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt 检查失败，以下文件未格式化："; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet:
	go vet ./...

test:
	go test ./...

build:
	@mkdir -p build
	go build -trimpath -o build/daer ./cmd/daer

# load 在本地启动进程内网关并执行压测；可用 ROOMS / PARALLEL 覆盖规模。
load:
	go run ./cmd/daerload -rooms $${ROOMS:-200} -parallel $${PARALLEL:-50}

# proto-check 校验后端与 web-client 的 proto 副本是否一致。
proto-check:
	./scripts/check-proto-sync.sh

# db-check 校验 SQL/驱动只在 pkg/database，存储层无反向依赖。
db-check:
	./scripts/check-db-boundary.sh

# boundary-check 汇总所有模块边界校验。
boundary-check: proto-check db-check
