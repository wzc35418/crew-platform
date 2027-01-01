# syntax=docker/dockerfile:1
#
# Crew Platform crewserver — 多阶段构建
#
# 构建（在仓库根目录执行，构建上下文必须是仓库根，因为需要 go.mod、cmd/、internal/、server/）：
#   docker build -f deploy/server/Dockerfile -t crew-platform/crewserver:0.1.0 .
# 或直接使用 deploy/server/docker-compose.yml（它的 build.context 已指向 ../..）。
#
# 运行镜像：
#   - 单一静态二进制（CGO_ENABLED=0，SQLite 使用纯 Go 的 modernc.org/sqlite）
#   - 非 root 用户（uid/gid 10001）
#   - 唯一可写位置是 /data 卷（WAL 数据库文件）
#   - 默认监听 0.0.0.0:18080（仅容器网络内可达；compose 只映射到宿主机回环）

# ---------- 构建阶段 ----------
FROM golang:1.27-alpine AS build

# 某些网络访问 proxy.golang.org 受限时，可传入 --build-arg GOPROXY=https://goproxy.cn,direct
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}

WORKDIR /src

# 先复制模块清单并下载依赖，利用 Docker 层缓存。
COPY go.mod go.sum ./
RUN go mod download

# 只复制构建 crewserver 需要的源码。
COPY cmd/crewserver ./cmd/crewserver
COPY internal/server ./internal/server
COPY server/web ./server/web

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/crewserver ./cmd/crewserver

# ---------- 运行阶段 ----------
FROM alpine:3.20

# ca-certificates/tzdata 体积很小；wget 由 busybox 提供，用于 HEALTHCHECK。
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 crew \
    && adduser -S -D -H -u 10001 -G crew crew \
    && mkdir -p /data /opt/crewserver \
    && chown crew:crew /data /opt/crewserver \
    && chmod 0700 /data

COPY --from=build /out/crewserver /opt/crewserver/crewserver

# 默认以数据目录为工作目录；配置全部通过环境变量（见 .env.example）。
WORKDIR /opt/crewserver
ENV CREW_LISTEN=0.0.0.0:18080 \
    CREW_DATA_DIR=/data \
    CREW_DB=/data/crew.db \
    CREW_LOG_LEVEL=info

VOLUME ["/data"]
EXPOSE 18080

USER crew:crew

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:18080/healthz || exit 1

STOPSIGNAL SIGTERM
ENTRYPOINT ["/opt/crewserver/crewserver"]
