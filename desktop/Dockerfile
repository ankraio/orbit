FROM golang:1.26.10-bookworm@sha256:632dff7351799a5a9954a48dc06670ade72ee44e8c351cdc0e5a57af2fea21af AS build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -trimpath -o /worker ./cmd/desktop
# The Ankra CLI is built from its pinned release commit rather than downloaded: the v0.40.0 release binary links
# golang.org/x/text v0.28.0 (CVE-2026-56851, CVE-2026-56852), which this build lifts to the fixed release. Module
# downloads are verified against go.sum and the Go checksum database.
FROM golang:1.26.10-bookworm@sha256:632dff7351799a5a9954a48dc06670ade72ee44e8c351cdc0e5a57af2fea21af AS ankra-cli
ARG ANKRA_CLI_VERSION=v0.40.0
ARG ANKRA_CLI_COMMIT=1b0f45b30db357d21c5f70a844fbfc43716c75bb
RUN git clone --quiet --depth 1 --branch "$ANKRA_CLI_VERSION" https://github.com/ankraio/ankra-cli.git /src \
    && cd /src && test "$(git rev-parse HEAD)" = "$ANKRA_CLI_COMMIT" \
    && go get golang.org/x/text@v0.41.0 \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-w -s -X main.version=${ANKRA_CLI_VERSION}" -o /ankra .
FROM debian:13.1-slim@sha256:a347fd7510ee31a84387619a492ad6c8eb0af2f2682b916ff3e643eb076f925a
ARG HERMES_VERSION=0.19.0
# Ankra Pipelines builders allow HTTPS egress only and have no IPv6 route (ankra-6vaipo), so Debian is fetched
# over HTTPS on IPv4, trusting the build stage's CA bundle until ca-certificates is installed. The builders cache
# this layer, so `apt-get upgrade` only picks up new Debian security releases when DEBIAN_SECURITY_REFRESH changes:
# bump it to the current date when the image gate reports a Debian package with a fixed version.
ARG DEBIAN_SECURITY_REFRESH=2026-12-06
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN echo "Debian security refresh ${DEBIAN_SECURITY_REFRESH}" \
    && printf 'Acquire::ForceIPv4 "true";\nAcquire::https::CaInfo "/etc/ssl/certs/ca-certificates.crt";\n' > /etc/apt/apt.conf.d/99orbit-build \
    && sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get update && apt-get upgrade -y && apt-get install -y --no-install-recommends ca-certificates git python3 python3-venv xvfb x11-utils x11-xserver-utils xdotool openbox chromium thunar mousepad xterm ffmpeg fonts-dejavu dbus-x11 tini curl && rm -rf /var/lib/apt/lists/*
# Hermes from its PyPI release: hermes-agent 0.16.0 fixed CVE-2026-53869. Its API server needs aiohttp, which the web
# extra no longer brings. Hermes pins exact dependency versions; the second install lifts the ones with fixed high or
# critical CVEs past those pins (pip warns about the pins; the gateway contract is unaffected).
RUN python3 -m venv /opt/venv && /opt/venv/bin/pip install --no-cache-dir "hermes-agent[web]==${HERMES_VERSION}" \
    && /opt/venv/bin/pip install --no-cache-dir 'aiohttp==3.14.4' 'PyJWT==2.14.0' 'cryptography==50.0.0' 'pillow==13.0.0' \
       'python-multipart==0.0.30' 'starlette==1.3.1' 'certifi==2026.10.19'
ENV PATH="/opt/venv/bin:$PATH" DISPLAY=:99 HOME=/home/agent
RUN useradd -m -u 1000 -s /bin/bash agent
ARG CODE_SERVER_VERSION=4.146.0
RUN set -eu; arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
      arm64) checksum=3df88f7f1feecce3583ab0109c5f6bf14f90ae3a44939b4257ccd9850ef37a6e ;; \
      amd64) checksum=cf7e82ca5fe1df664d43a43d900c3c9710f8f3403a5e8d0e18f6a12d10d7401b ;; \
      *) exit 1 ;; \
    esac; \
    curl -fsSL "https://github.com/coder/code-server/releases/download/v${CODE_SERVER_VERSION}/code-server-${CODE_SERVER_VERSION}-linux-${arch}.tar.gz" -o /tmp/code-server.tgz; \
    echo "$checksum  /tmp/code-server.tgz" | sha256sum -c -; \
    mkdir /opt/code-server; tar -xzf /tmp/code-server.tgz -C /opt/code-server --strip-components=1; \
    ln -s /opt/code-server/bin/code-server /usr/local/bin/code-server; rm /tmp/code-server.tgz
COPY --from=ankra-cli /ankra /usr/local/lib/orbit/ankra
COPY desktop/install-tools.sh /opt/orbit/install-tools.sh
RUN sh /opt/orbit/install-tools.sh
COPY desktop/create-artifact.py /usr/local/bin/orbit-create
COPY desktop/skills/ /opt/orbit/skills/
RUN chmod +x /usr/local/bin/orbit-create
ENV BROWSER=orbit-open DISABLE_UPDATES=1
COPY --from=build /worker /usr/local/bin/orbit-desktop
COPY desktop/start.sh desktop/configure.py desktop/openbox.xml desktop/browser-home.html /opt/orbit/
COPY desktop/browser-policy.json /etc/chromium/policies/managed/orbit.json
COPY desktop/hermes-plugins/ /opt/orbit/hermes-plugins/
COPY desktop/check-hermes.py /opt/orbit/
RUN chmod +x /opt/orbit/start.sh \
    && printf '#!/bin/sh\nexec /usr/local/bin/orbit-desktop browser "$@"\n' > /usr/local/bin/orbit-browser && chmod +x /usr/local/bin/orbit-browser \
    && printf '#!/bin/sh\nexec /usr/local/bin/orbit-browser open "$1" >/dev/null\n' > /usr/local/bin/orbit-open && chmod +x /usr/local/bin/orbit-open
# Orbit extends Hermes only through its supported plugin and config surface. Fail the build if this Hermes release
# no longer loads the orbit_browser plugin into the API server's tools, or keeps it out of cron.
RUN /opt/venv/bin/python /opt/orbit/check-hermes.py
USER agent
EXPOSE 8081
ENTRYPOINT ["/usr/bin/tini", "--", "/opt/orbit/start.sh"]
