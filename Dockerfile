# syntax=docker/dockerfile:1

ARG NODE_IMAGE_TAG=24-alpine
ARG NGINX_IMAGE_TAG=1.29-alpine

# Stage ui build
FROM node:${NODE_IMAGE_TAG} AS ui-build
WORKDIR /app
RUN npm i -g pnpm
COPY gitness-ui/package.json gitness-ui/pnpm-lock.yaml gitness-ui/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY gitness-ui/index.html gitness-ui/vite.config.js ./
COPY gitness-ui/public ./public
COPY gitness-ui/src ./src
# manifest.json is written by the CI: a local build only has the version.
COPY VERSION manifest.jso[n] ./
RUN pnpm run build && \
    if [ -f manifest.json ]; then cp manifest.json build/; else echo "{\"version\": \"$(cat VERSION)\"}" > build/manifest.json; fi

# Stage ui run
FROM nginx:${NGINX_IMAGE_TAG} AS ui
ENV GITNESS_API_UPSTREAM=api:8080 \
    GITNESS_EXTERNAL_URL=http://localhost:3000 \
    GITNESS_TRUSTED_PROXY=127.0.0.1 \
    NGINX_ENVSUBST_FILTER=^GITNESS_
COPY --from=ui-build /app/build /usr/share/nginx/html
COPY .docker/nginx/default.conf.template /etc/nginx/templates/default.conf.template
COPY .docker/nginx/30-gitness-url.sh /docker-entrypoint.d/30-gitness-url.sh
EXPOSE 80
