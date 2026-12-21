# Imagen opcional de bgh (D-20). Datos y config en el volumen /data.
#   docker compose run --rm bgh init --admin TU_USUARIO
#   docker compose up -d
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/calli97/Boardgames-host/internal/version.Version=${VERSION}" \
    -o /out/bgh ./cmd/bgh

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/bgh /usr/local/bin/bgh
ENV BGH_CONFIG=/data/config.toml BGH_DATA=/data
VOLUME /data
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/bgh"]
CMD ["start"]
