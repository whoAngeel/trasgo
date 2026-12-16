# Coordinator image. The build context is a deploy/build.sh output directory
# (dist/<commit>), so the image holds the exact reproducible binary listed in
# its SHA256SUMS. Build it with deploy/docker/build-image.sh.
#
# distroless static: no shell or package manager; runs as nonroot by default
# (compose.yaml overrides the UID/GID to match the stack directory owner).
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

COPY trasgo-coordinator /usr/local/bin/trasgo-coordinator

# REST (only reachable on Docker networks) and gRPC with mutual TLS.
EXPOSE 3051 50051

ENTRYPOINT ["/usr/local/bin/trasgo-coordinator"]
