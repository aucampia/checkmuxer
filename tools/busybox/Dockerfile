# The busybox the spec tests run, which `task busybox` copies out of the image.
FROM busybox:1.38.0-musl@sha256:d08c8fa1bd2ff48a2e28bab531d5076edf66eed42730a526557206210ebe529c AS busybox

FROM scratch
COPY --from=busybox /bin/busybox /busybox
