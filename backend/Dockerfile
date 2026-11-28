# syntax=docker/dockerfile:1
# One Dockerfile for every Go service. Pick the service with CMD and the runtime with --target:
#   docker buildx build --platform linux/arm64 --target edge   --build-arg CMD=ingest-api -t finance/ingest-api .
#   docker buildx build --platform linux/arm64 --target lambda --build-arg CMD=cloud-api  -t finance/cloud-api  .
#   docker buildx build --platform linux/arm64 --target lambda-event --build-arg CMD=cloud-ingest -t finance/cloud-ingest .
# TODO: pin base images by digest once builds are stable (Dependabot keeps them updated).

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG CMD
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/${CMD} \
 && mkdir -p /out/rootfs/data && chmod 0700 /out/rootfs/data

FROM public.ecr.aws/awsguru/aws-lambda-adapter:1.1.0 AS adapter

# Lambda: plain HTTP server + Lambda Web Adapter extension, so the same binary runs locally and in AWS.
FROM gcr.io/distroless/static-debian12:nonroot AS lambda
COPY --from=adapter /lambda-adapter /opt/extensions/lambda-adapter
COPY --from=build /out/app /app
ENV AWS_LWA_READINESS_CHECK_PATH=/healthz
# Lambda ignores USER and runs the image as its own unprivileged user, which cannot enter the
# nonroot image's /home/nonroot (mode 700): starting there fails with Runtime.InvalidEntrypoint.
WORKDIR /
ENTRYPOINT ["/app"]

# Lambda for events that are not HTTP requests (cloud-ingest): the binary speaks the Lambda runtime API
# itself (aws-lambda-go), so no adapter. Same WORKDIR reason as above.
FROM gcr.io/distroless/static-debian12:nonroot AS lambda-event
COPY --from=build /out/app /app
WORKDIR /
ENTRYPOINT ["/app"]

# Edge (Raspberry Pi): static binary, no shell, non-root. /data is where the SQLite volume mounts; an
# empty named volume takes this directory's owner and mode, so only nonroot can read the database.
FROM gcr.io/distroless/static-debian12:nonroot AS edge
COPY --from=build /out/app /app
# Copy the parent: COPY of a directory copies its contents into a new 0755 directory, losing the mode.
COPY --from=build --chown=65532:65532 /out/rootfs/ /
USER nonroot:nonroot
ENTRYPOINT ["/app"]
