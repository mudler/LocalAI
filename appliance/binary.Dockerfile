# The `localai-binary` build context of appliance/Dockerfile: the static
# LocalAI binary at /local-ai. .github/workflows/appliance.yml builds it from
# the directory that holds the binary.
FROM scratch
COPY local-ai /local-ai
