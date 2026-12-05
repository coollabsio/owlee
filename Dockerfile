# syntax=docker/dockerfile:1.7
# UI assets are architecture-independent. Build them on BUILDPLATFORM so
# a cross-build does not emulate Bun. CI builds amd64 and arm64 on native
# runners, where this stage is native too.
FROM --platform=$BUILDPLATFORM oven/bun:1.4.5@sha256:3aa040e5445efa09d75bb428a64ba50db13e2b3ac9b6b0c7f145615f62b2ee18 AS web
WORKDIR /src/apps/web
COPY apps/web/package.json apps/web/bun.lock ./
RUN bun install --frozen-lockfile
COPY apps/web/ ./
RUN bun run build

# Matches the go directive in go.mod, so the toolchain is not downloaded again.
FROM golang:1.27.4-trixie@sha256:0265811751813d84b20ece57dc7af6c2f9832595c5e8dc3d138f05aca9f9bf28 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY migrations/ migrations/
COPY openapi/ openapi/
COPY apps/web/embed.go apps/web/
COPY apps/web/dist-placeholder/ apps/web/dist-placeholder/
COPY --from=web /src/apps/web/dist/ apps/web/dist/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /owlee ./cmd/owlee

# Holds only /owlee. CI replaces this stage with its static binary:
# --build-context server=<directory with owlee>.
FROM scratch AS server
COPY --from=build /owlee /owlee

FROM debian:trixie-20261123-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates sqlite3 postgresql-client \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 65532 --user-group --create-home --home-dir /var/lib/owlee owlee \
    && mkdir -p /var/lib/owlee \
    && chown -R 65532:65532 /var/lib/owlee
COPY --from=server /owlee /owlee
COPY LICENSE NOTICE THIRD_PARTY_LICENSES /usr/share/doc/owlee/
ENV OWLEE_ENV=production \
    OWLEE_BIND=0.0.0.0 \
    OWLEE_PORT=8080 \
    OWLEE_DATABASE_PATH=/var/lib/owlee/owlee.sqlite
USER 65532:65532
VOLUME ["/var/lib/owlee"]
EXPOSE 8080
# /api/health/ready also queries the database. The 2s start interval lets
# Coolify see the first healthy result without waiting a full 30s.
HEALTHCHECK --interval=30s --timeout=3s --start-period=30s --start-interval=2s --retries=3 CMD ["/owlee", "healthcheck"]
ENTRYPOINT ["/owlee"]
CMD ["serve"]
