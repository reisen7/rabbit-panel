FROM --platform=$BUILDPLATFORM node:20-alpine AS frontend-builder

ARG NPM_REGISTRY=https://registry.npmmirror.com

WORKDIR /app/frontend

COPY frontend/package.json frontend/package-lock.json ./

RUN npm config set registry "${NPM_REGISTRY}" && \
    npm ci

COPY frontend/ ./

RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS backend-builder

ARG GOPROXY=https://goproxy.cn,direct

WORKDIR /app

COPY backend/go.mod backend/go.sum ./

ENV GOPROXY=${GOPROXY}

RUN go mod download

COPY backend/ ./

COPY --from=frontend-builder /app/backend/.dist ./.dist

ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -tags=nomsgpack -ldflags="-s -w -X 'main.Version=${VERSION}' -X 'main.Commit=${COMMIT}' -X 'main.BuildTime=${BUILD_TIME}'" -o rabbit-panel .

FROM alpine:latest

WORKDIR /app

RUN apk add --no-cache \
    docker-cli \
    docker-cli-compose \
    ca-certificates && \
    mkdir -p /app/compose_projects /app/data/certs

ENV TZ=Asia/Shanghai

COPY --from=backend-builder /app/rabbit-panel .

# 3958: panel port (HTTP by default, HTTPS when TLS_ENABLED=true); 3959: optional HTTP -> HTTPS redirect port
EXPOSE 3958 3959

CMD ["./rabbit-panel"]
