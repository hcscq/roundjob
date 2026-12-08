FROM golang:1.24-alpine AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/roundjob ./cmd/scheduler \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/stub-executor ./cmd/stub-executor

# Local verification only. The production image is the final stage.
FROM alpine:3.20 AS stub-executor
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 65532 nonroot
COPY --from=build /out/stub-executor /usr/local/bin/stub-executor
USER 65532:65532
EXPOSE 9999
ENTRYPOINT ["/usr/local/bin/stub-executor"]

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 65532 nonroot
COPY --from=build /out/roundjob /usr/local/bin/roundjob
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/roundjob"]
