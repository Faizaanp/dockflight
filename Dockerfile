FROM gcr.io/distroless/static-debian12:nonroot
COPY dockflight /usr/local/bin/dockflight
ENTRYPOINT ["/usr/local/bin/dockflight"]
