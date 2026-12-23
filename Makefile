.PHONY: test test-race vet fmt build web-install web-build distro-test distro-build up demo

web-install:
	cd web && npm install

web-build:
	cd web && npm run typecheck && npm run build

vet:
	go vet ./...

test:
	go test ./...

test-race:
	go test -race -count=1 ./...

build:
	go build ./cmd/scheduler ./cmd/stub-executor ./cmd/ws-agent

distro-test:
	cd examples/custom-distro/web && npm install && npm run build
	cd examples/custom-distro && go vet ./... && go test -race -count=1 ./...

distro-build:
	cd examples/custom-distro/web && npm install && npm run build
	cd examples/custom-distro && go build -o custom-distro .

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*' -not -path './web/node_modules/*')

up:
	docker compose -f deploy/docker-compose.yml up --build

demo:
	docker compose -f deploy/docker-compose.yml --profile demo up --build
