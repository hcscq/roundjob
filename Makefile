.PHONY: test fmt up demo

test:
	go test ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

up:
	docker compose -f deploy/docker-compose.yml up --build

demo:
	docker compose -f deploy/docker-compose.yml --profile demo up --build
