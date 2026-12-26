# syntax=docker/dockerfile:1
FROM golang:1.22-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/inspect . && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/inspect /inspect
COPY --from=build --chown=65532:65532 /out/data /data
ENV PORT=8086 KEPT_DATA=/data
EXPOSE 8086
VOLUME ["/data"]
USER nonroot:nonroot
ENTRYPOINT ["/inspect"]
