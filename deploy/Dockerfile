FROM golang:1.22-alpine AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/roundjob ./cmd/scheduler \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stub-executor ./cmd/stub-executor

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 65532 nonroot
COPY --from=build /out/roundjob /usr/local/bin/roundjob
COPY --from=build /out/stub-executor /usr/local/bin/stub-executor
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/roundjob"]
