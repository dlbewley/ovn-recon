# syntax=docker/dockerfile:1
# The derived-model sidecar (ovn-recon-khy.10.1): the plugin's TypeScript models,
# bundled into one file and run under Node beside the collector.
#
# Build context: the REPOSITORY ROOT, because the models live in src/.
#   docker buildx build -f collector/models/Dockerfile .
# What reaches the builder is the allow-list in Dockerfile.dockerignore beside
# this file (BuildKit and podman read it in place of the root .dockerignore).
#
# The bundle is plain JavaScript, so it is built once on the build host's
# architecture; per-target images only add it to a Node base image.
FROM --platform=$BUILDPLATFORM node:26 AS builder

WORKDIR /workspace

# esbuild at the version package-lock.json pins. No install scripts: nothing
# the bundle needs has one that matters.
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts

COPY tsconfig.json ./
COPY src ./src
COPY collector/models/build.js collector/models/server.ts ./collector/models/

# Fails when a bundled module reaches React or the console SDK.
RUN node collector/models/build.js --outdir /out

FROM --platform=$TARGETPLATFORM node:26-alpine

# One file: no node_modules, no package manager state, no credentials.
COPY --from=builder /out/models.cjs /app/models.cjs

ENV NODE_ENV=production
# The collector container reaches the sidecar here, on a volume the two share.
ENV MODELS_SOCKET=/run/ovn-recon-models/models.sock

# Runs as whatever non-root UID the cluster assigns; the image's own default
# is the base image's unprivileged user (node), given as a number so a
# kubelet enforcing runAsNonRoot can verify it without reading /etc/passwd.
USER 1000

ENTRYPOINT ["node", "/app/models.cjs"]
