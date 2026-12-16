# clrd: one static binary on distroless. Build: docker build -t clrd .
FROM golang:1.24 AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The build context has no .git, so the commit shown at /api/v1/version
# comes in as a build arg (docs/self-host.md); empty is fine. The build date
# defaults to now.
ARG CLRD_COMMIT=
ARG CLRD_DATE=
# pack stores the docs, web files and API description gzipped (#690).
# Disable inlining in clrd packages (#1083) and goldmark (#1096) to fit the
# server size budget. Other dependencies and the standard library keep it.
RUN go run ./server/cmd/pack && go build -tags packed -trimpath -gcflags='github.com/thejdubb02/clrd/...=-l' -gcflags='github.com/yuin/goldmark/...=-l' -ldflags="-s -w -X github.com/thejdubb02/clrd.Commit=${CLRD_COMMIT} -X github.com/thejdubb02/clrd.Built=${CLRD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}" -o /out/clrd ./server/cmd/clrd \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/clrd /usr/local/bin/clrd
COPY --from=build --chown=65532:65532 /out/data /data
VOLUME /data
EXPOSE 8080
ENV CLRD_LISTEN=:8080 CLRD_DB=/data/clrd.db
HEALTHCHECK --interval=30s --timeout=5s CMD ["clrd", "health"]
ENTRYPOINT ["clrd"]
CMD ["serve"]
