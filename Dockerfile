FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
ARG VERSION=dev
ARG COMMIT=
ARG DATE=
RUN CGO_ENABLED=0 GOWORK=off go build -mod=vendor -trimpath -buildvcs=false \
    -ldflags "-s -w -X go.akarpov.ru/goish/internal/buildinfo.Version=${VERSION} -X go.akarpov.ru/goish/internal/buildinfo.Commit=${COMMIT} -X go.akarpov.ru/goish/internal/buildinfo.Date=${DATE}" \
    -o /out/goish ./cmd/goish \
 && mkdir -p /out/data /out/codex

# The Codex binary is static, so its container needs neither Node nor a shell.
FROM node:22-alpine AS codex-cli
ARG CODEX_VERSION=0.180.0
ARG TARGETARCH
WORKDIR /cli
RUN case "${TARGETARCH:-amd64}" in arm64) arch=arm64 ;; *) arch=x64 ;; esac \
 && npm pack --silent "@openai/codex@${CODEX_VERSION}-linux-${arch}" \
 && tar -xzf ./*.tgz && mkdir -p /out && cp -r package/vendor/*/bin /out/bin

FROM gcr.io/distroless/static-debian12:nonroot AS codex
COPY --from=codex-cli /out/bin /opt/codex/bin
COPY --from=build /out/goish /goish
COPY --from=build --chown=65532:65532 /out/codex /codex
ENV GOISH_CODEX_BIN=/opt/codex/bin/codex GOISH_CODEX_HOME=/codex GOISH_HEALTH_URL=http://127.0.0.1:8090/livez
VOLUME /codex
EXPOSE 8090
ENTRYPOINT ["/goish"]
CMD ["analyst"]

FROM gcr.io/distroless/static-debian12:nonroot AS app
COPY --from=build /out/goish /goish
COPY --from=build --chown=65532:65532 /out/data /data
ENV GOISH_DATA=/data
VOLUME /data
EXPOSE 8080 9090
ENTRYPOINT ["/goish"]
CMD ["serve"]
