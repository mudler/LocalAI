# The LocalAI appliance: Kairos on Hadron with LocalAI installed and started at
# boot. The Kairos reusable factory workflow builds it into an ISO
# (.github/workflows/appliance.yml); docs/content/start/install/appliance.md
# shows how to build it by hand.
#
# The LocalAI binary comes from the named build context `localai-binary`, an
# image or directory with the static binary at /local-ai. CI passes the binary
# it built from the same commit.
#
# Both images are written out in FROM so Dependabot keeps their tags and digests
# current (.github/dependabot.yml). appliance.yml reads the Hadron image from
# the FROM line below and passes the same one to the factory as base_image.
FROM quay.io/kairos/kairos-init:v4.9.3@sha256:0fee48fe520f6ed5db04717765f72410830e331a3c0d83f79db8240dd75e0e21 AS kairos-init

FROM ghcr.io/kairos-io/hadron:v0.9.1@sha256:e5f878f052130153b3a6b5f80491025822c36210d11a62cec22003519fb7e0f3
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

# The installer names the boot menu entries and the firmware boot entry after
# GRUB_ENTRY_NAME. Written after kairos-init, which writes kairos-release.
RUN echo 'GRUB_ENTRY_NAME="LocalAI"' >> /etc/kairos-release
RUN /usr/libexec/local-ai/check-image.sh
