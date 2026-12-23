FROM node:22-alpine AS webbuild
WORKDIR /src/web
COPY web/package.json web/package-lock.json web/tsconfig.base.json ./
COPY web/packages ./packages
COPY web/apps ./apps
RUN npm ci --no-audit --no-fund && npm run typecheck && npm run build

FROM golang:1.22-alpine AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=webbuild /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/roundjob ./cmd/scheduler \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stub-executor ./cmd/stub-executor \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ws-agent ./cmd/ws-agent

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 65532 nonroot
COPY --from=build /out/roundjob /usr/local/bin/roundjob
COPY --from=build /out/stub-executor /usr/local/bin/stub-executor
COPY --from=build /out/ws-agent /usr/local/bin/ws-agent
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/roundjob"]
