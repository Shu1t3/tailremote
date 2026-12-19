FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    cmake gcc libc6-dev make libssl-dev && apt-get clean
WORKDIR /src
COPY tailrtc/ tailrtc/
COPY plugins/address-book/transport/lab/media/ plugins/address-book/transport/lab/media/
RUN cmake -S plugins/address-book/transport/lab/media -B /tmp/build -DCMAKE_BUILD_TYPE=Release \
    && cmake --build /tmp/build -j4
FROM scratch
COPY --from=build /tmp/build/tr-media /tr-media
