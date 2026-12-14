.PHONY: all server runner web web-deps web-dev test lint clean migrate-new dev

GO      ?= go
BIN     := bin
LDFLAGS := -s -w

all: server runner web

## Build both binaries (frontend embedded into server)
server:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/forgecid ./cmd/forgecid

runner:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN)/forgerun ./cmd/forgerun

## Install frontend dependencies when package.json changes
web-deps: web/node_modules/.stamp

web/node_modules/.stamp: web/package.json web/package-lock.json
	cd web && npm ci
	@touch $@

## Build frontend then embed into server binary
web: web-deps
	cd web && npm run build
	$(MAKE) server

web-dev:
	cd web && npm run dev

test:
	$(GO) test ./... -count=1

lint:
	$(GO) vet ./...

clean:
	rm -rf $(BIN) web/dist

## Run server with dev config (creates data/forgeci.db)
dev:
	$(GO) run ./cmd/forgecid -config deploy/config/server.dev.toml
