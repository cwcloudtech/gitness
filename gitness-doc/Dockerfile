ARG NODE_IMAGE_TAG=24-alpine
ARG NGINX_IMAGE_TAG=1.29-alpine

# Stage build
FROM node:${NODE_IMAGE_TAG} AS build
WORKDIR /app
RUN npm i -g pnpm
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY . .
RUN pnpm run build

# Stage run
FROM nginx:${NGINX_IMAGE_TAG} AS doc
ARG VERSION=local
ARG REVISION=unknown
ENV GITNESS_DOC_URL=http://localhost:3001 \
    GITNESS_OPENAPI_URL=https://gitness.cwcloud.tech/openapi.json \
    CWCLOUD_API_URL=https://api.cwcloud.tech \
    CWCLOUD_CONTACT_FORM_ID=
COPY --from=build /app/build /usr/share/nginx/html
COPY nginx/default.conf /etc/nginx/conf.d/default.conf
COPY nginx/30-gitness-doc.sh /docker-entrypoint.d/30-gitness-doc.sh
RUN echo "{\"version\": \"${VERSION}\", \"sha\": \"${REVISION}\"}" > /usr/share/nginx/html/manifest.json
EXPOSE 80
