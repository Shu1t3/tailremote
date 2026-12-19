FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS build
WORKDIR /src
COPY plugins/address-book/server/go.* server/
RUN cd server && go mod download && go mod verify
COPY plugins/address-book/server/ server/
COPY web/ server/portal/viewer/
COPY plugins/address-book/deploy/independent/init/ init/
COPY plugins/address-book/deploy/independent/export/ export/
COPY plugins/address-book/deploy/independent/turn/*.sh /out/turn/
ARG TARGETARCH
RUN mkdir -m 700 /out/data && touch /out/data/.keep && \
    for name in server init export; do (cd "$name" && CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -mod=readonly -trimpath -o /out/$name .) || exit 1; done
RUN cd server && CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -mod=readonly -trimpath -o /out/check ./cmd/check

FROM scratch AS setup
COPY --from=build /out/init /init
ENTRYPOINT ["/init"]

FROM scratch AS exporter
COPY --from=build /out/export /export
ENTRYPOINT ["/export"]

FROM scratch AS server
COPY --from=build --chown=10001:10001 /out/data/ /data/
COPY --from=build /out/server /server
ENV TAILREMOTE_DATA_DIR=/data
USER 10001:10001
ENTRYPOINT ["/server"]

FROM coturn/coturn:4.7.0@sha256:a00afb5b4890de4df22bbe70379c6b316685dffee297d53cac1271dcb91fab93 AS base
FROM base AS stripped
USER root
RUN cp /usr/bin/turnserver /relay
FROM base AS coturn
COPY --from=stripped --chmod=0555 /relay /relay
COPY --from=build /out/init /auth
COPY --from=build /out/turn/ /turn/
USER 65534:65534
ENTRYPOINT ["/bin/bash","/turn/start.sh"]

FROM base AS check
COPY --from=build /out/check /check
COPY --from=build /out/turn/probe.sh /probe.sh
USER 65534:65534
ENTRYPOINT ["/check"]
