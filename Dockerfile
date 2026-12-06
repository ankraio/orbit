FROM node:24.22.0-trixie-slim AS frontend
WORKDIR /app
COPY frontend/package*.json ./
RUN npm ci --no-audit --no-fund
COPY frontend/ ./
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm run build
FROM golang:1.26.10-bookworm AS backend
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /orbit ./cmd/orbit
FROM node:24.22.0-trixie-slim
# Ankra Pipelines builders allow HTTPS egress only and have no IPv6 route (ankra-6vaipo), so Debian is fetched
# over HTTPS on IPv4, trusting the backend stage's CA bundle until ca-certificates is installed.
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
# Changing DEBIAN_SECURITY_REFRESH rebuilds this layer, so `apt-get upgrade` picks up new Debian security releases.
ARG DEBIAN_SECURITY_REFRESH=2026-12-06
RUN echo "Debian security refresh ${DEBIAN_SECURITY_REFRESH}" \
    && printf 'Acquire::ForceIPv4 "true";\nAcquire::https::CaInfo "/etc/ssl/certs/ca-certificates.crt";\n' > /etc/apt/apt.conf.d/99orbit-build \
    && sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get update && apt-get upgrade -y && apt-get install -y --no-install-recommends tini ca-certificates && rm -rf /var/lib/apt/lists/* \
    && rm -rf /usr/local/lib/node_modules/npm /usr/local/lib/node_modules/corepack /usr/local/bin/npm /usr/local/bin/npx /usr/local/bin/corepack \
    && mkdir -p /data && chown node:node /data
WORKDIR /app
COPY --from=frontend /app/.next/standalone ./
COPY --from=frontend /app/.next/static ./.next/static
COPY --from=frontend /app/public ./public
COPY --from=backend /orbit /usr/local/bin/orbit
COPY scripts/container.sh /usr/local/bin/start-orbit
ENV NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 ORBIT_BIND=0.0.0.0 ORBIT_DB=/data/orbit.db PORT=8080 FRONTEND_URL=http://127.0.0.1:3000
USER node
EXPOSE 8080
ENTRYPOINT ["/usr/bin/tini","--","/usr/local/bin/start-orbit"]
