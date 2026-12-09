VERSION ?= 0.1.0-dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: web build build-go vet test

web:
	cd web && npm ci && npm run build

build-go:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/kernmd ./cmd/kernmd

build: web build-go

vet:
	go vet ./...

test:
	go test ./...
