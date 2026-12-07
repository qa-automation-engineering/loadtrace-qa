FROM golang:1.26.11-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -o /out/loadtrace ./cmd/loadtrace
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -o /out/loadtrace-collector ./cmd/collector
RUN GOBIN=/out go install go.k6.io/k6/v2@v2.4.0 && \
    cp "$(go env GOMODCACHE)/go.k6.io/k6/v2@v2.4.0/LICENSE.md" /out/K6-LICENSE.md

FROM node:24.13.0-bookworm-slim AS frontend
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci
COPY web ./web
RUN npm run typecheck && npm run build

FROM node:24.13.0-bookworm-slim
WORKDIR /app
RUN install -d -o node -g node /data
COPY --from=backend /out/loadtrace /usr/local/bin/loadtrace
COPY --from=backend /out/loadtrace-collector /usr/local/bin/loadtrace-collector
COPY --from=backend /out/k6 /usr/local/bin/k6
COPY --from=backend /out/K6-LICENSE.md /usr/share/doc/loadtrace-qa/K6-LICENSE.md
COPY --from=frontend /src/web/dist /app/web/dist
COPY demo.mjs /app/demo.mjs
COPY LICENSE /usr/share/doc/loadtrace-qa/LICENSE
ENV LOADTRACE_BIND=0.0.0.0:8080 LOADTRACE_DB=/data/loadtrace.sqlite LOADTRACE_WEB=/app/web/dist
USER node
EXPOSE 8080
ENTRYPOINT ["loadtrace"]
CMD ["serve"]
