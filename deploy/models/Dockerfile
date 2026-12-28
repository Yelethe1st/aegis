# The model as an OCI image holding one file and nothing else: no shell, no
# runtime. ModelDeployments mount it read-only as an image volume (ADR 0024).
FROM scratch
COPY --chmod=0444 model.gguf /model.gguf
