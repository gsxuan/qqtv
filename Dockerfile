# syntax=docker/dockerfile:1
# ---- build stage ----
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY vip_defaults.json ./
COPY web ./web
COPY default_skills ./default_skills
COPY tools/xptv-runner/dist/runner.cjs ./tools/xptv-runner/dist/runner.cjs
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w" -o /out/qqtv .

# ---- runtime stage ----
FROM node:22-alpine
RUN apk add --no-cache ca-certificates tzdata wget && mkdir -p /data && chown node:node /data
ENV TZ=Asia/Shanghai
WORKDIR /data
USER node
COPY --from=build /out/qqtv /usr/local/bin/qqtv
VOLUME ["/data"]
EXPOSE 8787
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8787/api/health >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/qqtv"]
CMD ["-addr", ":8787", "-root", "/data"]
