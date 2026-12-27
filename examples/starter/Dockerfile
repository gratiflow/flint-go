# syntax=docker/dockerfile:1
ARG FLINT_LOW_MEMORY_BUILD=false

FROM node:24-alpine AS frontend
ARG FLINT_LOW_MEMORY_BUILD=false

WORKDIR /build/ui
COPY ui/package.json ui/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY ui/ ./
RUN if [ "$FLINT_LOW_MEMORY_BUILD" = "true" ]; then \
        export NODE_OPTIONS="--max-old-space-size=768"; \
    fi \
    && npm run build

WORKDIR /build/starter
COPY examples/starter/web/package.json examples/starter/web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY examples/starter/web/ ./
RUN if [ "$FLINT_LOW_MEMORY_BUILD" = "true" ]; then \
        export NODE_OPTIONS="--max-old-space-size=768"; \
    fi \
    && npm run build \
    && printf 'ready\n' > /build/.frontend-ready

FROM golang:1.27.5-alpine AS build-base
WORKDIR /modules
COPY go.mod go.sum ./
COPY examples/starter/go.mod examples/starter/go.sum ./examples/starter/
COPY integrations/analytics/go.mod integrations/analytics/go.sum ./integrations/analytics/
COPY integrations/authhub/go.mod integrations/authhub/go.sum ./integrations/authhub/
COPY integrations/gouploads/go.mod integrations/gouploads/go.sum ./integrations/gouploads/
COPY integrations/locks/go.mod integrations/locks/go.sum ./integrations/locks/
COPY integrations/mcp/go.mod integrations/mcp/go.sum ./integrations/mcp/
COPY integrations/mediaresizer/go.mod integrations/mediaresizer/go.sum ./integrations/mediaresizer/
COPY integrations/notifyhub/go.mod integrations/notifyhub/go.sum ./integrations/notifyhub/
COPY integrations/oidc/go.mod integrations/oidc/go.sum ./integrations/oidc/
RUN --mount=type=cache,target=/go/pkg/mod \
    GOWORK=off go -C /modules/examples/starter mod download

FROM build-base AS build-stage-false

FROM build-base AS build-stage-true
# Serialize frontend and Go compilation on low-RAM builders so Node/Vite
# finishes and releases memory before the Go compiler starts.
COPY --from=frontend /build/.frontend-ready /tmp/.frontend-ready

FROM build-stage-${FLINT_LOW_MEMORY_BUILD} AS build
ARG FLINT_LOW_MEMORY_BUILD=false
ARG GOMEMLIMIT=""
ARG FLINT_SOURCE_REVISION
ARG FLINT_SOURCE_BRANCH
WORKDIR /src
RUN --mount=type=bind,source=.,target=/src \
    mkdir -p /out/bin \
    && sh examples/starter/source-revision.sh "$FLINT_SOURCE_REVISION" /out/source-branch "$FLINT_SOURCE_BRANCH" > /out/revision \
    && printf 'Flint source revision %s\n' "$(cat /out/revision)"
RUN --mount=type=bind,source=.,target=/src \
    --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    revision=$(cat /out/revision) \
    && branch=$(base64 < /out/source-branch | tr -d '\n') \
    && buildversion=github.com/gratiflow/flint-go/internal/buildversion \
    && export CGO_ENABLED=0 GOWORK=off \
    && flags="-X $buildversion.sourceRevision=$revision -X $buildversion.sourceBranchBase64=$branch" \
    && set -- -buildvcs=false -mod=readonly -trimpath \
    && if [ "$FLINT_LOW_MEMORY_BUILD" = "true" ]; then \
        export GOMAXPROCS=2; \
        export GOMEMLIMIT="${GOMEMLIMIT:-1500MiB}"; \
        flags="-s -w $flags"; \
        set -- "$@" -p=1; \
    elif [ -n "$GOMEMLIMIT" ]; then \
        export GOMEMLIMIT="$GOMEMLIMIT"; \
    fi \
    && go -C examples/starter build "$@" -ldflags "$flags" \
        -o /out/bin/flint-starter .

FROM alpine:3.24
RUN addgroup -S flint && adduser -S -G flint flint \
    && mkdir -p /app/storage/app/private/demo-message-media /app/storage/app/private/demo-product-photos \
        /app/storage/app/private/demo-product-videos /app/storage/app/video-spool /app/storage/app/private/flint-operations \
    && chmod 700 /app/storage/app/private/flint-operations \
    && chmod 700 /app/storage/app/private/demo-product-videos /app/storage/app/video-spool \
    && chown -R flint:flint /app/storage
WORKDIR /app
COPY --from=build /out/bin/ /usr/local/bin/
COPY --from=build /out/revision /app/revision
COPY --from=frontend /build/ui/dist /app/ui/dist
COPY --from=frontend /build/starter/dist /app/web/dist
COPY examples/starter/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV FLINT_UI_DIST=/app/ui/dist
ENV FLINT_STARTER_VIDEO=true
USER flint
EXPOSE 8080
ENTRYPOINT ["/bin/sh", "/usr/local/bin/docker-entrypoint.sh"]
CMD ["serve"]
