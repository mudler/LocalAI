# The LocalAI appliance: Kairos on Hadron with LocalAI installed and started at
# boot. The Kairos reusable factory workflow builds it into an ISO
# (.github/workflows/appliance.yml); docs/content/start/install/appliance.md
# shows how to build it by hand.
#
# The LocalAI binary comes from the named build context `localai-binary`, an
# image or directory with the static binary at /local-ai. CI passes the binary
# it built from the same commit.
ARG BASE_IMAGE=ghcr.io/kairos-io/hadron:v0.8.2@sha256:c69536f0d7b07f73a35746c4de870757aa30aee1015d784da65cb58f5fa4a0d9
ARG KAIROS_INIT_IMAGE=quay.io/kairos/kairos-init:v4.9.3@sha256:0fee48fe520f6ed5db04717765f72410830e331a3c0d83f79db8240dd75e0e21

FROM ${KAIROS_INIT_IMAGE} AS kairos-init

FROM ${BASE_IMAGE}
ARG MODEL=generic
ARG TRUSTED_BOOT=false
ARG VERSION=v0.0.0-dev

RUN --mount=type=bind,from=kairos-init,src=/kairos-init,dst=/kairos-init \
    /kairos-init -l debug -s install -m "${MODEL}" -t "${TRUSTED_BOOT}" --version "${VERSION}"

COPY --from=localai-binary /local-ai /usr/bin/local-ai
COPY appliance/rootfs/ /
COPY appliance/check-image.sh /usr/libexec/local-ai/check-image.sh
# A system user that can open the GPU devices.
RUN useradd --system --home-dir /var/lib/local-ai --no-create-home \
      --shell /usr/sbin/nologin --groups video,render localai && \
    systemctl enable local-ai.service

RUN --mount=type=bind,from=kairos-init,src=/kairos-init,dst=/kairos-init \
    /kairos-init -l debug -s init -m "${MODEL}" -t "${TRUSTED_BOOT}" --version "${VERSION}"

RUN /usr/libexec/local-ai/check-image.sh
