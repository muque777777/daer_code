.PHONY: check fmt fmt-check vet test build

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
	CGO_ENABLED=1 go build --trimpath --buildmode=plugin -o build/backend.so ./cmd
