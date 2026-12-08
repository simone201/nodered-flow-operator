FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api ./api
COPY cmd ./cmd
COPY internal ./internal
COPY LICENSE ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false -ldflags="-s -w" -o /operator ./cmd/operator
RUN go install github.com/google/go-licenses/v2@v2.0.1 && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go-licenses save ./cmd/operator --save_path=/licenses

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/simone201/nodered-flow-operator"
COPY --from=build /operator /operator
COPY --from=build /licenses /licenses
COPY LICENSE /LICENSE
USER 65532:65532
ENTRYPOINT ["/operator"]
