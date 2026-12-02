# Build all backend entry points once; Compose can select the process by
# overriding the image entrypoint (for example, /app/migrate).
FROM golang:1.25.11-bookworm AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN mkdir -p /out \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/access-gateway ./cmd/access-gateway \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/webhook-proxy ./cmd/webhook-proxy

FROM gcr.io/distroless/static-debian12:nonroot AS runtime

WORKDIR /app
COPY --from=build --chown=nonroot:nonroot /out/api /app/api
COPY --from=build --chown=nonroot:nonroot /out/migrate /app/migrate
COPY --from=build --chown=nonroot:nonroot /out/access-gateway /app/access-gateway
COPY --from=build --chown=nonroot:nonroot /out/webhook-proxy /app/webhook-proxy
COPY --from=build --chown=nonroot:nonroot /src/migrations /app/migrations

USER nonroot:nonroot
ENTRYPOINT ["/app/api"]
