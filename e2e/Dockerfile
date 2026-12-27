# Test-only images for the Compose end-to-end suite. None of this ships in the
# production image; the production Dockerfile at the repository root is built
# unmodified for the callharbor service.

FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY . .
# e2esim is the simulator and init binary. The sut is the compiled e2e test
# package, built with the e2e tag so the default `go test ./...` never sees it.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/e2esim ./scripts/e2esim \
    && CGO_ENABLED=0 go test -c -tags e2e -trimpath -o /out/e2e.test ./e2e \
    && mkdir -p /seed/run/secrets /seed/run/sut-state \
    && chown -R 65532:65532 /seed/run

# Every service runs as uid 65532, the same uid as the distroless callharbor
# image, so the 0600 secrets written by init are readable by their users.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build --chown=65532:65532 /seed/run /run
COPY --from=build /out/e2esim /usr/local/bin/e2esim
COPY --from=build /out/e2e.test /usr/local/bin/e2e.test
USER 65532:65532
