# The lucy CLI image. It installs and converges server directories; it does not
# run a Minecraft server.
#
# GoReleaser stages the context as linux/amd64/lucy and linux/arm64/lucy. A
# local build without that layout falls back to the amd64 path.

FROM debian:13-slim

# lsof: running-server detection through session.lock.
# git: lucy compile.
# python3 and python3-venv: MCDReforged provisioning with --mcdr-venv.
# No JRE: Java is selected from the lock and provisioned when a server needs it.
#
# The mounts keep indexes and archives outside the layer, so re-running this
# instruction installs from cache instead of downloading every package again.
# The lists therefore never enter the image, which also drops the trailing rm.
RUN --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
  --mount=type=cache,target=/var/cache/apt,sharing=locked \
  apt-get update \
  && apt-get install -y --no-install-recommends \
  ca-certificates \
  git \
  lsof \
  python3 \
  python3-venv

# Separate from the packages and from the binary: changing the account rebuilds
# this layer only, and every release reuses it.
RUN groupadd --gid 1000 lucy \
  && useradd --uid 1000 --gid 1000 --create-home --shell /bin/bash lucy \
  && install -d -o lucy -g lucy /workspace

# Every container would otherwise report as a new installation.
ENV DO_NOT_TRACK=1 \
  HOME=/home/lucy

WORKDIR /workspace

ARG TARGETPLATFORM

# The only input that changes between releases, so it stays last: a new binary
# rebuilds this layer and nothing before it.
COPY --chmod=0755 ${TARGETPLATFORM:-linux/amd64}/lucy /usr/local/bin/lucy

ENTRYPOINT ["lucy"]
CMD ["--help"]
