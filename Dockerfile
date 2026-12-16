# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:26.15.0-bookworm@sha256:b355f0cc26c413eda7a4e04be3d14a992b5aa37ee2a5d772f626f01f77c47255 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build && test -f dist/index.html

FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm AS build
ARG TARGETOS TARGETARCH
# VERSION is stamped into the binary (internal/buildinfo). The default is used only by plain builds.
ARG VERSION=dev
WORKDIR /src
COPY . .
COPY --from=web /src/web/dist/ ./web/static/
# Cross-compile on the build host so arm64 images never run Go under emulation.
RUN test -f web/static/index.html \
    && CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -ldflags="-s -w -X github.com/CallHarborMCP/callharbor/internal/buildinfo.version=${VERSION}" -o /out/callharbor ./cmd/callharbor \
    && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
ENV CALLHARBOR_LISTEN_ADDR=:8080 \
    CALLHARBOR_DATA_DIR=/data
COPY --from=build /out/callharbor /usr/local/bin/callharbor
COPY --from=build --chown=nonroot:nonroot /out/data /data
VOLUME ["/data"]
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/callharbor"]
