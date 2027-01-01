# The LocalAI system extension (a sysext): LocalAI, its service and its user,
# merged into /usr of the OS image at boot. `make appliance-extension` builds
# this image and AuroraBoot turns its last layer into local-ai.sysext.raw
# (docs/content/start/install/appliance.md).
#
# The LocalAI binary comes from the named build context `localai-binary`, a
# directory with the static binary at /local-ai.
#
# The image is written out in FROM so Dependabot keeps its tag and digest
# current (.github/dependabot.yml).
FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f AS tree
COPY rootfs/ /tree/
COPY --from=localai-binary --chmod=0755 /local-ai /tree/usr/bin/local-ai
COPY check-extension.sh /check-extension.sh
RUN ROOT=/tree sh /check-extension.sh

# AuroraBoot builds the extension from the last layer, so it holds the whole
# tree and nothing else.
FROM scratch
COPY --from=tree /tree/ /
