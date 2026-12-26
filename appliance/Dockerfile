# The LocalAI appliance: Kairos on Hadron. LocalAI is not in this image. It is
# a systemd system extension (appliance/extension) that the installer puts on
# the installed system and systemd merges into /usr at boot. The Kairos reusable
# factory workflow builds the ISO (.github/workflows/appliance.yml);
# docs/content/start/install/appliance.md shows how to build it by hand.
#
# LOCALAI_EXTENSION is the extension the installer fetches, as
# oci://<registry path>@sha256:<digest>. Empty: the ISO carries the extension
# itself (AuroraBoot --extension) and the installer fetches nothing.
#
# Both images are written out in FROM so Dependabot keeps their tags and digests
# current (.github/dependabot.yml). appliance.yml reads the Hadron image from
# the FROM line below and passes the same one to the factory as base_image.
FROM quay.io/kairos/kairos-init:v4.9.3@sha256:0fee48fe520f6ed5db04717765f72410830e331a3c0d83f79db8240dd75e0e21 AS kairos-init

FROM ghcr.io/kairos-io/hadron:v0.9.1@sha256:e5f878f052130153b3a6b5f80491025822c36210d11a62cec22003519fb7e0f3
ARG MODEL=generic
ARG TRUSTED_BOOT=false
ARG VERSION=v0.0.0-dev
ARG LOCALAI_EXTENSION=

RUN --mount=type=bind,from=kairos-init,src=/kairos-init,dst=/kairos-init \
    /kairos-init -l debug -s install -m "${MODEL}" -t "${TRUSTED_BOOT}" --version "${VERSION}"

COPY appliance/rootfs/ /
COPY appliance/check-image.sh /usr/libexec/local-ai/check-image.sh

RUN --mount=type=bind,from=kairos-init,src=/kairos-init,dst=/kairos-init \
    /kairos-init -l debug -s init -m "${MODEL}" -t "${TRUSTED_BOOT}" --version "${VERSION}"

# The installer names the boot menu entries and the firmware boot entry after
# GRUB_ENTRY_NAME. Written after kairos-init, which writes kairos-release.
RUN echo 'GRUB_ENTRY_NAME="LocalAI"' >> /etc/kairos-release

# The install config. The installer fails when an extension cannot be fetched
# (fail_on_bundles_errors) instead of leaving a system without LocalAI. The
# extension is not signed, so signature checks are off.
RUN if [ -n "${LOCALAI_EXTENSION}" ] && \
       ! printf '%s' "${LOCALAI_EXTENSION}" | grep -Eq '^oci://[a-z0-9./-]+@sha256:[0-9a-f]{64}$'; then \
      echo "LOCALAI_EXTENSION must be oci://<registry path>@sha256:<64 hex digits>, got: ${LOCALAI_EXTENSION}" >&2; \
      exit 1; \
    fi; \
    { printf '#cloud-config\nfail_on_bundles_errors: true\nextensions:\n  ignore_signatures: true\n'; \
      if [ -n "${LOCALAI_EXTENSION}" ]; then \
        printf 'install:\n  extensions:\n    - %s\n' "${LOCALAI_EXTENSION}"; \
      fi; \
    } > /etc/kairos/90_local-ai.yaml
RUN /usr/libexec/local-ai/check-image.sh
