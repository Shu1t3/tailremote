FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS host
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates openssl iptables python3 && apt-get clean

FROM host AS browser
RUN apt-get install -y --no-install-recommends chromium libnss3-tools python3-venv && apt-get clean
RUN python3 -m venv /opt/lab && /opt/lab/bin/pip install --no-cache-dir playwright==1.61.0
ENV PATH="/opt/lab/bin:${PATH}" CHROME_BIN=/usr/bin/chromium
RUN apt-get install -y --no-install-recommends iproute2 && apt-get clean
