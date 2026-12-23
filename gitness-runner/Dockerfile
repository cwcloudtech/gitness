ARG GOLANG_VERSION=1.26-alpine
ARG ALPINE_VERSION=3.22

FROM golang:${GOLANG_VERSION} AS build
ARG VERSION=dev
ARG REVISION=HEAD
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION} -X main.revision=${REVISION}" -o /out/gitness-runner .

FROM build AS unit_tests
RUN apk add --no-cache bash git git-daemon
CMD ["go", "test", "-v", "./..."]

# The runner, and the helper started next to each job.
FROM alpine:${ALPINE_VERSION} AS runner
RUN apk add --no-cache bash ca-certificates git git-lfs openssh-client tzdata
ENV GITNESS_RUNNER_DATA=/data
VOLUME /data
COPY --from=build /out/gitness-runner /usr/bin/gitness-runner
EXPOSE 9252
CMD ["gitness-runner"]
