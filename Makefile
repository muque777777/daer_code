.PHONY: check fmt fmt-check vet test build load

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
