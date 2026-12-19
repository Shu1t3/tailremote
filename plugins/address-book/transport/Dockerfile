FROM golang:1.26-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS go
FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    cmake gcc libc6-dev make libssl-dev && apt-get clean
WORKDIR /src
COPY tailrtc/ tailrtc/
RUN cmake -S tailrtc -B /tmp/rtc -DTAILRTC_BUILD_TESTS=OFF -DTAILRTC_CRYPTO_BACKEND=openssl -DCMAKE_BUILD_TYPE=Release && cmake --build /tmp/rtc -j4
COPY --from=go /usr/local/go/ /usr/local/go/
WORKDIR /src/plugins/address-book/transport
COPY transport/ ./
ARG PACKAGE
ENV CGO_ENABLED=1 CGO_LDFLAGS="-L/tmp/rtc -ltailrtc -lssl -lcrypto -lm -pthread"
RUN --network=none /usr/local/go/bin/go build -tags tailrtc -trimpath -mod=vendor -o /host "$PACKAGE"
FROM scratch
COPY --from=build /host /host
