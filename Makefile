.PHONY: test fmt up demo xxl-core-it k8s-cronjob-it

test:
	go test ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './vendor/*')

up:
	docker compose -f deploy/docker-compose.yml up --build

demo:
	docker compose -f deploy/docker-compose.yml --profile demo up --build

xxl-core-it:
	bash scripts/xxl-core-it.sh

k8s-cronjob-it:
	bash scripts/k8s-cronjob-it.sh
