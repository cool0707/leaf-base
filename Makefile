.PHONY: build web test release

LDFLAGS := -s -w
export CGO_ENABLED := 0

build: web
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/ ./cmd/leaf-base

web:
	cd web && npm ci && npm run build

test:
	go vet ./...
	go test ./...
	cd web && npm run check && npm test

release: web
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/leaf-base-windows-amd64.exe ./cmd/leaf-base
	GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/leaf-base-linux-amd64 ./cmd/leaf-base
