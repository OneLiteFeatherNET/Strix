# syntax=docker/dockerfile:1

# Strix image: one static binary (cmd/strix) on distroless, running as the nonroot user.

FROM golang:1.26.11-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/strix ./cmd/strix

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/strix /strix
USER 65532:65532
ENTRYPOINT ["/strix"]
