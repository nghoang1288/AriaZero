IMAGE ?= ariazero:dev
VERSION ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)

.PHONY: dev build test lint docker smoke

# Run Go server in dev mode (start Vite dev server separately with: cd webui && npm run dev)
dev:
	cd server && go run ./cmd/ariazero-server serve

build:
	cd webui && npm ci && npm run build
	rm -rf server/internal/web/dist && mkdir -p server/internal/web/dist
	cp -r webui/dist/. server/internal/web/dist/
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o ../bin/ariazero-server ./cmd/ariazero-server

test:
	cd server && go test -race ./...
	python3 -m py_compile disk_space_api.py

lint:
	cd server && go vet ./... && golangci-lint run ./...
	cd webui && npm run lint

docker:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

smoke:
	IMAGE=$(IMAGE) ./scripts/smoke_test.sh
