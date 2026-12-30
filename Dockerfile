# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/rexy ./cmd/rexy
RUN mkdir /out/data

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/rexy /usr/local/bin/rexy
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV REXY_HOME=/data REXY_DISABLE_UPDATE=1
EXPOSE 8080
ENTRYPOINT ["rexy"]
CMD ["serve", "--listen", "0.0.0.0:8080"]
