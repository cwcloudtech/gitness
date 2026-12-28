# syntax=docker/dockerfile:1

ARG NODE_IMAGE_TAG=24-alpine
ARG NGINX_IMAGE_TAG=1.29-alpine
ARG GOLANG_IMAGE_TAG=1.26-alpine
ARG ALPINE_IMAGE_TAG=3.22

# Stage ui build
FROM node:${NODE_IMAGE_TAG} AS ui-build
WORKDIR /app
RUN npm i -g pnpm
COPY gitness-ui/package.json gitness-ui/pnpm-lock.yaml gitness-ui/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY gitness-ui/index.html gitness-ui/tsconfig.json gitness-ui/vite.config.ts ./
COPY gitness-ui/public ./public
COPY gitness-ui/tools ./tools
COPY gitness-ui/src ./src
# manifest.json is written by the CI: a local build only has the version.
COPY VERSION manifest.jso[n] ./
RUN pnpm run build && \
    if [ -f manifest.json ]; then cp manifest.json build/; else echo "{\"version\": \"$(cat VERSION)\"}" > build/manifest.json; fi

# Stage cli build: the programs of the terminal of the Web IDE
FROM golang:${GOLANG_IMAGE_TAG} AS cli-build
WORKDIR /app
COPY gitness-cli/go.mod gitness-cli/go.sum ./
RUN go mod download
COPY gitness-cli/ ./
COPY VERSION /VERSION
RUN ./web.sh /out "$(cat /VERSION)"

# Stage ui run
FROM nginx:${NGINX_IMAGE_TAG} AS ui
ENV GITNESS_API_UPSTREAM=api:8080 \
    GITNESS_EXTERNAL_URL=http://localhost:3000 \
    GITNESS_TRUSTED_PROXY=127.0.0.1 \
    NGINX_ENVSUBST_FILTER=^GITNESS_
COPY --from=ui-build /app/build /usr/share/nginx/html
COPY --from=cli-build /out /usr/share/nginx/html/cli
COPY .docker/nginx/default.conf.template /etc/nginx/templates/default.conf.template
COPY .docker/nginx/30-gitness-url.sh /docker-entrypoint.d/30-gitness-url.sh
EXPOSE 80

# Stage api build
FROM golang:${GOLANG_IMAGE_TAG} AS api-build
WORKDIR /app
COPY gitness-api/go.mod gitness-api/go.sum ./
RUN go mod download
COPY gitness-api/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gitness-api .
COPY VERSION manifest.jso[n] ./
RUN if [ ! -f manifest.json ]; then echo "{\"version\": \"$(cat VERSION)\"}" > manifest.json; fi

# Stage api unit tests
FROM api-build AS api-tests
RUN apk add --no-cache git
CMD ["go", "test", "./..."]

# Stage api run
FROM alpine:${ALPINE_IMAGE_TAG} AS api
# pg_dump makes the backups: it reads the servers up to its own version.
RUN apk add --no-cache ca-certificates git postgresql17-client
COPY --from=api-build /out/gitness-api /usr/local/bin/gitness-api
COPY --from=api-build /app/manifest.json /manifest.json
# The migrations of this version, for the job which runs them (see helm and docker-compose.yml).
COPY gitness-db/migrations /migrations
# It begins as root to read the SSH host keys, then takes the owner of the files of GitLab.
VOLUME /var/opt/gitlab
EXPOSE 8080 2222
CMD ["gitness-api"]
